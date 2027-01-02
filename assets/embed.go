// Package assets contains client resources only. The installed MaaCore and its
// potentially much larger resource layers stay outside the application bundle.
package assets

import (
	"embed"
	"fmt"
	"sync"
)

//go:embed tasks.txt
var Tasks []byte

//go:embed mygo/tray-idle.png
var TrayIdle []byte

//go:embed mygo/tray-busy.png
var TrayBusy []byte

//go:embed mygo/tray-running-*.png
var trayFiles embed.FS

// Load once, only in a desktop process that uses the animation.
var TrayFrames = sync.OnceValue(func() [][]byte {
	frames := make([][]byte, 8)
	for i := range frames {
		frame, err := trayFiles.ReadFile(fmt.Sprintf("mygo/tray-running-%d.png", i))
		if err != nil {
			panic(err)
		}
		frames[i] = frame
	}
	return frames
})

//go:embed mygo/icon.png
var AppIcon []byte
