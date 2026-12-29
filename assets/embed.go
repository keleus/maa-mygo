// Package assets contains client resources only. The installed MaaCore and its
// potentially much larger resource layers stay outside the application bundle.
package assets

import _ "embed"

//go:embed tasks.txt
var Tasks []byte

//go:embed mygo/tray-idle.png
var TrayIdle []byte

//go:embed mygo/tray-busy.png
var TrayBusy []byte
