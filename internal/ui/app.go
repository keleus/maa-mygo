package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/workbench"
)

// Run owns the desktop until the native event loop exits. The application
// keeps its lock and resident service alive for the same lifetime.
func Run(initial workbench.Snapshot, actions workbench.Actions) error {
	mygo.App.SetName(appName)
	mygo.App.WhenReady(func() {
		a := newDesktop(initial, actions)
		a.installMenus()
		mygo.Theme.OnUpdated(a.syncTrayIcon)
		mygo.App.OnQuit(a.stopTrayAnimation)
		a.listen()
		if actions.Resume != nil {
			mygo.Power.OnResume(actions.Resume)
		}
		if actions.TrimCaches != nil {
			mygo.App.OnMemoryWarning(actions.TrimCaches)
		}
		a.open()
		a.syncTray()
	})
	return mygo.App.Run()
}

const appName = "MaaMyGO"

type message struct {
	text   string
	failed bool
	draft  bool // Feedback for a change already applied to an unsaved draft.
}

type operation struct {
	action string
	cancel context.CancelFunc
	done   chan struct{}
}

type desktop struct {
	followedRun          string
	runView              *executionView
	actions              workbench.Actions
	doc                  *ui.Signal[*document]
	status               *ui.Signal[message]
	live                 *ui.Signal[workbench.Status]
	job                  *ui.Signal[*operation]
	stopping             *ui.Signal[bool]
	page                 *ui.Signal[page]
	historyQuery         *ui.Signal[string]
	builtins, taskPicker *ui.Signal[bool]
	temporary            *ui.Signal[*temporaryRun]
	stageValue           *ui.Signal[*ui.Signal[string]]
	jobSource            *ui.Signal[string]
	resultDetail         *ui.Signal[*workbench.Result]
	shiftPicker          *ui.Signal[*taskDraft]
	shiftEdit            *ui.Signal[*shiftRequest]

	confirmDiscard, confirmClose, confirmStop, detail *ui.Signal[bool]
	remove                                            *ui.Signal[*taskDraft]
	question                                          *ui.Signal[*question]
	avdEdit                                           *ui.Signal[*avdDialog]
	profileEdit                                       *ui.Signal[*profileDialog]
	timerEdit                                         *ui.Signal[*timerDialog]
	targetEdit                                        *ui.Signal[*targetDialog]
	composing                                         *ui.Signal[string]
	picking                                           *ui.Signal[bool]

	win                                      *mygo.Window
	tray                                     *mygo.Tray
	trayBusy                                 bool
	animation                                *trayAnimation
	unpin                                    func()
	bounds                                   mygo.Rectangle
	resident                                 bool
	post                                     func(func())
	closeWindow                              func()
	quitting, quitAfterClose, closeAfterStop bool
	autoRequested, refreshing                bool
}

func newDesktop(initial workbench.Snapshot, actions workbench.Actions) *desktop {
	first := queuePage
	if initial.Settings != nil && !initial.CoreReady && actions.Perform != nil {
		first = updatesPage
	}
	var status workbench.Status
	if actions.Status != nil {
		status = actions.Status()
	}
	return &desktop{
		actions: actions, doc: ui.NewSignal(load(initial)), status: ui.NewSignal(message{}),
		live: ui.NewSignalFunc(status, func(x, y workbench.Status) bool { return reflect.DeepEqual(x, y) }),
		job:  ui.NewSignal[*operation](nil), stopping: ui.NewSignal(false),
		page: ui.NewSignal(first), historyQuery: ui.NewSignal(""), builtins: ui.NewSignal(false), taskPicker: ui.NewSignal(false),
		temporary: ui.NewSignal[*temporaryRun](nil),
		stageValue: ui.NewSignal[*ui.Signal[string]](nil), jobSource: ui.NewSignal(""), resultDetail: ui.NewSignal[*workbench.Result](nil),
		shiftPicker: ui.NewSignal[*taskDraft](nil), shiftEdit: ui.NewSignal[*shiftRequest](nil),
		confirmDiscard: ui.NewSignal(false), confirmClose: ui.NewSignal(false), confirmStop: ui.NewSignal(false),
		detail: ui.NewSignal(false), remove: ui.NewSignal[*taskDraft](nil),
		avdEdit: ui.NewSignal[*avdDialog](nil), question: ui.NewSignal[*question](nil), profileEdit: ui.NewSignal[*profileDialog](nil),
		timerEdit: ui.NewSignal[*timerDialog](nil), targetEdit: ui.NewSignal[*targetDialog](nil), picking: ui.NewSignal(false),
	}
}

