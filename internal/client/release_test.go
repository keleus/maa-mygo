package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func releaseDocument(t *testing.T, tag string, mutate func(map[string]any)) []byte {
	t.Helper()
	name := AppName + "-" + tag + "-macos-aarch64.dmg"
	asset := map[string]any{
		"name": name, "state": "uploaded", "size": 128,
		"digest":               "sha256:" + strings.Repeat("a", 64),
		"browser_download_url": "https://github.com/" + Repo + "/releases/download/" + tag + "/" + name,
	}
	document := map[string]any{
		"tag_name": tag, "draft": false, "prerelease": false,
		"body": "新功能\n  修复问题", "assets": []any{asset},
	}
	if mutate != nil {
		mutate(document)
	}
	data, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestStableVersionParsingAndOrdering(t *testing.T) {
	if _, err := stable("v" + Version); err != nil {
		t.Fatalf("compiled client version is not stable: %v", err)
	}
	for _, valid := range []string{"v0.0.0", "v1.2.3", "v18446744073709551615.0.9"} {
		if _, err := stable(valid); err != nil {
			t.Fatalf("valid version %q rejected: %v", valid, err)
		}
	}
	for _, invalid := range []string{
		"1.2.3", "v1.2", "v1.2.3.4", "v01.2.3", "v1.02.3", "v1.2.03",
		"v1.2.3-alpha.1", "v1.2.3+build", "v1.2.18446744073709551616", "../v1.2.3",
	} {
		if _, err := stable(invalid); err == nil {
			t.Fatalf("unstable or malformed version %q accepted", invalid)
		}
	}

	newer, err := parse(releaseDocument(t, "v999.0.0", nil))
	if err != nil || !newer.Newer || !newer.Downloadable() {
		t.Fatalf("new stable release was not offered: %#v, %v", newer, err)
	}
	current, err := parse(releaseDocument(t, "v"+Version, nil))
	if err != nil || current.Newer || current.Downloadable() {
		t.Fatalf("current release was treated as newer: %#v, %v", current, err)
	}
	older, err := parse(releaseDocument(t, "v0.0.0", nil))
	if err != nil || older.Newer || older.Downloadable() {
		t.Fatalf("older release was offered: %#v, %v", older, err)
	}
}

func TestReleaseMetadataTrustsOnlyPinnedRepositoryAndExactDMG(t *testing.T) {
	if Repo != "keleus/maa-mygo" || feed != "https://api.github.com/repos/"+Repo+"/releases" {
		t.Fatalf("client source is not pinned: %q %q", Repo, feed)
	}
	valid, err := parse(releaseDocument(t, "v999.0.0", nil))
	if err != nil {
		t.Fatal(err)
	}
	if valid.URL != "https://github.com/"+Repo+"/releases/download/v999.0.0/"+AppName+"-v999.0.0-macos-aarch64.dmg" || len(valid.Digest) != 64 || valid.Size != 128 {
		t.Fatalf("valid release identity changed: %#v", valid)
	}
	if valid.Notes != "新功能 修复问题" {
		t.Fatalf("release notes were not normalized: %q", valid.Notes)
	}

	cases := map[string]func(map[string]any){
		"foreign repository": func(document map[string]any) {
			asset := document["assets"].([]any)[0].(map[string]any)
			asset["browser_download_url"] = "https://github.com/other/project/releases/download/v999.0.0/" + asset["name"].(string)
		},
		"wrong filename": func(document map[string]any) {
			document["assets"].([]any)[0].(map[string]any)["name"] = "other.dmg"
		},
		"wrong state": func(document map[string]any) {
			document["assets"].([]any)[0].(map[string]any)["state"] = "new"
		},
		"missing digest": func(document map[string]any) {
			document["assets"].([]any)[0].(map[string]any)["digest"] = nil
		},
		"short digest": func(document map[string]any) {
			document["assets"].([]any)[0].(map[string]any)["digest"] = "sha256:abcd"
		},
		"zero size": func(document map[string]any) {
			document["assets"].([]any)[0].(map[string]any)["size"] = 0
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			release, err := parse(releaseDocument(t, "v999.0.0", mutate))
			if err != nil {
				t.Fatal(err)
			}
			if release.Downloadable() || release.URL != "" {
				t.Fatalf("untrusted asset was accepted: %#v", release)
			}
		})
	}

	for _, mutate := range []func(map[string]any){
		func(document map[string]any) { document["draft"] = true },
		func(document map[string]any) { document["prerelease"] = true },
		func(document map[string]any) { document["tag_name"] = "v999.0.0-alpha.1" },
	} {
		if _, err := parse(releaseDocument(t, "v999.0.0", mutate)); err == nil {
			t.Fatal("draft, prerelease, or Alpha client release was accepted")
		}
	}

	_, err = parse(releaseDocument(t, "v999.0.0", func(document map[string]any) {
		assets := document["assets"].([]any)
		document["assets"] = append(assets, assets[0])
	}))
	if err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("duplicate trusted DMG was not rejected: %v", err)
	}
}

func TestSaveImageRequiresExactSizeAndSHAAndCleansFailures(t *testing.T) {
	data := []byte("synthetic verified dmg bytes")
	digest := sha256.Sum256(data)
	release := Release{Size: int64(len(data)), Digest: hex.EncodeToString(digest[:])}
	dir := t.TempDir()
	good := filepath.Join(dir, "good.dmg")
	if err := saveImage(bytes.NewReader(data), good, release); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(good); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("verified image was not retained: %q, %v", got, err)
	}

	for name, changed := range map[string]Release{
		"size":   {Size: int64(len(data) + 1), Digest: release.Digest},
		"digest": {Size: release.Size, Digest: strings.Repeat("0", 64)},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, name+".dmg")
			if err := saveImage(bytes.NewReader(data), path, changed); err == nil {
				t.Fatal("invalid image passed verification")
			}
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed image was retained: %v", err)
			}
		})
	}
}

func TestPublicInstallEntrypointsAreInertInTestMode(t *testing.T) {
	t.Setenv("MAA_MAC_TEST", "")
	home := t.TempDir()
	if prepared, err := Prepare(context.Background(), home, Release{}, nil); err == nil || prepared != nil || !strings.Contains(err.Error(), "禁止下载") {
		t.Fatalf("Prepare escaped test-mode guard: %#v, %v", prepared, err)
	}
	var prepared *Prepared
	if err := prepared.Install(context.Background(), Release{}); err == nil || !strings.Contains(err.Error(), "禁止替换") {
		t.Fatalf("Install escaped test-mode guard: %v", err)
	}
	entries, err := os.ReadDir(home)
	if err != nil || len(entries) != 0 {
		t.Fatalf("test-mode call changed its home: %v, %v", entries, err)
	}
}
