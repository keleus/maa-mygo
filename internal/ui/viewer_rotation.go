package ui

import (
	"context"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/keleus/maa-mygo/internal/avdscreen"
	"github.com/keleus/maa-mygo/internal/device"
)

type viewerFrame struct {
	device.GRPCFrame
	grpc bool
}

type viewerGeometry struct {
	width, height int
	// Clockwise rotations from received pixels and from input coordinates.
	render, input int
	grpc          bool
}

func frameGeometry(frame viewerFrame, display avdscreen.Display, extra int) viewerGeometry {
	w, h := frame.Width, frame.Height
	render, input := extra, extra
	if frame.grpc {
		sensor := frame.Rotation & 3
		logical := sensor
		if display.Width > 0 && display.Height > 0 {
			logical = display.Rotation
			// The stream may already be upright. Compare dimensions before
			// applying the difference between sensor and display orientation.
			swap := (w > h) != (display.Width > display.Height)
			if swap != ((logical-sensor)&1 != 0) && w != h && display.Width != display.Height {
				// A client may report a sensor rotation without rotating
				// the pixels. Use the unturned panel in that case.
				switch {
				case !swap:
					sensor = logical
				case logical%2 != 0:
					sensor = 0
				default:
					sensor = 1
				}
			}
		}
		render += sensor - logical
		input -= logical
	}
	if render&1 != 0 {
		w, h = h, w
	}
	return viewerGeometry{w, h, render & 3, input & 3, frame.grpc}
}

func (v *viewerApp) target() device.AVDTarget {
	return device.AVDTarget{Name: v.spec.AVDName, Address: v.spec.Address, ADB: v.spec.ADB}
}

func (v *viewerApp) watchDisplay(ctx context.Context) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var last avdscreen.Display
	for {
		probe, cancel := context.WithTimeout(ctx, 1800*time.Millisecond)
		display := device.AVDDisplay(probe, v.target())
		cancel()
		if display.Width > 0 && display != last {
			last = display
			v.postUI(func() {
				if ctx.Err() == nil {
					v.display = display
					v.applyGeometry()
				}
			})
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (v *viewerApp) endGesture() {
	if !v.pressing {
		return
	}
	v.pressing = false
	old := v.geometry.Peek()
	if old.grpc {
		x, y := device.ViewToPanel(v.lastX, v.lastY, old.width, old.height, old.input)
		v.sendOp(viewerTouchOp{kind: "touch", x: x, y: y})
	}
}

func (v *viewerApp) applyGeometry() {
	g := frameGeometry(v.currentFrame, v.display, v.extraTurns)
	if old := v.geometry.Peek(); old != g {
		v.endGesture()
		v.geometry.Set(g)
	}
}

// Rotate the presentation layer rather than transposing every streamed frame
// on the CPU. The same fitted rectangle is used by handlePointer.
func (v *viewerApp) frameStyle() s.Attr {
	g := v.geometry.Get()
	size := v.viewportEl.Size().Get()
	w, h := size.Width, size.Height
	if g.render%2 != 0 {
		w, h = h, w
	}
	return s.Of(s.Position(s.Absolute), s.Left((size.Width-w)/2), s.Top((size.Height-h)/2), s.Width(w), s.Height(h), s.Rotate(90*g.render))
}
