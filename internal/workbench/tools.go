package workbench

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/copilot"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/host"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/push"
	"github.com/keleus/maa-mygo/internal/results"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/transfer"
)

func (s *service) tool(ctx context.Context, cfg *model.Settings, p model.Profile, name, arg string, log func(string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if log == nil {
		log = func(string) {}
	}
	home := s.editor.home
	report := func(note string, err error) error {
		if err == nil && note != "" {
			log(note)
		}
		return err
	}
	switch name {
	case "apk-settings":
		return device.OpenGameUpdateSettings(ctx, p, log)
	case "install-apk":
		if err := device.InstallAPK(ctx, p, arg, log); err != nil {
			return err
		}
		if arg != "" {
			if device.CacheProfileIconFromAPK(home, p.ID, arg) == nil {
				s.viewers.refreshIcon(p.ID)
			}
		}
		return nil
	case "avd-icon-extract":
		if err := device.ExtractInstalledAVDIcon(ctx, home, p, log); err != nil {
			return err
		}
		s.viewers.refreshIcon(p.ID)
		return nil
	case "avd-icon-file":
		if err := device.SaveProfileIconFromFile(home, p.ID, arg); err != nil {
			return err
		}
		s.viewers.refreshIcon(p.ID)
		log("已更新 AVD 窗口图标")
		return nil
	case "avd-icon-clear":
		if err := device.ClearProfileIcon(home, p.ID); err != nil {
			return err
		}
		s.viewers.refreshIcon(p.ID)
		log("已恢复默认窗口图标")
		return nil
	case "detect-adb":
		return report(device.Detect(ctx, p.Device))
	case "request-notifications":
		return host.RequestNotifications(ctx)
	case "test-push":
		if arg != "" {
			var err error
			p, err = barkTestProfile(p, arg)
			if err != nil {
				return err
			}
		}
		return testDestinations(ctx, cfg, p, log)
	case "export":
		if !filepath.IsAbs(arg) {
			return errors.New("请选择导出位置")
		}
		return transfer.ExportFile(home, arg, p)
	case "import", "import-roster":
		if !filepath.IsAbs(arg) {
			return errors.New("请选择要导入的 JSON 文件")
		}
		data, err := transfer.ReadImport(home, arg)
		if err != nil {
			return err
		}
		if name == "import-roster" {
			_, layers := activeResources(home)
			return report(results.ImportRoster(home, p.ID, layers, data))
		}
		var note string
		_, err = s.editor.configure(func(current *model.Settings) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			next, message, err := transfer.ImportAt(ctx, home, arg, current, data)
			if err != nil {
				return err
			}
			*current, note = *next, message
			return nil
		})
		return report(note, err)
	case "import-daily":
		if err := checkToolFile(home, arg); err != nil {
			return err
		}
		return report(daily.Import(home, p.ID, []string{arg}))
	case "daily":
		days, err := strconv.Atoi(arg)
		if err != nil || (days != 1 && days != 7 && days != 30) {
			return errors.New("请选择最近 1、7 或 30 天")
		}
		client, _ := p.Device["client"].(string)
		lines, err := daily.Summary(home, p.ID, client, time.Now(), days)
		if err != nil {
			return err
		}
		for _, line := range lines {
			log(line)
		}
		return nil
	case "copilot-add", "copilot-fetch":
		_, layers := activeResources(home)
		if name == "copilot-fetch" {
			return s.restoreBook(ctx, p, layers, log)
		}
		// Inspect also accepts a multiline mix of operation codes and paths.
		// Apply the same test boundary to each absolute path in that input.
		if store.TestMode() {
			source := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), "\ufeff"))
			if !strings.HasPrefix(source, "{") {
				for line := range strings.SplitSeq(source, "\n") {
					if path := strings.TrimSpace(line); filepath.IsAbs(path) {
						if err := checkToolFile(home, path); err != nil {
							return err
						}
					}
				}
			}
		}
		entries, err := copilot.Inspect(ctx, home, layers, arg)
		if err != nil {
			return err
		}
		var note string
		err = s.editBook(ctx, p, func(current *model.Profile) error {
			book := &current.Copilot
			if !book.Multi && len(entries) == 1 {
				book.Single = &entries[0]
				note = "已载入作业 · " + entries[0].Title
				return nil
			}
			book.Multi = true
			before := len(book.Items)
			for _, entry := range entries {
				if !slices.ContainsFunc(book.Items, func(row model.Entry) bool {
					return row.Filename == entry.Filename && row.IsRaid == entry.IsRaid
				}) {
					book.Items = append(book.Items, entry)
				}
			}
			note = fmt.Sprintf("已添加 %d 项，请勾选要运行的作业", len(book.Items)-before)
			return nil
		})
		return report(note, err)
	case "copilot-queue", "copilot-verify", "copilot-run":
		task, err := copilot.Task(p.Copilot)
		if err != nil {
			return err
		}
		if name == "copilot-queue" {
			task.Enabled = false
			err = s.editBook(ctx, p, func(current *model.Profile) error {
				current.Tasks = append(current.Tasks, task)
				return nil
			})
			return report("已加入任务队列，默认关闭", err)
		}
		mode := "Run"
		if name == "copilot-verify" {
			mode = "Verify"
		}
		job := singleToolProfile(p, task)
		if name == "copilot-run" {
			s.journal.beginRun(job, name)
		}
		return s.performRun(ctx, job, mode, nil, log)
	case "recognize", "video":
		var task model.Task
		if name == "video" {
			if err := checkToolFile(home, arg); err != nil {
				return err
			}
			task = model.NewTask("VideoRecognition")
			task.Params = map[string]any{"filename": arg}
		} else {
			switch arg {
			case "Depot", "OperBox":
				task = model.NewTask(arg)
			case "Recruit":
				// Zero attempts alone still permits tapping preferred tags.
				task = model.DraftTask(arg)
				task.Enabled, task.Name = true, "公招标签识别"
				task.Params["report_to_penguin"] = false
				task.Params["report_to_yituliu"] = false
			default:
				return errors.New("请选择仓库、干员或公招标签识别")
			}
		}
		return s.performRun(ctx, singleToolProfile(p, task), "Run", nil, log)
	default:
		return fmt.Errorf("不支持的操作 %q", name)
	}
}

