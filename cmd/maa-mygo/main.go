// Command maa-mygo hosts the native desktop, command line and isolated
// MaaCore workers. Only normal invocations take the instance lock.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	"github.com/keleus/maa-mygo/internal/client"
	"github.com/keleus/maa-mygo/internal/copilot"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/push"
	"github.com/keleus/maa-mygo/internal/schedule"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/transfer"
	"github.com/keleus/maa-mygo/internal/ui"
	"github.com/keleus/maa-mygo/internal/update"
	"github.com/keleus/maa-mygo/internal/workbench"
	"github.com/keleus/maa-mygo/internal/worker"
)

const usage = `MaaMyGO · Apple Silicon
  --version                   查看客户端版本
  --config 配置名             打开指定配置，不执行任务
  --init                      初始化或规范化 v1 配置
  --runtime                   查看当前核心、资源及上一组版本
  --check-client              检查本客户端的稳定版本
  --check [渠道]              查询 MaaCore，渠道可填 stable、beta 或 alpha
  --setup [渠道]              安装缺少的核心或切换渠道，随后同步资源
  --install [渠道]            单独安装或更新核心
  --resources / --rollback    仅同步资源和活动，或回退到上一组版本
  --install-coreml            下载并验证当前 Alpha 的 Core ML 加速包
  --use-official-core         切回同一 Alpha 的官方核心，保留资源
  --import 文件               导入 MaaMyGO、MaaMac 或 Windows JSON 配置
  --export [配置名]           输出已移除推送信息的单份 JSON
  --next / --daily [配置名]   查看下次定时或今日作战摘要
  --verify [配置名]           加载核心校验启用的任务，不连接设备
  --verify-task 任务UUID      校验当前配置中的单项任务
  --devices [配置名]          查看 ADB 设备
  --connect [配置名]          测试设备连接
  --launch-game [配置名]      启动蓝叠中的游戏，不执行任务队列
  --control [配置名]          通过标准输入的逐行 JSON 控制设备
  --run [配置名]              在已选设备执行任务队列`