func (a *desktop) open() *mygo.Window {
	options := mygo.WindowOptions{
		Title: appName, Hidden: os.Getenv("MAA_MAC_TEST") == "1", Width: 1160, Height: 774, MinWidth: 360, MinHeight: 600,
		TitleBarStyle: mygo.TitleBarHidden, TitleBarHeight: 66,
		BackgroundColor: "light-dark(#eef4f3, #141c1e)",
		Content:         ui.View(a.view),
	}
	if b := a.bounds; b.Width > 0 && b.Height > 0 {
		options.Width, options.Height = b.Width, b.Height
		options.Position = &mygo.Point{X: b.X, Y: b.Y}
	}
	win := mygo.NewWindow(options)
	a.win, a.closeWindow = win, win.Close
	win.OnClose(func(e *mygo.CloseEvent) {
		if a.tray != nil && !a.quitting {
			// The service and tray outlive the renderer. Keep the view while
			// it owns a callback, unfinished composition, dialog or dirty draft.
			a.setResident(true)
			if a.busy() || a.editing() {
				e.PreventDefault()
				win.Hide()
				return
			}
			if !win.IsFullScreen() && !win.IsMaximized() {
				a.bounds = win.Bounds()
			}
			if a.actions.TrimCaches != nil {
				a.actions.TrimCaches()
			}
			return
		}
		a.quitAfterClose = a.quitting
		switch {
		case a.temporary.Peek() != nil || a.avdEdit.Peek() != nil || a.profileEdit.Peek() != nil || a.timerEdit.Peek() != nil || a.targetEdit.Peek() != nil || a.shiftEdit.Peek() != nil || a.picking.Peek():
			// Finish the modal editor or file picker before closing.
		case a.busy():
			a.detail.Set(false)
			a.question.Set(nil)
			a.confirmStop.Set(true)
		case a.composing != nil || a.doc.Peek().changed():
			a.remove.Set(nil)
			a.confirmDiscard.Set(false)
			a.detail.Set(false)
			a.question.Set(nil)
			a.resultDetail.Set(nil)
			a.stageValue.Set(nil)
			a.shiftPicker.Set(nil)
			a.builtins.Set(false)
			a.taskPicker.Set(false)
			a.confirmClose.Set(true)
		default:
			return
		}
		e.PreventDefault()
		if !win.IsVisible() {
			a.showWindow()
		}
		win.Invalidate()
	})
	win.OnClosed(func() { a.win, a.closeWindow = nil, nil })
	return win
}

func (a *desktop) finishClose() {
	if a.quitAfterClose {
		mygo.App.Quit()
	} else if a.closeWindow != nil {
		a.closeWindow()
	}
}

func (a *desktop) modal() bool {
	return a.temporary.Peek() != nil || a.picking.Peek() || a.confirmClose.Peek() || a.confirmStop.Peek() || a.confirmDiscard.Peek() ||
		a.detail.Peek() || a.remove.Peek() != nil || a.question.Peek() != nil ||
		a.timerEdit.Peek() != nil || a.targetEdit.Peek() != nil || a.avdEdit.Peek() != nil || a.profileEdit.Peek() != nil || a.shiftPicker.Peek() != nil || a.shiftEdit.Peek() != nil || a.stageValue.Peek() != nil || a.resultDetail.Peek() != nil || a.builtins.Peek() || a.taskPicker.Peek()
}

func (a *desktop) busy() bool { return a.job.Get() != nil || a.live.Get().Busy }

// The running queue owns a snapshot. Editing a future queue is safe, but
// starting another operation or changing other settings remains blocked.
func (a *desktop) editorLocked() bool {
	if !a.queueBlocked() {
		return false
	}
	run := a.live.Get().Execution
	return a.page.Get() != queuePage || run == nil || run.State != model.Running || a.stopping.Get()
}

// Busy also drives Stop, quit and the tray. Only exclusive work locks the
// editor. Foreground requests can supersede a check or automatic maintenance.
func (a *desktop) queueBlocked() bool {
	if a.stopping.Get() {
		return true
	}
	if job := a.job.Get(); job != nil {
		return job.action != "check"
	}
	state := a.live.Get()
	return state.Busy && !state.Automatic
}

func (a *desktop) editing() bool {
	return a.composing != nil || a.modal() || a.doc.Peek().changed()
}

func (a *desktop) fail(err error) { a.status.Set(message{text: err.Error(), failed: true}) }

