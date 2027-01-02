// Package worker runs offline validation in a disposable process. The GUI
// never loads a native library or sends the notification targets to a child.
package worker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/store"
)

type Request struct {
	Runtime  store.Runtime `json:"runtime"`
	Profile  model.Profile `json:"profile"`
	Mode     string        `json:"mode"`
	Sessions bool          `json:"sessions,omitempty"`
	Rooms    int           `json:"rooms,omitempty"`
	Before   *time.Time    `json:"before,omitempty"`
}

const (
	maxRequest = 64 << 20
	maxLogLine = 1 << 20
	maxRest    = 256
	completed  = "@maamac:worker-completed"
	skipped    = "@maamac:worker-skipped"
	// verified is accepted for compatibility with the first Verify worker.
	// New workers emit completed for every mode.
	verified = "@maamac:verified"
	lockFlag = "MAA_MAC_WORKER_LOCK"
)

// ErrSkipped means that a valid queue had no work for this game day, or that
// it completed without touching a device. Callers must not run completion
// actions for this result.
var ErrSkipped = errors.New("本轮没有需要执行的设备任务")

var modes = map[string]bool{
	"Verify": true, "Connect": true, "Run": true, "Queue": true,
	"Scheduled": true, "LaunchGame": true, "CloseGame": true, "Rest": true,
}

const ProgressPrefix = "@maamac:node:"
const sessionPrefix = "@maamac:session:"

// WriteSession publishes final combat totals, never individual callbacks.
// An oversized optional summary must not invalidate an otherwise successful job.
func WriteSession(w io.Writer, session daily.Session) {
	if data, err := json.Marshal(session); err == nil && len(sessionPrefix)+len(data) <= maxLogLine {
		fmt.Fprintln(w, sessionPrefix+string(data))
	}
}

type Progress struct {
	// One-based row in the submitted Copilot book. Zero means the whole task.
	CopilotRow int `json:"copilot_row,omitempty"`
	// One-based Infrast plan, after resolving the time or rotation cursor.
	ShiftNumber int `json:"shift_number,omitempty"`
	// Terminal updates can include observed results, never raw callback text.
	RecruitLevel int             `json:"recruit_level,omitempty"`
	TimedOut     bool            `json:"timed_out,omitempty"`
	ID           string          `json:"id"`
	State        model.TaskState `json:"state"`
}

type Runner struct {
	OnProgress func(Progress)
	OnSession  func(daily.Session)
	Binary     string
	Lock       *os.File
	OnRest     func(rest.Plan)
}

func (r Runner) Verify(ctx context.Context, rt store.Runtime, p model.Profile, log func(string)) error {
	return r.Execute(ctx, rt, p, "Verify", log)
}

// CoreEnv configures libmalloc before the process starts. Setting this inside
// Go main is too late. Keep an explicit caller override and leave the UI alone.
func CoreEnv() (env []string, changed bool) {
	env = os.Environ()
	if _, set := os.LookupEnv("MallocLargeCache"); runtime.GOOS == "darwin" && !set {
		return append(env, "MallocLargeCache=0"), true
	}
	return env, false
}

// Execute runs one isolated MaaCore job. Non-queue operations retain the
// existing two-minute parent deadline; queue jobs are bounded by the caller
// and the profile's run limit inside the worker.
func (r Runner) Execute(ctx context.Context, rt store.Runtime, p model.Profile, mode string, log func(string)) error {
	if !modes[mode] {
		return errors.New("未知工作进程模式")
	}
	if mode == "Verify" || mode == "Connect" || mode == "LaunchGame" || mode == "CloseGame" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 120*time.Second)
		defer cancel()
	}
	req := Request{Runtime: rt, Profile: p.WithoutPush(), Mode: mode, Sessions: r.OnSession != nil}
	cmd := exec.Command(r.Binary, "--worker")
	if r.Lock == nil {
		return errors.New("缺少实例锁")
	}
	cmd.ExtraFiles = []*os.File{r.Lock}
	env, _ := CoreEnv()
	cmd.Env = append(env, lockFlag+"=3")
	return r.supervise(ctx, cmd, req, log, 10*time.Second)
}