func main() {
	// Control and probes load MaaCore directly. Re-exec before taking a lock
	// so libmalloc sees the same environment as a scheduled worker.
	if len(os.Args) > 1 && (os.Args[1] == "--control" || os.Args[1] == "--probe-runtime") {
		if env, changed := worker.CoreEnv(); changed {
			binary, err := os.Executable()
			if err == nil {
				err = syscall.Exec(binary, os.Args, env)
			}
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if (len(os.Args) == 1 || os.Args[1] == "--avd-app") && !store.TestMode() && !mygo.App.IsReady() {
			mygo.App.WhenReady(func() { mygo.Dialog.Error("无法启动 MaaMyGO", err.Error()); mygo.App.Quit() })
			_ = mygo.App.Run()
		}
		os.Exit(1)
	}
}

func arguments(args []string) (op, arg string, err error) {
	if len(args) == 0 {
		return "", "", nil
	}
	if len(args) > 2 || (len(args) == 2 && strings.TrimSpace(args[1]) == "") {
		return "", "", errors.New(usage)
	}
	op = args[0]
	if len(args) > 1 {
		arg = args[1]
	}
	switch op {
	case "--help", "--version", "--init", "--runtime", "--next", "--resources", "--rollback", "--check-client", "--worker", "--viewer", "--install-coreml", "--use-official-core":
		if len(args) != 1 {
			return "", "", errors.New("此操作不接受参数")
		}
	case "--avd-app", "--probe-runtime", "--import", "--verify-task", "--config":
		if len(args) != 2 {
			return "", "", errors.New(usage)
		}
	case "--check", "--setup", "--install":
		if arg != "" && arg != "stable" && arg != "beta" && arg != "alpha" {
			return "", "", errors.New("MaaCore 渠道应为 stable、beta 或 alpha")
		}
	case "--verify", "--export", "--control", "--connect", "--run", "--devices", "--launch-game", "--daily":
	default:
		return "", "", errors.New(usage)
	}
	return op, arg, nil
}

func run(args []string) error {
	op, arg, err := arguments(args)
	if err != nil {
		return err
	}
	switch op {
	case "--avd-app":
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		app, icon, err := device.RunAVDShortcut(ctx, arg)
		if err != nil {
			return err
		}
		return ui.RunViewer(ui.ViewerSpec{
			AVDName: app.Target.Name, Address: app.Target.Address, ADB: app.Target.ADB,
			Title: app.Title + " · " + app.Target.Name, Control: true, Icon: icon, Client: device.AVDGameClient(app.Package),
		}, nil)
	case "--help":
		fmt.Println(usage)
		return nil
	case "--version":
		fmt.Println(client.AppName, "v"+client.Version)
		return nil
	}
	home, err := store.Home()
	if err != nil {
		return err
	}
	switch op {
	case "--worker":
		return serve(home)
	case "--viewer":
		return runViewer(home)
	case "--probe-runtime":
		return probe(home, arg)
	case "", "--config":
		if store.TestMode() {
			return errors.New("测试模式禁止打开应用窗口")
		}
	}
	lock, err := store.Lock(home)
	if err != nil {
		return err
	}
	defer lock.Close()
	if op == "--runtime" {
		inst, err := store.ReadInstallation(home)
		if err != nil {
			return err
		}
		if _, err = inst.Active.Layers(home); err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(inst)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if op == "--install-coreml" || op == "--use-official-core" {
		if store.TestMode() && op != "--use-official-core" {
			return errors.New("测试环境已禁止联网安装加速核心")
		}
		return update.Run(ctx, home, strings.TrimPrefix(op, "--"), "alpha", logLine)
	}
	if op == "--check-client" {
		if store.TestMode() {
			return errors.New("测试环境已禁止联网检查客户端")
		}
		release, err := client.Check(ctx)
		if err == nil {
			fmt.Println(client.AppName, "v"+client.Version, "·", release.Label())
		}
		return err
	}
	for _, candidate := range model.ADBCandidates(os.Getenv("HOME")) {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			model.DefaultADB = candidate
			break
		}
	}
	file, s, err := store.LoadSettings(home)
	if err != nil {
		return err
	}
	switch op {
	case "--check", "--setup", "--install", "--resources", "--rollback":
		if store.TestMode() && op != "--rollback" {
			return errors.New("测试环境已禁止联网更新运行库")
		}
		channel := s.CoreChannel
		if arg != "" {
			channel = arg
		}
		return update.RunWithOptions(ctx, home, strings.TrimPrefix(op, "--"), channel, update.Options{}, logLine)
	case "--init":
		return file.Save(s)
	case "--import":
		data, err := transfer.ReadImport(home, arg)
		if err != nil {
			return err
		}
		next, note, err := transfer.ImportAt(ctx, home, arg, s, data)
		if err != nil {
			return err
		}
		if err = file.Save(next); err != nil {
			return err
		}
		fmt.Println(note)
		return nil
	case "--next":
		when, name, ok := schedule.Next(s, time.Now())
		if !ok {
			fmt.Println("暂无定时")
		} else {
			fmt.Println(when.Format("2006-01-02 15:04"), name)
		}
		return nil
	}
	if arg != "" && op != "--verify-task" {
		selected := slices.IndexFunc(s.Profiles, func(p model.Profile) bool { return p.Name == arg })
		if selected < 0 {
			return errors.New("没有同名配置")
		}
		s.Selected = selected
	}
	p := s.Profiles[s.Selected]
	switch op {
	case "--export":
		data, err := transfer.Export(p)
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	case "--control":
		return controlSession(home, p.WithoutPush())
	case "--devices":
		text, err := device.Detect(ctx, p.Device)
		if text != "" {
			fmt.Println(text)
		}
		return err
	case "--daily":
		lines, err := daily.Summary(home, p.ID, p.Device["client"].(string), time.Now(), 1)
		if err == nil {
			fmt.Println(strings.Join(lines, "\n"))
		}
		return err
	}
	binary, err := os.Executable()
	if err != nil {
		return err
	}
	runner := worker.Runner{Binary: binary, Lock: lock}
	if op == "" || op == "--config" {
		if _, statErr := os.Stat(filepath.Join(home, "settings.json")); op == "--config" || errors.Is(statErr, os.ErrNotExist) {
			if err = file.Save(s); err != nil {
				return err
			}
		}
		view, actions, closeSession := workbench.Start(home, file, s, runner)
		defer closeSession()
		return ui.Run(view, actions)
	}
	if op == "--verify" || op == "--verify-task" {
		view, actions := workbench.New(home, file, s, func(ctx context.Context, rt store.Runtime, p model.Profile, log func(string)) error {
			if err := copilot.Prepare(ctx, home, p, log); err != nil {
				return err
			}
			return runner.Verify(ctx, rt, p, log)
		})
		id := ""
		if op == "--verify-task" {
			id = arg
		}
		if err = actions.Verify(ctx, view, id, logLine); err != nil {
			return err
		}
		logLine("队列验证通过")
		return nil
	}
	mode := map[string]string{"--run": "Run", "--connect": "Connect", "--launch-game": "LaunchGame"}[op]
	if mode == "" {
		return errors.New(usage)
	}
	execute := func(log func(string)) error {
		state, err := store.ReadInstallation(home)
		if err != nil {
			return err
		}
		var report *push.Run
		if mode == "Run" {
			report = push.Track(&runner, p, mode)
			if err = copilot.Prepare(ctx, home, p.WithoutPush(), log); err != nil {
				return err
			}
		}
		err = runner.Execute(ctx, state.Active, p.WithoutPush(), mode, log)
		if report != nil && !store.TestMode() && !errors.Is(err, worker.ErrSkipped) {
			report.Finish(err, home, state.Active).Dispatch(context.Background(), p, s, log)
		}
		return err
	}
	if mode == "Run" {
		err = workbench.RunWithHistory(home, p.Name, logLine, execute)
	} else {
		err = execute(logLine)
	}
	if errors.Is(err, worker.ErrSkipped) {
		return nil
	}
	return err
}

func logLine(s string) {
	fmt.Println("@maa", strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}
