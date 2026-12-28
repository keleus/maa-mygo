// Package assets contains client metadata only. The installed MaaCore and its
// potentially much larger resource layers stay outside the application bundle.
package assets

import _ "embed"

//go:embed tasks.txt
var Tasks []byte
