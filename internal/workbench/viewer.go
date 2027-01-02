package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

type viewerSpec struct {
	Home      string `json:"home"`
	ProfileID string `json:"profile_id"`
	Profile   string `json:"profile_name"`
	AVDName   string `json:"avd_name"`
	Address   string `json:"address"`
	ADB       string `json:"adb"`
	Client    string `json:"client"`
	Title     string `json:"title"`
	Control   bool   `json:"control"`
}

type viewerCommand struct {
	Op      string `json:"op"`
	Enabled bool   `json:"enabled,omitempty"`
}

type managedViewer struct {
	avdName string
	address string
	adb     string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
}

// viewerManager tracks independent --viewer subprocesses per profile without
// contending for the exclusive task execution slot.
type viewerManager struct {
	mu       sync.Mutex
	viewers  map[string]*managedViewer
	testMode func() bool
	spawn    func(binary string, spec viewerSpec) (*managedViewer, error)
}

func newViewerManager() *viewerManager {
	m := &viewerManager{viewers: make(map[string]*managedViewer), testMode: store.TestMode}
	m.spawn = spawnViewerProcess
	return m
}

func spawnViewerProcess(binary string, spec viewerSpec) (*managedViewer, error) {
	if strings.TrimSpace(binary) == "" {
		return nil, errors.New("找不到客户端可执行文件，无法打开游戏画面窗口")
	}
	cmd := exec.Command(binary, "--viewer")
	cmd.Env = append(os.Environ(), "MAA_MAC_HOME="+spec.Home)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return nil, err
	}
	line, err := json.Marshal(spec)
	if err != nil {
		stdin.Close()
		_ = cmd.Process.Kill()
		return nil, err
	}
	if _, err := stdin.Write(append(line, '\n')); err != nil {
		stdin.Close()
		_ = cmd.Process.Kill()
		return nil, err
	}
	return &managedViewer{
		avdName: spec.AVDName,
		address: spec.Address,
		adb:     spec.ADB,
		cmd:     cmd,
		stdin:   stdin,
	}, nil
}

func (v *managedViewer) send(cmd viewerCommand) error {
	if v == nil || v.stdin == nil {
		return errors.New("画面窗口已关闭")
	}
	line, err := json.Marshal(cmd)
	if err != nil {
		return err
	}
	_, err = v.stdin.Write(append(line, '\n'))
	return err
}

func (m *viewerManager) open(home, binary string, p model.Profile, control bool) error {
	if m.testMode() {
		return errors.New("测试模式禁止打开游戏窗口")
	}
	avdName, _ := p.Device["avd_name"].(string)
	address, _ := p.Device["address"].(string)
	adb, _ := p.Device["adb"].(string)
	clientName, _ := p.Device["client"].(string)
	avdName = strings.TrimSpace(avdName)
	address = strings.TrimSpace(address)
	adb = strings.TrimSpace(adb)
	if avdName == "" {
		return errors.New("当前配置未绑定 AVD，请先在「AVD 管理」中绑定虚拟机")
	}
	if _, ok := model.AVDPort(address); !ok {
		return errors.New("AVD 序列号格式无效，应为 emulator-5554 这类偶数端口地址")
	}
	if adb == "" {
		adb = model.DefaultADB
	}

	m.mu.Lock()
	if existing, ok := m.viewers[p.ID]; ok {
		if existing.avdName == avdName && existing.address == address && existing.adb == adb {
			err := existing.send(viewerCommand{Op: "control", Enabled: control})
			if err == nil {
				err = existing.send(viewerCommand{Op: "focus"})
			}
			m.mu.Unlock()
			if err == nil {
				return nil
			}
			// Stale pipe: fall through to spawn a fresh viewer.
			m.mu.Lock()
			if m.viewers[p.ID] == existing {
				delete(m.viewers, p.ID)
			}
		} else {
			_ = existing.send(viewerCommand{Op: "close"})
			_ = existing.stdin.Close()
			delete(m.viewers, p.ID)
		}
	}
	m.mu.Unlock()

	display := device.LocalAVDInfo(avdName).DisplayName
	title := fmt.Sprintf("明日方舟 · %s", display)
	if strings.HasPrefix(p.ID, "avd-") {
		title = "Android · " + display
	}
	spec := viewerSpec{
		Home:      home,
		ProfileID: p.ID,
		Profile:   p.Name,
		AVDName:   avdName,
		Address:   address,
		ADB:       adb,
		Client:    clientName,
		Title:     title,
		Control:   control,
	}
	mv, err := m.spawn(binary, spec)
	if err != nil {
		return fmt.Errorf("无法打开游戏画面窗口: %w", err)
	}
	m.mu.Lock()
	m.viewers[p.ID] = mv
	m.mu.Unlock()

	if mv.cmd != nil {
		go func() {
			_ = mv.cmd.Wait()
			_ = mv.stdin.Close()
			m.mu.Lock()
			if m.viewers[p.ID] == mv {
				delete(m.viewers, p.ID)
			}
			m.mu.Unlock()
		}()
	}
	return nil
}

func (m *viewerManager) refreshIcon(profileID string) {
	m.mu.Lock()
	mv := m.viewers[profileID]
	m.mu.Unlock()
	if mv != nil {
		_ = mv.send(viewerCommand{Op: "icon"})
	}
}

func (m *viewerManager) closeAll() { m.closeTarget("", "") }

// Empty name closes all viewers during desktop shutdown.
func (m *viewerManager) closeTarget(name, address string) {
	m.mu.Lock()
	all := make([]*managedViewer, 0, len(m.viewers))
	for id, mv := range m.viewers {
		if name != "" && (mv.avdName != name || mv.address != address) {
			continue
		}
		all = append(all, mv)
		delete(m.viewers, id)
	}
	m.mu.Unlock()
	for _, mv := range all {
		_ = mv.send(viewerCommand{Op: "close"})
		if mv.stdin != nil {
			_ = mv.stdin.Close()
		}
	}
}

func (m *viewerManager) refreshInstanceIcon(id string) {
	m.mu.Lock()
	var targets []*managedViewer
	for _, v := range m.viewers {
		if v.avdName == id {
			targets = append(targets, v)
		}
	}
	m.mu.Unlock()
	for _, v := range targets {
		_ = v.send(viewerCommand{Op: "icon"})
	}
}
