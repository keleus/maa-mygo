package workbench

import (
	"context"
	"errors"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/update"
)

// A build has its own lifetime. In particular, finishing or preempting the
// update that submitted it must not cancel its compiler process group.
func (s *service) startCompile(automatic bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.startCompileLocked(automatic)
}

func (s *service) startCompileLocked(automatic bool) error {
	if s.closing || s.status.Restart {
		return context.Canceled
	}
	if s.build != nil {
		return errors.New("已有 Core ML 编译正在进行")
	}
	if !automatic && (s.active != nil || len(s.waiting) != 0) {
		return errors.New("请在当前操作结束后启动编译")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	op := &operation{name: "build-coreml", started: time.Now(), ctx: ctx, cancel: cancel, done: make(chan struct{})}
	s.build = op
	s.initialCompileTried = true
	s.status.Compiling = true
	s.status.CanAutoInstall = false
	s.status.CompileMessage, s.status.CompileResult = "正在准备后台编译…", ""
	s.wg.Add(1)
	go s.compile(op)
	s.notify()
	return nil
}

func (s *service) cancelCompile() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.build != nil {
		s.build.cancel()
	}
}

func (s *service) compileProgress(message string, done, total int) {
	s.mu.Lock()
	s.status.CompileMessage, s.status.CompileDone, s.status.CompileTotal = message, done, total
	s.mu.Unlock()
	s.notify()
}

func (s *service) clearCompileLocked() {
	s.status.Compiling = false
	s.status.CompileMessage, s.status.CompileDone, s.status.CompileTotal = "", 0, 0
}

func (s *service) compile(op *operation) {
	defer s.wg.Done()
	defer op.cancel()
	// Keep compiler output out of the concurrent queue's execution history.
	log := s.journal.record
	log("开始 · Core ML 后台编译")
	err := s.update(op.ctx, s.editor.home, op.name, "alpha", update.Options{CompileProgress: s.compileProgress}, log)
	title := resultTitle("Core ML 后台编译", err)
	log(title + " · 总耗时 " + time.Since(op.started).Round(time.Millisecond).String())
	s.mu.Lock()
	s.build = nil
	s.clearCompileLocked()
	s.status.CompileResult = title
	s.status.Completed++
	if s.active == nil {
		s.status.Title = title
	}
	close(op.done)
	s.mu.Unlock()
	s.notify()
	s.signal()
}

// A task admitted during a build keeps the official core and the same resource
// layers for its whole worker lifetime, even if activation wins the startup race.
// The updater retains the official directory alongside every local Alpha.
func (s *service) jobRuntime(rt store.Runtime, log func(string)) store.Runtime {
	s.mu.Lock()
	official := s.active != nil && s.active.official
	s.mu.Unlock()
	if official {
		rt.Core = rt.OfficialCore()
		if log != nil {
			log("后台编译中，本次任务使用官方核心")
		}
	}
	return rt
}
