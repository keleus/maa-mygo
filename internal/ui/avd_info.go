package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/keleus/maa-mygo/internal/device"
)

func (d *avdDialog) display(id string) string {
	if v := d.info[id].DisplayName; v != "" {
		return v
	}
	return id
}

func shortcutAVDName(d *avdDialog, id string) string {
	name := d.display(id)
	if device.ValidateAVDDisplayName(name) != nil {
		return id
	}
	return name
}

func avdSystem(info device.AVDInfo) string {
	var fields []string
	if info.Android != "" {
		fields = append(fields, "Android "+info.Android)
	} else if info.API == 0 {
		fields = append(fields, "Android 版本未知")
	}
	if info.API > 0 {
		fields = append(fields, fmt.Sprintf("API %d", info.API))
	}
	if info.ABI != "" {
		fields = append(fields, info.ABI)
	}
	return strings.Join(fields, " · ")
}

func avdHardware(info device.AVDInfo) string {
	var fields []string
	if info.Cores > 0 {
		fields = append(fields, fmt.Sprintf("%d 核", info.Cores))
	}
	if info.RAMMiB > 0 {
		if info.RAMMiB%1024 == 0 {
			fields = append(fields, fmt.Sprintf("%d GB 内存", info.RAMMiB/1024))
		} else {
			fields = append(fields, fmt.Sprintf("%d MB 内存", info.RAMMiB))
		}
	}
	if info.Width > 0 && info.Height > 0 {
		fields = append(fields, fmt.Sprintf("%d × %d", info.Width, info.Height))
	}
	return strings.Join(fields, " · ")
}

func (a *desktop) avdSpecs(t device.AVDTarget, info device.AVDInfo) {
	system := ui.NewSignal(avdSystem(info))
	if read := a.actions.RunningAVDInfo; read != nil && t.Address != "" && info.Android == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		ui.OnCleanup(cancel)
		post := ui.Current().Post
		go func() {
			live := read(ctx, t)
			post(func() {
				defer cancel()
				if ctx.Err() != nil || live.Android == "" {
					return
				}
				if live.ABI == "" {
					live.ABI = info.ABI
				}
				if live.API == 0 {
					live.API = info.API
				}
				system.Set(avdSystem(live))
			})
		}()
	}
	ui.Text(system.Get).Style(caption, s.SingleLine(true))
	if text := avdHardware(info); text != "" {
		ui.Text(text).Style(muted, s.SingleLine(true))
	}
}

func (a *desktop) avdRename(d *avdDialog) {
	id := d.renameID
	name := ui.NewSignal(d.display(id))
	failure := ui.NewSignal("")
	a.textOption(name, "显示名称", "例如 国服主号、B 服小号")
	ui.Text("实例 ID · "+id).Style(caption, s.SingleLine(true))
	ui.Text("只修改显示名称。实例 ID、游戏数据、配置绑定和已有快捷方式保持不变。").Style(muted)
	problem := func() string {
		v := name.Get()
		if err := device.ValidateAVDDisplayName(v); err != nil {
			return err.Error()
		}
		v = strings.TrimSpace(v)
		for other, info := range d.info {
			if other != id && (strings.EqualFold(other, v) || strings.EqualFold(info.DisplayName, v)) {
				return "此名称已被其他 AVD 使用"
			}
		}
		return ""
	}
	ui.Watch(name.Get, func(string, string) { failure.Set("") })
	ui.Show(func() bool { return problem() != "" || failure.Get() != "" }, func() {
		ui.Text(func() string {
			if msg := problem(); msg != "" {
				return msg
			}
			return failure.Get()
		}).Style(muted, s.TextColor(s.Palette.Danger))
	})
	ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
		ui.Button("恢复为实例 ID").Style(smallButton).Disabled(func() bool { return name.Get() == id }).OnClick(func() { name.Set(id) })
		ui.Spacer()
		ui.PrimaryButton("保存名称").Style(smallButton).Disabled(func() bool {
			return a.noAction() || a.actions.RenameAVD == nil || problem() != "" || strings.TrimSpace(name.Get()) == d.display(id)
		}).OnClick(func() {
			if a.composing != nil {
				return
			}
			value := strings.TrimSpace(name.Peek())
			if err := a.actions.RenameAVD(id, value); err != nil {
				failure.Set(err.Error())
				return
			}
			d.selected.Set(id)
			a.status.Set(message{text: "已重命名为 " + value})
			if d.fromPage {
				a.avdEdit.Set(nil)
			} else {
				d.page.Set("list")
			}
		})
	})
}