// A one-shot action must never inherit the queue's startup, host actions,
// timers, or external delivery credentials. Keep the ID for result routing.
func singleToolProfile(p model.Profile, task model.Task) model.Profile {
	p = p.WithoutPush()
	p.Tasks = []model.Task{task}
	p.Timers, p.AfterQueue = nil, nil
	p.Notify, p.BackHome, p.ScheduledPower = false, false, false
	p.ReminderMinutes = 0
	p.Device["launch"], p.Device["avd_name"] = "", ""
	p.Device["launch_hidden"], p.Device["bluestacks_fullscreen"] = false, false
	return p
}

func checkToolFile(home, path string) error {
	if !filepath.IsAbs(path) {
		return errors.New("请选择本地文件")
	}
	if store.TestMode() {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(home, real)
		if err != nil || !filepath.IsLocal(rel) {
			return errors.New("请选择测试目录内的文件")
		}
	}
	if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() {
		return errors.New("找不到所选文件或文件不是普通文件")
	}
	return nil
}

// Restrict the test snapshot to one device. Do not pass a key or URL
// through the action argument or modify any of the saved opt-ins.
func barkTestProfile(p model.Profile, arg string) (model.Profile, error) {
	n, err := strconv.Atoi(arg)
	devices := push.Destinations(p, push.Bark)
	if err != nil || n < 1 || n > len(devices) || !devices[n-1].Enabled {
		return model.Profile{}, errors.New("请先启用要测试的 Bark 设备")
	}
	p.Push = nil
	push.SetDestinations(&p, push.Bark, devices[n-1:n])
	return p, nil
}

