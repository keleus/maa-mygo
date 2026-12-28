// Command dmg writes a read-only compressed disk image on Linux or macOS.
// Only a pre-checked staging directory goes into the image.
package main

import (
	"fmt"
	"github.com/jetbrains/go-dmg-writer"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func build(root, out string) error {
	entries, err := os.ReadDir(root)
	if err != nil {
		return err
	}
	if len(entries) != 2 || entries[0].Name() != "Applications" || entries[1].Name() != "MaaMyGO.app" || !entries[1].IsDir() {
		return fmt.Errorf("unexpected DMG contents")
	}
	link, err := os.Readlink(filepath.Join(root, "Applications"))
	if err != nil || link != "/Applications" {
		return fmt.Errorf("missing /Applications shortcut")
	}
	volume := dmg.DMG{VolumeName: "MaaMyGO", OwnerID: dmg.OwnerIDUnset, GroupID: dmg.OwnerIDUnset}
	if epoch := os.Getenv("SOURCE_DATE_EPOCH"); epoch != "" {
		seconds, err := strconv.ParseInt(epoch, 10, 64)
		if err != nil {
			return err
		}
		volume.Time = time.Unix(seconds, 0).UTC()
	}
	return volume.Create(root, out, dmg.ModeReadOnlyCompressed)
}

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./cmd/dmg <staging-directory> <output.dmg>")
		os.Exit(2)
	}
	if err := build(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
