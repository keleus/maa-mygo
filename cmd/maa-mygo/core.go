package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/keleus/maa-mygo/internal/control"
	"github.com/keleus/maa-mygo/internal/daily"
	"github.com/keleus/maa-mygo/internal/device"
	"github.com/keleus/maa-mygo/internal/execution"
	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/rest"
	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/worker"
)

func serve(home string) error {
	lock, err := worker.InheritedLock(home)
	if err != nil {
		return err
	}
	defer lock.Close()
	if os.Getenv("MAA_MAC_TEST") != "" || os.Getenv("MAA_MAC_SMOKE") != "" {
		if err := os.Chdir(home); err != nil {
			return err
		}
	}
	return worker.Serve(os.Stdin, os.Stdout, func(ctx context.Context, req worker.Request) error {
		emit := func(plan rest.Plan) error {
			data, err := json.Marshal(plan)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(os.Stdout, rest.Prefix+string(data))
			return err
		}
		if req.Mode == execution.Rest {
			return execution.Revisit(ctx, home, req.Runtime, req.Profile, req.Rooms, req.Before, logLine, emit)
		}
		events := execution.Events{
			Rest: emit,
			Progress: func(update worker.Progress) {
				data, _ := json.Marshal(update)
				fmt.Fprintln(os.Stdout, worker.ProgressPrefix+string(data))
			},
		}
		if req.Sessions {
			events.Session = func(session daily.Session) { worker.WriteSession(os.Stdout, session) }
		}
		return execution.ExecuteWithEvents(ctx, home, req.Runtime, req.Profile, req.Mode, logLine, events)
	}, os.Exit)
}

// An OS thread owns the handle for its whole lifetime, including destruction.
// The GUI process never enters this function.
func withCore(cfg maacore.Config, use func(*maacore.Core) error) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	c, err := maacore.Open(cfg)
	if err != nil {
		return err
	}
	defer c.Close()
	return use(c)
}

func probe(home, raw string) error {
	var rt store.Runtime
	if err := json.Unmarshal([]byte(raw), &rt); err != nil {
		return errors.New("核心安装信息无效")
	}
	layers, err := rt.Layers(home)
	if err != nil {
		return err
	}
	// A background build may probe its candidate while the official core
	// is running. Give the probe its own MaaCore logs and writable state.
	if rt.Core != rt.OfficialCore() {
		dir, err := os.MkdirTemp(home, ".coreml-probe-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		home = dir
	}
	return withCore(maacore.Config{Home: home, Version: rt.Core, Layers: layers}, func(c *maacore.Core) error {
		if strings.HasSuffix(rt.Core, store.PrebuiltCoreMLSuffix) && os.Getenv("MAA_MYGO_DISABLE_COREML") != "1" {
			if err := c.ProbeCoreML(); err != nil {
				return err
			}
		}
		logLine("核心加载验证通过 · " + c.Version())
		return nil
	})
}

// controlSession is the direct CLI control entry. It accepts saved production
// devices, while automated environments are pinned to the isolated fake-adb.
func controlSession(home string, p model.Profile) error {
	p = p.WithoutPush()
	if err := p.Validate(); err != nil {
		return err
	}
	if err := execution.GuardDevice(home, p); err != nil {
		return err
	}
	inst, err := store.ReadInstallation(home)
	if err != nil {
		return err
	}
	layers, err := inst.Active.Layers(home)
	if err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := device.Prepare(ctx, layers, &p, execution.Connect, logLine); err != nil {
		return err
	}
	return withCore(maacore.Config{Home: home, Version: inst.Active.Core, Layers: layers, Device: p.Device}, func(c *maacore.Core) error {
		if err := c.ConnectWithLog(ctx, logLine); err != nil {
			return err
		}
		logLine("设备已连接")
		return control.RunWithLimit(ctx, c, p.Device, os.Stdin, os.Stdout, time.Duration(p.RunLimitMinutes)*time.Minute)
	})
}