func testDestinations(ctx context.Context, cfg *model.Settings, p model.Profile, log func(string)) error {
	if store.TestMode() {
		return errors.New("测试模式禁止发送外部推送")
	}
	sent, failed := push.Dispatch(ctx, p, cfg, push.EventTest, log)
	if err := ctx.Err(); err != nil {
		return err
	}
	if sent+failed == 0 {
		return errors.New("请先启用一个推送渠道")
	}
	if failed > 0 {
		return errors.New("部分推送未能送达，请查看运行记录")
	}
	return nil
}

// Loading may take a network round trip. Commit against the current profile
// under the editor lock, keeping timer claims and unrelated edits intact.
func (s *service) editBook(ctx context.Context, original model.Profile, edit func(*model.Profile) error) error {
	_, err := s.editor.configure(func(settings *model.Settings) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		for i := range settings.Profiles {
			p := &settings.Profiles[i]
			if p.ID == original.ID {
				if !reflect.DeepEqual(p.Copilot, original.Copilot) {
					return errors.New("作业列表已更改，请重新选择")
				}
				return edit(p)
			}
		}
		return errors.New("配置已被删除")
	})
	return err
}

func (s *service) restoreBook(ctx context.Context, p model.Profile, layers []string, log func(string)) error {
	source := func(row *model.Entry) string {
		if row == nil || row.WindowsID == nil || strings.HasPrefix(row.Filename, "local://") {
			return ""
		}
		return fmt.Sprintf("maa://%d", *row.WindowsID)
	}
	pending := make([]string, 0, len(p.Copilot.Items)+1)
	add := func(row *model.Entry) {
		if key := source(row); key != "" && !slices.Contains(pending, key) {
			pending = append(pending, key)
		}
	}
	add(p.Copilot.Single)
	for i := range p.Copilot.Items {
		add(&p.Copilot.Items[i])
	}
	if len(pending) == 0 {
		return errors.New("没有需要补齐的作业")
	}
	// A batch may return two difficulty variants per source. Stay within
	// Inspect's 200-row limit and retain the original Windows row choices.
	loaded := make(map[string]model.Entry, len(pending))
	for chunk := range slices.Chunk(pending, 100) {
		entries, err := copilot.Inspect(ctx, s.editor.home, layers, strings.Join(chunk, "\n"))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			loaded[entry.Filename] = entry
		}
	}
	if len(loaded) != len(pending) {
		return errors.New("未能补齐全部作业，请稍后重试")
	}
	err := s.editBook(ctx, p, func(current *model.Profile) error {
		replace := func(row *model.Entry) {
			if entry, ok := loaded[source(row)]; ok {
				entry.Checked = row.Checked
				if entry.Kind == "Normal" {
					entry.IsRaid, entry.NavNameOverride = row.IsRaid, row.NavNameOverride
				}
				*row = entry
			}
		}
		replace(current.Copilot.Single)
		for i := range current.Copilot.Items {
			replace(&current.Copilot.Items[i])
		}
		return nil
	})
	if err == nil {
		log(fmt.Sprintf("已补齐 %d 份作业，请核对关卡和勾选项", len(loaded)))
	}
	return err
}

func (s *service) checkAPK(ctx context.Context, path string, report func(string)) (APKUpdate, error) {
	var result APKUpdate
	err := s.manual(ctx, "check-apk", report, func(ctx context.Context, log func(string)) error {
		cfg := s.editor.settings()
		profile := cfg.Profiles[cfg.Selected]
		update, err := device.CheckAPKUpdate(ctx, profile, path, log)
		if err != nil {
			return err
		}
		result.Summary = update.Summary()
		result.Apply = func(ctx context.Context, report func(string)) error {
			return s.manual(ctx, "update-apk", report, func(ctx context.Context, log func(string)) error {
				cfg := s.editor.settings()
				current := cfg.Profiles[cfg.Selected]
				if current.ID != profile.ID || !reflect.DeepEqual(current.Device, profile.Device) {
					return errors.New("设备配置已变化，请重新检查 APK")
				}
				if err := update.Apply(ctx, log); err != nil {
					return err
				}
				if device.CacheProfileIconFromAPK(s.editor.home, profile.ID, path) == nil {
					s.viewers.refreshIcon(profile.ID)
				}
				return nil
			})
		}
		return nil
	})
	return result, err
}

