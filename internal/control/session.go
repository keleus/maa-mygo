package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/coreevents"
	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
)

type controller interface {
	coreevents.Core
	Append(string, map[string]any) (int32, error)
	SetParams(int32, map[string]any) error
	Start() error
	Stop() error
	BorrowScreenshot(context.Context, string) ([]byte, error)
	Click(context.Context, int32, int32) error
}

type session struct {
	core     controller
	device   map[string]any
	out      io.Writer
	tasks    map[int32]model.Task
	batch    *coreevents.Batch
	done     bool
	limit    time.Duration
	deadline time.Time
}

// Run services an already connected core on the caller's locked thread.
// The caller owns Close. No saved tasks or completion actions are executed.
func Run(ctx context.Context, c *maacore.Core, device map[string]any, in io.Reader, out io.Writer) error {
	return RunWithLimit(ctx, c, device, in, out, 0)
}

// RunWithLimit starts a fresh execution limit for every start command. Idle
// time between batches does not consume it. Zero disables the per-batch limit.
func RunWithLimit(ctx context.Context, c *maacore.Core, device map[string]any, in io.Reader, out io.Writer, limit time.Duration) error {
	return run(ctx, c, device, in, out, limit)
}

func run(ctx context.Context, c controller, device map[string]any, in io.Reader, out io.Writer, limit time.Duration) (err error) {
	s := session{core: c, device: device, out: out, tasks: make(map[int32]model.Task), limit: limit}
	if err := ctx.Err(); err != nil {
		return err
	}
	defer func() {
		if c.Running() {
			if stopErr := c.Stop(); err == nil {
				err = stopErr
			}
		}
	}()
	if err := s.reply(map[string]any{"ready": true, "width": maacore.Width, "height": maacore.Height}); err != nil {
		return err
	}
	reader := bufio.NewReader(in)
	for {
		line, err := s.read(ctx, reader)
		if errors.Is(err, io.EOF) {
			if s.batch != nil {
				return errors.New("控制输入已关闭，请在 start 后发送 wait")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		cmd, err := parseCommand(line)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if cmd.op == "quit" || cmd.op == "stop" {
			return s.reply(map[string]any{"closing": true})
		}
		if err := s.execute(ctx, cmd); err != nil {
			return err
		}
	}
}

// Only the input reader may block on a pipe. Request a single line, avoiding
// another blocking read after a quit or invalid command. The reader never
// holds a core handle. All callbacks and commands run on the owner thread.
func (s *session) read(ctx context.Context, reader *bufio.Reader) (string, error) {
	type input struct {
		line string
		err  error
	}
	result := make(chan input, 1)
	go func() {
		line, err := reader.ReadString('\n')
		if len(line) > 0 && errors.Is(err, io.EOF) {
			err = nil
		}
		result <- input{line, err}
	}()
	for s.batch != nil && !s.done {
		if err := s.poll(ctx); err != nil {
			return "", err
		}
		select {
		case r := <-result:
			return r.line, r.err
		default:
		}
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-result:
		return r.line, r.err
	}
}

func (s *session) poll(ctx context.Context) error {
	if !s.deadline.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, s.deadline)
		defer cancel()
	}
	done, err := s.batch.Poll(ctx, s.core, s.out)
	if errors.Is(err, context.DeadlineExceeded) && !s.deadline.IsZero() && !time.Now().Before(s.deadline) {
		return errors.New("已达到此配置的执行时限")
	}
	s.done = done
	return err
}

func (s *session) execute(ctx context.Context, cmd command) error {
	switch cmd.op {
	case "wait":
		if s.batch == nil {
			return errors.New("未启动任务")
		}
		for !s.done {
			if err := s.poll(ctx); err != nil {
				return err
			}
		}
		clear(s.tasks)
		s.batch, s.done = nil, false
		return s.reply(map[string]any{"completed": true})
	case "set_params":
		if s.done {
			return errors.New("任务已结束")
		}
		task, ok := s.tasks[cmd.id]
		if !ok {
			return errors.New("未知任务编号")
		}
		if task.Kind == "Custom" {
			return errors.New("自定义流程不支持重复设置参数")
		}
		if len(cmd.params) == 0 {
			return errors.New("请指定要修改的参数")
		}
		updated, err := patched(task, cmd.params, s.batch != nil)
		if err != nil {
			return err
		}
		if err := s.core.SetParams(cmd.id, plan.Params(task.Kind, updated.Params, s.device)); err != nil {
			return err
		}
		s.tasks[cmd.id] = updated
		return s.reply(map[string]any{"updated": cmd.id})
	}
	if s.batch != nil {
		return errors.New("请先发送 wait 等待本批任务结束")
	}
	switch cmd.op {
	case "start":
		if len(s.tasks) == 0 {
			return errors.New("控制队列为空")
		}
		if err := s.core.Start(); err != nil {
			return err
		}
		s.batch = &coreevents.Batch{}
		if s.limit > 0 {
			s.deadline = time.Now().Add(s.limit)
		}
		for id, task := range s.tasks {
			s.batch.Track(id)
			if len(s.tasks) == 1 {
				s.batch.WatchRoguelike(s.core, task, s.device)
			}
		}
		return s.reply(map[string]any{"started": true})
	case "append":
		task, err := patched(model.NewTask(cmd.kind), cmd.params, false)
		if err != nil {
			return err
		}
		id, err := s.core.Append(task.Kind, plan.Params(task.Kind, task.Params, s.device))
		if err != nil {
			return err
		}
		s.tasks[id] = task
		spec, _ := catalog.Lookup(task.Kind)
		if _, err := fmt.Fprintln(s.out, "@maa 已加入 ·", spec.Title); err != nil {
			return err
		}
		return s.reply(map[string]any{"id": id})
	case "click":
		if err := s.core.Click(ctx, cmd.x, cmd.y); err != nil {
			return err
		}
		return s.reply(map[string]any{"clicked": []int32{cmd.x, cmd.y}})
	case "screenshot":
		if err := s.saveFrame(ctx, cmd.path); err != nil {
			return err
		}
		return s.reply(map[string]any{"saved": cmd.path, "width": maacore.Width, "height": maacore.Height})
	}
	return errCommand
}

func (s *session) reply(value map[string]any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.out, "@control %s\n", b); err != nil {
		return err
	}
	if f, ok := s.out.(interface{ Flush() error }); ok {
		return f.Flush()
	}
	return nil
}

func (s *session) saveFrame(ctx context.Context, path string) error {
	extension := filepath.Ext(path)
	if extension != ".png" && extension != ".bgr" {
		return errors.New("截图路径请使用 .png 或 .bgr 后缀")
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return errors.New("保存截图失败，请使用未占用的路径")
		}
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".maamac-frame-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	data, err := s.core.BorrowScreenshot(ctx, extension[1:])
	if err == nil {
		_, err = f.Write(data)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Publish a complete file atomically. A destination created during the
	// capture must survive unchanged, including a dangling symlink.
	if err := os.Link(f.Name(), path); err != nil {
		return fmt.Errorf("保存截图失败，请使用未占用的路径 · %w", err)
	}
	return nil
}
