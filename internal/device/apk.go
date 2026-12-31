package device

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/avast/apkparser"
	"github.com/avast/apkverifier"
)

type apkManifest struct {
	pkg, name string
	code      uint64
}

func (m *apkManifest) Flush() error { return nil }

func (m *apkManifest) EncodeToken(t xml.Token) error {
	root, ok := t.(xml.StartElement)
	if !ok {
		return nil
	}
	if root.Name.Local != "manifest" {
		return errors.New("无效的 APK 清单")
	}
	var code, major uint64
	for _, a := range root.Attr {
		switch a.Name.Local {
		case "package":
			m.pkg = a.Value
		case "versionName":
			m.name = a.Value
		case "versionCode", "versionCodeMajor":
			n, err := strconv.ParseUint(a.Value, 0, 32)
			if err != nil {
				return errors.New("无法读取 APK 版本号")
			}
			if a.Name.Local == "versionCode" {
				code = n
			} else {
				major = n
			}
		case "split":
			if a.Value != "" {
				return errors.New("请选择完整的单文件 APK")
			}
		}
	}
	m.code = major<<32 | code
	return apkparser.ErrEndParsing
}

func readAPKManifest(path string) (apkManifest, error) {
	var m apkManifest
	z, err := zip.OpenReader(path)
	if err != nil {
		return m, errors.New("无法打开游戏 APK")
	}
	defer z.Close()
	const limit = 8 << 20
	var entry *zip.File
	for _, f := range z.File {
		if f.Name != "AndroidManifest.xml" {
			continue
		}
		if entry != nil || f.UncompressedSize64 > limit {
			return m, errors.New("APK 清单重复或过大")
		}
		entry = f
	}
	if entry != nil {
		r, err := entry.Open()
		if err == nil {
			defer r.Close()
			if apkparser.ParseXml(io.LimitReader(r, limit), &m, nil) == nil && validPackageName(m.pkg) && m.code > 0 {
				return m, nil
			}
		}
	}
	return m, errors.New("无法读取包名或版本号，请选择完整的单文件 APK")
}

func signerDigest(chains [][]*x509.Certificate) (string, error) {
	if len(chains) != 1 || len(chains[0]) == 0 || chains[0][0] == nil || len(chains[0][0].Raw) == 0 {
		return "", errors.New("无法确认唯一的 APK 签名证书")
	}
	return fmt.Sprintf("%X", sha256.Sum256(chains[0][0].Raw)), nil
}

type apkReader struct {
	ctx context.Context
	io.ReadSeeker
}

func (r apkReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.ReadSeeker.Read(b)
}

// Only inspect a private snapshot. The file picker may point at a download
// that's still being written, or at a file that changes during confirmation.
func snapshotAPK(ctx context.Context, src, dest string) (string, error) {
	if err := validateAPK(src); err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", errors.New("无法读取所选 APK")
	}
	defer in.Close()
	hash := sha256.New()
	if cloneAPK(in.Fd(), dest) {
		// APFS can snapshot even a multi-gigabyte game without duplicating it.
		snapshot, openErr := os.Open(dest)
		if openErr != nil {
			return "", errors.New("无法读取 APK 临时文件")
		}
		defer snapshot.Close()
		_, err = io.Copy(hash, apkReader{ctx, snapshot})
	} else {
		out, openErr := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			return "", errors.New("无法创建 APK 临时文件")
		}
		_, err = io.Copy(io.MultiWriter(out, hash), apkReader{ctx, in})
		if closeErr := out.Close(); err == nil {
			err = closeErr
		}
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", errors.New("无法暂存 APK，请检查本机可用空间")
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

func verifyAPK(ctx context.Context, path string, api int32) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("无法读取待验证的 APK")
	}
	defer f.Close()
	v, err := apkverifier.VerifyWithSdkVersionReader(apkReader{ctx, f}, nil, api, api)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", errors.New("APK 签名验证失败，请重新获取可信的完整安装包")
	}
	return signerDigest(v.SignerCerts)
}

func (m apkManifest) version() string {
	if len(m.name) > 0 && len(m.name) <= 48 && strings.Trim(m.name, "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ._-") == "" {
		return fmt.Sprintf("%s（%d）", m.name, m.code)
	}
	return fmt.Sprintf("版本号 %d", m.code)
}