// Revisit executes one previously validated smart-rest revisit. The child
// revalidates the task and returns any follow-up plan through OnRest.
func (r Runner) Revisit(ctx context.Context, rt store.Runtime, p model.Profile, rooms int, before *time.Time, log func(string)) error {
	if rooms < 1 || rooms > 4 {
		return errors.New("智能休息宿舍数量无效")
	}
	req := Request{Runtime: rt, Profile: p.WithoutPush(), Mode: "Rest", Rooms: rooms, Before: before}
	cmd := exec.Command(r.Binary, "--worker")
	if r.Lock == nil {
		return errors.New("缺少实例锁")
	}
	cmd.ExtraFiles = []*os.File{r.Lock}
	env, _ := CoreEnv()
	cmd.Env = append(env, lockFlag+"=3")
	return r.supervise(ctx, cmd, req, log, 10*time.Second)
}

// InheritedLock must run before starting any subprocess, including ADB.
func InheritedLock(home string) (*os.File, error) {
	if os.Getenv(lockFlag) != "3" {
		return nil, errors.New("工作进程缺少父进程锁")
	}
	syscall.CloseOnExec(3)
	f := os.NewFile(3, "instance.lock")
	info, err := f.Stat()
	current, e := os.Lstat(home + "/instance.lock")
	if err != nil || e != nil || !os.SameFile(info, current) || !info.Mode().IsRegular() ||
		syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, errors.New("工作进程锁无效")
	}
	os.Unsetenv(lockFlag)
	return f, nil
}

// os/exec drains both pipes concurrently before returning from Wait. We only
// forward the app's own status lines, never arbitrary native stderr.
type output struct {
	progress      func(Progress)
	session       func(daily.Session)
	line          []byte
	bad, ok, skip bool
	log           func(string)
	failure       string
	rests         []rest.Plan
	protocol      error
}

func (o *output) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		chunk := p
		if i >= 0 {
			chunk = p[:i]
		}
		if len(o.line)+len(chunk) > maxLogLine {
			o.bad = true
			o.line = nil
		} else if !o.bad {
			o.line = append(o.line, chunk...)
		}
		if i < 0 {
			break
		}
		if !o.bad {
			line := strings.TrimSuffix(string(o.line), "\r")
			switch {
			case line == completed || line == verified:
				o.ok = true
			case line == skipped:
				o.skip = true
			case strings.HasPrefix(line, "@maa ") && o.log != nil:
				o.log(strings.TrimPrefix(line, "@maa "))
			case strings.HasPrefix(line, "@maamac:error:"):
				o.failure = strings.TrimPrefix(line, "@maamac:error:")
			case strings.HasPrefix(line, ProgressPrefix) && o.progress != nil:
				var update Progress
				if json.Unmarshal([]byte(strings.TrimPrefix(line, ProgressPrefix)), &update) == nil {
					switch update.State {
					case model.Running, model.Completed, model.Skipped, model.Failed, model.Stopped:
						o.progress(update)
					}
				}
			case strings.HasPrefix(line, sessionPrefix) && o.session != nil:
				var session daily.Session
				if json.Unmarshal([]byte(strings.TrimPrefix(line, sessionPrefix)), &session) == nil && session.EndTime != nil && !session.Empty() {
					o.session(session)
				}
			case strings.HasPrefix(line, rest.Prefix):
				if len(o.rests) >= maxRest {
					o.protocol = errors.New("工作进程返回的智能休息计划过多")
					break
				}
				var plan rest.Plan
				if err := json.Unmarshal([]byte(strings.TrimPrefix(line, rest.Prefix)), &plan); err != nil {
					o.protocol = errors.New("工作进程返回的智能休息计划无效")
				} else {
					o.rests = append(o.rests, plan)
				}
			}
		}
		o.line = o.line[:0]
		p = p[i+1:]
	}
	return n, nil
}

func supervise(ctx context.Context, cmd *exec.Cmd, req Request, log func(string), grace time.Duration) error {
	return (Runner{}).supervise(ctx, cmd, req, log, grace)
}

