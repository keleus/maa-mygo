package maacore

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"

	devices "github.com/keleus/maa-mygo/internal/device"
)

const (
	rawConfig = "MaaMyGOBlueStacksRaw"
	pngConfig = "MaaMyGOBlueStacksPNG"
)

func preferRawByNC(values map[string]any, d device) bool {
	launch, _ := values["launch"].(string)
	return !d.play() && d.touch != "MaaFwAdb" && !d.gzip && devices.IsBlueStacksTarget(launch, d.address)
}

// Use the same precedence as the native loader, including region and custom
// overrides. Reapplying an older config would also reset global task options.
func captureBase(loaded []string) map[string]json.RawMessage {
	for _, root := range slices.Backward(loaded) {
		for _, name := range []string{"config_custom.json", "config.json"} {
			path := filepath.Join(root, "resource", name)
			info, err := os.Lstat(path)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || !info.Mode().IsRegular() || info.Size() > 16<<20 {
				return nil
			}
			data, err := os.ReadFile(path)
			var config map[string]json.RawMessage
			if err != nil || json.Unmarshal(data, &config) != nil || config["options"] == nil {
				return nil
			}
			return config
		}
	}
	return nil
}

// MaaCore benchmarks every enabled capture command during AsstConnect.
// Inherit the active CompatMac commands, allowing one method per attempt.
// The two additional profiles live only in this worker's resource registry.
func loadCaptureProfiles(home string, loaded []string, load func(string) uint8) bool {
	return loadProfiles(home, loaded, load, []map[string]string{
		{"configName": rawConfig, "baseConfig": "CompatMac", "screencapRawWithGzip": "", "screencapEncode": ""},
		{"configName": pngConfig, "baseConfig": "CompatMac", "screencapRawWithGzip": "", "screencapRawByNC": ""},
	})
}

func loadProfiles(home string, loaded []string, load func(string) uint8, entries []map[string]string) bool {
	config := captureBase(loaded)
	if config == nil {
		return false
	}
	profiles, err := json.Marshal(entries)
	if err != nil {
		return false
	}
	config["connection"] = profiles
	data, err := json.Marshal(config)
	if err != nil {
		return false
	}
	dir, err := os.MkdirTemp(home, ".capture-*")
	if err != nil {
		return false
	}
	defer os.RemoveAll(dir)
	resource := filepath.Join(dir, "resource")
	return os.Mkdir(resource, 0700) == nil &&
		os.WriteFile(filepath.Join(resource, "config.json"), data, 0600) == nil &&
		load(dir) != 0
}