func (a *desktop) accept(snapshot workbench.Snapshot, success string) {
	next := load(snapshot)
	// Keep the editor on the same task and group after a save. Use IDs so
	// reordering and profiles containing identically named tasks are safe.
	old, current := a.doc.Peek().queue(), next.queue()
	if old != nil && current != nil && current.profile.ID == old.profile.ID {
		if d := old.current(); d != nil {
			for _, item := range current.tasks.Peek() {
				if item.task.ID == d.task.ID && item.task.Kind == d.task.Kind {
					current.selected.Set(item.task.ID)
					item.tab.Set(d.tab.Peek())
					break
				}
			}
		}
	}
	a.doc.Set(next)
	a.status.Set(message{text: success})
	if snapshot.Warning != "" {
		a.fail(errors.New(snapshot.Warning))
	}
	a.syncTray()
}

func (a *desktop) save() bool {
	if a.queueBlocked() && a.editorLocked() || a.composing != nil {
		return false
	}
	doc := a.doc.Peek()
	saved := doc.base
	settingsChanged := doc.settings.changed()
	// Validate all user input before committing either part of the edit.
	if settingsChanged {
		if a.actions.Configure == nil {
			return false
		}
		check := saved.Settings.Clone()
		err := doc.settings.apply(check)
		if err == nil {
			err = check.Validate()
		}
		if err != nil {
			a.fail(fmt.Errorf("保存失败 · %w", err))
			return false
		}
	}
	selected := doc.queue() != nil && doc.queue().selected.Peek() != saved.TaskID
	queueSaved := doc.queueChanged() || selected && a.actions.Save != nil || !settingsChanged
	if queueSaved {
		if a.actions.Save == nil {
			return false
		}
		draft, err := doc.snapshot(nil)
		if err == nil {
			saved, err = a.actions.Save(draft)
		}
		if err != nil {
			a.fail(fmt.Errorf("保存失败 · %w", err))
			return false
		}
	}
	if settingsChanged {
		next, err := a.actions.Configure(doc.settings.apply)
		if err != nil {
			if queueSaved {
				// Queue commit succeeded. Keep the unsaved fields editable and
				// let Discard return to the actual on-disk queue.
				current := load(saved)
				current.settings = doc.settings
				a.doc.Set(current)
			}
			a.fail(fmt.Errorf("设置保存失败 · %w", err))
			return false
		}
		if next.Warning == "" {
			next.Warning = saved.Warning
		}
		saved = next
	}
	a.accept(saved, "配置已保存")
	return true
}

func (a *desktop) savePending() bool {
	if a.queueBlocked() || a.composing != nil {
		return false
	}
	return !a.doc.Peek().changed() || a.save()
}

func (a *desktop) configure(success string, edit func(*model.Settings) error) bool {
	if a.actions.Configure == nil || !a.savePending() {
		return false
	}
	next, err := a.actions.Configure(edit)
	if err != nil {
		a.fail(err)
		return false
	}
	a.accept(next, success)
	return true
}

func (a *desktop) discard() {
	saved := a.doc.Peek().base
	if a.actions.Refresh != nil {
		saved = a.actions.Refresh()
	}
	a.doc.Set(load(saved))
	a.status.Set(message{text: "已恢复上次保存的配置"})
}

func (a *desktop) create(q *queue, k workbench.Kind) {
	t := workbench.Task{Kind: k.ID, Params: k.Defaults}
	for day := range t.Days {
		t.Days[day] = true
	}
	a.add(q, t, len(q.tasks.Peek()))
}

func (a *desktop) add(q *queue, t workbench.Task, at int) {
	if a.editorLocked() || a.actions.NewID == nil {
		return
	}
	t.ID = a.actions.NewID()
	if t.ID == "" || slices.ContainsFunc(q.tasks.Peek(), func(d *taskDraft) bool { return d.task.ID == t.ID }) {
		a.fail(errors.New("无法分配新的任务 ID"))
		return
	}
	d := newDraft(t, a.doc.Peek().kind(t.Kind))
	q.tasks.Set(slices.Insert(slices.Clone(q.tasks.Peek()), at, d))
	q.selected.Set(t.ID)
}

func (a *desktop) duplicate(q *queue, d *taskDraft) {
	t, err := d.edited()
	if err != nil {
		a.fail(err)
		return
	}
	t.Enabled = false
	a.add(q, t, slices.Index(q.tasks.Peek(), d)+1)
}

func (a *desktop) delete(d *taskDraft) {
	q := a.editQueue()
	tasks := q.tasks.Peek()
	i := slices.Index(tasks, d)
	if i < 0 || a.editorLocked() {
		return
	}
	tasks = slices.Delete(slices.Clone(tasks), i, i+1)
	q.tasks.Set(tasks)
	if len(tasks) == 0 {
		q.selected.Set("")
	} else if q.selected.Peek() == d.task.ID {
		q.selected.Set(tasks[min(i, len(tasks)-1)].task.ID)
	}
}