func (s *service) createAVD(ctx context.Context, setup device.AVDSetup, log func(string)) error {
	return s.manual(ctx, "setup-avd", log, func(ctx context.Context, log func(string)) error {
		cfg := s.editor.settings()
		p := cfg.Profiles[cfg.Selected]
		binding, err := device.SetupAVD(ctx, cfg, setup, log)
		if err != nil {
			return err
		}
		if !setup.Hidden {
			defer func() {
				if ctx.Err() == nil {
					target := device.AVDTarget{Name: setup.Name, Address: binding["address"].(string), ADB: binding["adb"].(string)}
					if err := s.viewAVD(target, true); err != nil {
						log("请在管理列表点「查看」重新打开画面 · " + err.Error())
					}
				}
			}()
		}
		if !setup.Bind {
			return nil
		}
		_, err = s.editor.configure(func(current *model.Settings) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			target := &current.Profiles[current.Selected]
			if target.ID != p.ID || !reflect.DeepEqual(target.Device, p.Device) {
				return errors.New("设备配置已变化，未修改当前绑定")
			}
			if p.Device["avd_name"] == "" {
				target.ADBDebug = model.ADBDebug{
					Address: p.Device["address"].(string), ADB: p.Device["adb"].(string),
					Launch: p.Device["launch"].(string), Hidden: p.Device["launch_hidden"].(bool),
					Fullscreen: p.Device["bluestacks_fullscreen"].(bool),
				}
			}
			target.Device = binding
			return nil
		})
		if err == nil && setup.APK != "" {
			if device.CacheProfileIconFromAPK(s.editor.home, p.ID, setup.APK) == nil {
				s.viewers.refreshIcon(p.ID)
			}
		}
		return err
	})
}

func (s *service) avdApps(ctx context.Context, name, adb string, log func(string)) (apps device.AVDApps, err error) {
	err = s.manual(ctx, "avd-apps", log, func(ctx context.Context, log func(string)) error {
		var e error
		apps, e = device.ListAVDApps(ctx, s.editor.settings(), name, adb, log)
		return e
	})
	return apps, err
}

func (s *service) avdShortcut(ctx context.Context, target device.AVDTarget, pkg, dest string, log func(string)) error {
	return s.manual(ctx, "avd-shortcut", log, func(ctx context.Context, log func(string)) error {
		return device.CreateAVDShortcut(ctx, target, pkg, dest, log)
	})
}

func (s *service) startAVD(ctx context.Context, name, adb string, hidden bool, log func(string)) error {
	return s.manual(ctx, "avd-start", log, func(ctx context.Context, log func(string)) error {
		target, err := device.StartManagedAVD(ctx, s.editor.settings(), name, adb, hidden, log)
		if err != nil || hidden {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return s.viewAVD(target, true)
	})
}

func (s *service) closeAVD(ctx context.Context, target device.AVDTarget, log func(string)) error {
	if _, ok := model.AVDPort(target.Address); !ok || !model.ValidAVDName(target.Name) {
		return errors.New("请先选择有效的 AVD")
	}
	return s.manual(ctx, "avd-close", log, func(ctx context.Context, log func(string)) error {
		log("正在关闭 " + target.Name + " · " + target.Address)
		if err := host.Perform(ctx, "close_emulator", map[string]any{
			"avd_name": target.Name, "address": target.Address, "adb": target.ADB,
		}); err != nil {
			return err
		}
		s.viewers.closeTarget(target.Name, target.Address)
		return nil
	})
}

func (s *service) resolveAVD(ctx context.Context, name, adb string, log func(string)) (target device.AVDTarget, err error) {
	err = s.manual(ctx, "resolve-avd", log, func(ctx context.Context, log func(string)) error {
		var e error
		target, e = device.ResolveAVD(ctx, s.editor.settings(), name, adb)
		return e
	})
	return target, err
}