func (r Runner) supervise(ctx context.Context, cmd *exec.Cmd, req Request, log func(string), grace time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	msg, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(msg)+1 > maxRequest {
		return errors.New("验证请求过大")
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	defer stdin.Close()
	out := &output{log: log, progress: r.OnProgress, session: r.OnSession}
	cmd.Stdout = out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = grace
	if err = cmd.Start(); err != nil {
		return err
	}
	// A blocked child must not make cancellation wait for a large request
	// to drain. Exactly one goroutine owns writes on the input pipe.
	stop := make(chan struct{})
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		if _, e := stdin.Write(append(msg, '\n')); e != nil {
			stdin.Close()
			return
		}
		<-stop
		if ctx.Err() != nil {
			_, _ = io.WriteString(stdin, "stop\n")
		}
	}()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	canceled := false
	select {
	case err = <-done:
		close(stop)
	case <-ctx.Done():
		canceled = true
		close(stop)
		select {
		case <-done:
		case <-time.After(grace):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	stdin.Close()
	<-wrote
	if canceled {
		return ctx.Err()
	}
	if out.bad {
		return errors.New("工作进程输出超出限制")
	}
	if out.failure != "" {
		return errors.New(out.failure)
	}
	if out.protocol != nil {
		return out.protocol
	}
	if err != nil {
		return fmt.Errorf("核心验证进程异常退出 · %w", err)
	}
	if out.skip {
		if out.ok || len(out.rests) != 0 {
			return errors.New("工作进程返回了冲突的完成状态")
		}
		return ErrSkipped
	}
	if !out.ok {
		if req.Mode == "Verify" {
			return errors.New("未收到验证完成标记")
		}
		return errors.New("未收到工作进程完成标记")
	}
	for _, plan := range out.rests {
		if _, err := rest.NewRevisit(req.Profile, plan); err != nil {
			return fmt.Errorf("工作进程返回的智能休息计划无效 · %w", err)
		}
	}
	if r.OnRest != nil {
		for _, plan := range out.rests {
			r.OnRest(plan)
		}
	}
	return nil
}

func readRequest(r *bufio.Reader) (Request, error) {
	var req Request
	var data []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(data)+len(part) > maxRequest {
			return req, errors.New("工作进程请求过大")
		}
		data = append(data, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return req, errors.New("工作进程请求不完整")
		}
		break
	}
	if err := json.Unmarshal(data, &req); err != nil {
		return req, errors.New("工作进程请求格式无效")
	}
	if !modes[req.Mode] || len(req.Profile.Push) != 0 {
		return req, errors.New("工作进程模式无效或请求包含推送凭据")
	}
	if req.Mode == "Rest" {
		if req.Rooms < 1 || req.Rooms > 4 {
			return req, errors.New("智能休息请求无效")
		}
	} else if req.Rooms != 0 || req.Before != nil {
		return req, errors.New("工作进程请求包含不适用的智能休息参数")
	}
	return req, nil
}

type Handler func(context.Context, Request) error

// Serve uses stdin lifetime as a lease on the job. Both a Stop line and EOF
// cancel it. A native function can block indefinitely, so there is a bounded
// grace period even after the parent process is gone.
func Serve(in io.Reader, out io.Writer, handle Handler, terminate func(int)) error {
	reader := bufio.NewReader(in)
	req, err := readRequest(reader)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	defer close(done)
	go func() {
		_, _ = reader.ReadByte()
		cancel()
		select {
		case <-done:
		case <-time.After(8 * time.Second):
			terminate(130)
		}
	}()
	if err = handle(ctx, req); err == nil {
		err = ctx.Err()
	}
	if errors.Is(err, ErrSkipped) && ctx.Err() == nil {
		_, writeErr := fmt.Fprintln(out, skipped)
		return writeErr
	}
	if err != nil {
		fmt.Fprintln(out, "@maamac:error:"+oneLine(err.Error()))
		return err
	}
	_, err = fmt.Fprintln(out, completed)
	return err
}

func oneLine(s string) string { return strings.NewReplacer("\n", " ", "\r", " ").Replace(s) }
