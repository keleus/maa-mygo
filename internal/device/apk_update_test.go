package device

import (
	"archive/zip"
	"context"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/avast/apkparser"
)

func TestUpdateIsolation(t *testing.T) {
	t.Setenv("MAA_MAC_TEST", "1")
	p := avdProfile()
	if _, err := CheckAPKUpdate(t.Context(), p, "", nil); err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatal(err)
	}
	if err := OpenGameUpdateSettings(t.Context(), p, nil); err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatal(err)
	}
	if err := (&APKUpdate{}).Apply(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "禁止") {
		t.Fatal(err)
	}
}

func TestAPKUpdateMetadata(t *testing.T) {
	attr := func(k, v string) xml.Attr { return xml.Attr{Name: xml.Name{Local: k}, Value: v} }
	root := xml.StartElement{Name: xml.Name{Local: "manifest"}, Attr: []xml.Attr{attr("package", testGame), attr("versionCode", "0xdc"), attr("versionCodeMajor", "1"), attr("versionName", "2.8.01")}}
	var m apkManifest
	if err := m.EncodeToken(root); !errors.Is(err, apkparser.ErrEndParsing) || m.code != 1<<32+220 || m.pkg != testGame || m.name != "2.8.01" {
		t.Fatal(m, err)
	}
	root.Attr = append(root.Attr, attr("split", "config.arm64_v8a"))
	if err := m.EncodeToken(root); err == nil || errors.Is(err, apkparser.ErrEndParsing) {
		t.Fatal("accepted split APK")
	}
	digest := strings.Repeat("A1", 32)
	line := testGame + ":\n  ID: 1234\n  Signatures: [" + strings.Repeat("A1:", 31) + "A1]\n"
	if appLinkSigner(line, testGame) != digest || appLinkSigner(line, testGame+".bilibili") != "" || appLinkSigner(strings.Replace(line, "]", ", A1]", 1), testGame) != "" {
		t.Fatal("invalid signer selection")
	}
	for _, chains := range [][][]*x509.Certificate{nil, {{}}, {{nil}}, {{{Raw: []byte{1}}}, {{Raw: []byte{2}}}}} {
		if _, err := signerDigest(chains); err == nil {
			t.Fatal("accepted ambiguous certificate")
		}
	}
	const prefix = "package:/data/app/~~abc==/game-xyz==/base.apk="
	other := prefix + testGame + ".bilibili versionCode:999\n"
	if _, err := installedVersion(other, testGame); err == nil {
		t.Fatal("accepted wrong channel")
	}
	got, err := installedVersion(other+prefix+testGame+" versionCode:220\r\n", testGame)
	if err != nil || got.code != 220 || got.base != "/data/app/~~abc==/game-xyz==/base.apk" {
		t.Fatal(got, err)
	}
}

func TestAPKUpdatePinsFileAndDevice(t *testing.T) {
	e, dir := testEnv(t)
	t.Setenv("TMPDIR", dir)
	d, err := parseDevice(avdProfile().Device, false)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "selected.apk")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	w, err := z.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("fixture")); err != nil {
		t.Fatal(err)
	}
	if z.Close() != nil || f.Close() != nil {
		t.Fatal("close fixture")
	}
	ctx := t.Context()
	if _, err := readAPKManifest(path); err == nil {
		t.Fatal("malformed manifest")
	}
	if _, err := verifyAPK(ctx, path, 35); err == nil {
		t.Fatal("accepted unsigned file")
	}
	digest, err := snapshotAPK(ctx, path, filepath.Join(dir, "preview.apk"))
	if err != nil {
		t.Fatal(err)
	}
	prev := installedGame{"/data/app/old/base.apk", 1}
	u := APKUpdate{device: d, previous: prev, next: apkManifest{pkg: testGame, code: 2}, path: path, digest: digest}
	avd, base, version := d.avdName, prev.base, "1"
	var installed string
	e.run = func(_ context.Context, _ time.Duration, prog string, args ...string) (reply, error) {
		if prog != d.adb || len(args) < 3 || args[0] != "-s" || args[1] != d.address {
			t.Fatal(prog, args)
		}
		switch strings.Join(args[2:], " ") {
		case "emu avd name":
			return okReply(avd + "\nOK")
		case "shell pm list packages -f --show-versioncode " + testGame:
			return okReply("package:" + base + "=" + testGame + " versionCode:" + version)
		}
		if len(args) != 8 || !slices.Equal(args[2:7], []string{"install", "--no-incremental", "-r", "--pkg", testGame}) || args[7] == path || installed != "" {
			t.Fatal(args)
		}
		installed = args[7]
		if err := validateAPK(installed); err != nil {
			t.Fatal(err)
		}
		version = "2"
		return okReply("Success")
	}
	run := func() error { return u.apply(ctx, e, func(string) {}) }
	u.digest = "changed"
	if err := run(); err == nil || !strings.Contains(err.Error(), "APK 已变化") {
		t.Fatal(err)
	}
	u.digest = digest
	avd = "Other"
	if run() == nil {
		t.Fatal("wrong AVD")
	}
	avd = d.avdName
	base = "/data/app/reinstalled/base.apk"
	if run() == nil {
		t.Fatal("package replaced during confirmation")
	}
	base = prev.base
	if installed != "" {
		t.Fatal("unexpected install")
	}
	if err := run(); err != nil || installed == "" {
		t.Fatal(err)
	}
	if _, err := os.Stat(installed); !os.IsNotExist(err) {
		t.Fatal("snapshot not cleaned up")
	}
	if run() == nil {
		t.Fatal("stale update replayed")
	}
}
