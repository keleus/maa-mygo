package update

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/keleus/maa-mygo/internal/store"
)

// Serve exactly the two Release assets. All other URLs, including developer
// dependencies and source archives, are unexpected in a prebuilt install.
func serveCoreMLTestRelease(t *testing.T, folder, tag, commit, mode string) {
	t.Helper()
	name := "MaaCore-" + tag + "-macos-arm64.zip"
	release := githubRelease{TagName: tag, Prerelease: true, TargetCommit: commit}
	release.Author.Login = "github-actions[bot]"
	for _, file := range []string{"manifest.json", name} {
		path := filepath.Join(folder, file)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		digest, err := fileSHA256(t.Context(), path)
		if err != nil {
			t.Fatal(err)
		}
		release.Assets = append(release.Assets, githubAsset{Name: file, Size: info.Size(), Digest: digest, State: "uploaded"})
	}
	prefix := "/" + deltaRepository + "/releases/"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + deltaRepository + "/releases/tags/" + tag:
			if mode == "unpublished" {
				http.NotFound(w, r)
				return
			}
			writeJSON(w, release)
		case prefix + "download/" + tag + "/manifest.json", prefix + "download/" + tag + "/" + name:
			http.ServeFile(w, r, filepath.Join(folder, filepath.Base(r.URL.Path)))
		default:
			t.Errorf("unexpected dependency or release request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	release.HTMLURL = server.URL + prefix + "tag/" + tag
	for i := range release.Assets {
		a := &release.Assets[i]
		a.BrowserDownloadURL = server.URL + prefix + "download/" + tag + "/" + a.Name
	}
	switch mode {
	case "author":
		release.Author.Login = "someone"
	case "asset":
		release.Assets[1].BrowserDownloadURL += "-wrong"
	case "corrupt-note":
		release.Assets[0].Digest = "sha256:" + strings.Repeat("0", 64)
	case "corrupt-zip":
		localFile(t, filepath.Join(folder, name), strings.Repeat("X", int(release.Assets[1].Size)))
	}
	useFixtureConfig(t, server)
	configForRun.localBuilder = func(context.Context, string, localBuild) error {
		t.Fatal("prebuilt install ran local builder")
		return nil
	}
}

func TestInstallPrebuiltCoreML(t *testing.T) {
	for _, mode := range []string{"success", "wrong-library", "extra", "replace-core", "linked", "collision", "wrong-format", "unpublished", "wrong-commit", "wrong-weight", "missing-model", "wrong-file", "wrong-root", "author", "asset", "corrupt-note", "corrupt-zip", "probe", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			home, rt := localSeed(t)
			rt.CIArtifact = 456
			rt.OTA = "123"
			localFile(t, filepath.Join(home, "ota", rt.OTA, "resource", modelWeights[4].file), "new rec")
			writeInstallation(t, home, store.Installation{Active: rt})
			const tag = "coreml-r3-alpha-88-456"
			const builder = "1234567890123456789012345678901234567890"
			name := "MaaCore-" + tag + "-macos-arm64.zip"
			version := rt.Core + store.PrebuiltCoreMLSuffix
			root := filepath.Join(home, "runtime", rt.Core)
			hash := func(value string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(value))) }
			libs, weights, digests := map[string]string{}, map[string]string{}, map[string]string{}
			for _, lib := range officialLibraries {
				localFile(t, filepath.Join(root, lib), "official-"+lib)
				libs[lib] = hash("official-" + lib)
			}
			for _, spec := range modelWeights {
				weights[spec.key] = hash(spec.key)
			}
			files := map[string][]byte{}
			for _, file := range adapterFiles() {
				files[version+"/"+file] = []byte(file)
				digests[file] = hash(file)
			}
			recognition := version + "/" + adapterResource + "rec.onnx"
			commit, format := rt.CICommit, 3
			switch mode {
			case "wrong-format":
				format = 1
			case "wrong-commit":
				commit = builder
			case "wrong-weight":
				weights["rec"] = hash("different")
			case "wrong-library":
				libs[store.CoreMLAdapter] = hash("different")
			case "missing-model":
				delete(files, recognition)
			case "wrong-file":
				files[recognition] = []byte("different")
			case "extra":
				files[version+"/unexpected"] = []byte("extra")
			case "replace-core":
				delete(files, recognition)
				files[version+"/libMaaCore.dylib"] = []byte("replacement")
			case "wrong-root":
				delete(files, recognition)
				files["other/"+adapterResource+"rec.onnx"] = []byte(adapterResource + "rec.onnx")
			case "linked":
				if err := os.Symlink(root, filepath.Join(root, "resource", "link")); err != nil {
					t.Fatal(err)
				}
			case "collision":
				localFile(t, filepath.Join(root, "stock-ort.dylib"), "conflict")
			}
			folder := t.TempDir()
			archive := zipFixture(t, files)
			localFile(t, filepath.Join(folder, name), string(archive))
			meta, err := json.Marshal(map[string]any{
				"format": format, "kind": "macos-arm64-ort-coreml", "official_version": rt.Core, "core": version,
				"libraries": libs, "weights": weights, "files": digests,
				"builder": map[string]string{"commit": builder},
				"target":  map[string]any{"commit": commit, "release": tag, "upstream": map[string]any{"tag": "alpha-88-456", "artifact": 456, "commit": commit}},
				"full":    deltaFull{Name: name, Size: int64(len(archive)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(archive))},
			})
			if err != nil {
				t.Fatal(err)
			}
			localFile(t, filepath.Join(folder, "manifest.json"), string(meta))
			serveCoreMLTestRelease(t, folder, tag, builder, mode)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "probe" {
				probeRuntimeForRun = func(context.Context, string, store.Runtime) error { return errors.New("load failed") }
			}
			t.Setenv("PATH", t.TempDir())
			var logs []string
			err = RunWithOptions(ctx, home, actionInstallCoreML, "alpha", Options{AutoCoreML: true}, func(s string) {
				logs = append(logs, s)
				if mode == "cancel" && strings.Contains(s, "正在下载") {
					cancel()
				}
			})
			state, readErr := store.ReadInstallation(home)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if _, e := os.Stat(filepath.Join(home, "coreml-cache")); !os.IsNotExist(e) {
				t.Fatal("created local development cache")
			}
			for _, lib := range officialLibraries {
				if b, e := os.ReadFile(filepath.Join(root, lib)); e != nil || string(b) != "official-"+lib {
					t.Fatal("official library changed", lib, e)
				}
			}
			if mode != "success" {
				if err == nil || !runtimeEqual(state.Active, rt) || state.Previous != nil || regularDirectory(filepath.Join(home, "runtime", version)) {
					t.Fatal("failed install changed active runtime", state, err)
				}
				if mode == "cancel" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				return
			}
			if err != nil || state.HasBuiltCoreML() || state.Active.Core != version || state.Active.OfficialCore() != rt.Core || !strings.Contains(state.Active.Label(), "Core ML r3") ||
				state.Active.OTA != rt.OTA || state.Previous == nil || !runtimeEqual(*state.Previous, rt) || !strings.Contains(strings.Join(logs, ""), "文字识别") {
				t.Fatal(err, state, logs)
			}
			candidate := filepath.Join(home, "runtime", version)
			for file, want := range map[string]string{"libMaaCore.dylib": "official-libMaaCore.dylib",
				"stock-ort.dylib": "official-" + store.CoreMLAdapter, store.CoreMLAdapter: store.CoreMLAdapter} {
				if data, err := os.ReadFile(filepath.Join(candidate, file)); err != nil || string(data) != want {
					t.Fatal(file, err)
				}
			}
			for _, action := range []string{actionOfficialCore, actionRollback} {
				if err := Run(ctx, home, action, "alpha", nil); err != nil {
					t.Fatal(err)
				}
				s, err := store.ReadInstallation(home)
				if err != nil || (s.Active.Core == version) != (action == actionRollback) || s.Active.OTA != rt.OTA {
					t.Fatal(s, err)
				}
			}
		})
	}
}
