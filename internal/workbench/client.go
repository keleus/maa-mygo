package workbench

import (
	"context"
	"errors"
	"time"

	"github.com/keleus/maa-mygo/internal/client"
	"github.com/keleus/maa-mygo/internal/store"
)

// The active operation exclusively owns release and prepared. Only derived
// status flags are shared with the desktop.
func (s *service) clientAction(ctx context.Context, name, arg string, log func(string)) error {
	if store.TestMode() {
		return errors.New("测试环境禁止联网或安装客户端")
	}
	switch name {
	case "auto-client", "check-client":
		release, err := client.Check(ctx)
		if err != nil {
			return err
		}
		s.mu.Lock()
		old := s.prepared
		if s.release != release {
			s.prepared = nil
		} else {
			old = nil
		}
		s.release = release
		s.autoBlocked = false
		s.status.Client = release.Label()
		s.status.CanDownload = release.Downloadable() && s.prepared == nil
		s.status.CanInstall = s.prepared != nil
		s.mu.Unlock()
		old.Close()
		log(release.Label())
		return nil
	case "download-client":
		cfg := s.editor.settings()
		if arg == "auto" && (!cfg.AutoClient || !cfg.AutoInstallClient) {
			return context.Canceled
		}
		prepared, err := client.Prepare(ctx, s.editor.home, s.release, log)
		if err != nil {
			s.mu.Lock()
			s.autoBlocked = !errors.Is(err, context.Canceled)
			s.mu.Unlock()
			return err
		}
		s.mu.Lock()
		old := s.prepared
		s.prepared = prepared
		s.autoBlocked = false
		s.status.CanDownload = false
		s.status.CanInstall = true
		s.status.Client = prepared.Tag + " 已下载，等待安装"
		s.mu.Unlock()
		old.Close()
		return nil
	case "install-client":
		cfg := s.editor.settings()
		s.mu.Lock()
		allowed := arg == "confirm" || arg == "auto" && cfg.Onboarding == "complete" && cfg.AutoClient && cfg.AutoInstallClient && s.status.CanAutoInstall
		busy := s.editing || len(s.waiting) != 0 || len(s.revisits) != 0 || imminent(cfg, time.Now())
		s.status.CanAutoInstall = false
		s.mu.Unlock()
		if !allowed || s.prepared == nil {
			return errors.New("请先下载并确认安装")
		}
		if busy {
			return errors.New("请等编辑、定时任务和智能休息完成后再安装")
		}
		err := s.prepared.Install(ctx, s.release)
		s.mu.Lock()
		s.autoBlocked = true
		s.status.Restart = err == nil
		s.mu.Unlock()
		return err
	}
	return errors.New("未知客户端操作")
}
