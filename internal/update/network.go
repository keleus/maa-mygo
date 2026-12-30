package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/ghrelease"
	"github.com/keleus/maa-mygo/internal/store"
)

const (
	upstreamRepository = "MaaAssistantArknights/MaaAssistantArknights"
	deltaRepository    = "keleus/maa-core-delta"
	maxMetadata        = 16 << 20
	maxReleaseArchive  = 1 << 30
)

type runtimeConfig struct {
	githubAPI          string
	releaseBase        string
	nightlyBase        string
	deltaBase          string
	otaAPI             string
	resourceVersionURL string
	resourceVersionCDN string
	resourceArchiveURL string
	resourceRelayURL   string
	resourceTreeURL    string
	proxyPrefix        string
	allowHTTP          bool
	now                func() time.Time
	client             *http.Client
	localBuilder       func(context.Context, string, localBuild) error
}

var configForRun = runtimeConfig{
	githubAPI:          "https://api.github.com",
	releaseBase:        "https://github.com",
	nightlyBase:        "https://nightly.link",
	deltaBase:          "https://github.com",
	otaAPI:             "https://api.maa.plus/MaaAssistantArknights/api",
	resourceVersionURL: "https://raw.githubusercontent.com/MaaAssistantArknights/MaaResource/main/resource/version.json",
	resourceVersionCDN: "https://cdn.jsdelivr.net/gh/MaaAssistantArknights/MaaResource@main/resource/version.json",
	resourceArchiveURL: "https://codeload.github.com/MaaAssistantArknights/MaaResource/zip/refs/heads/main",
	resourceRelayURL:   "https://github.com/MaaAssistantArknights/MaaResource/archive/refs/heads/main.zip",
	resourceTreeURL:    "https://api.github.com/repos/MaaAssistantArknights/MaaResource/git/trees/main?recursive=1",
	proxyPrefix:        "https://gh-proxy.org/",
	now:                time.Now,
}

// Tests replace this hook to keep fixture installs inside the test process.
// Production always executes the same binary as a lock-free probe child.
var probeRuntimeForRun func(context.Context, string, store.Runtime) error

type githubUnavailable struct{ cause error }

func (e *githubUnavailable) Error() string {
	return "GitHub 接口暂不可用 · " + e.cause.Error()
}
func (e *githubUnavailable) Unwrap() error { return e.cause }

func (u *updater) httpClient() *http.Client {
	if u.cfg.client != nil {
		return u.cfg.client
	}
	return &http.Client{
		Transport: runtimeTransport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("下载重定向次数过多")
			}
			return u.validateRemoteURL(req.URL.String())
		},
	}
}

var runtimeTransport = func() http.RoundTripper {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.TLSHandshakeTimeout = 15 * time.Second
	transport.ResponseHeaderTimeout = 30 * time.Second
	transport.ExpectContinueTimeout = time.Second
	return ghrelease.RespectLimits(transport)
}()

func (u *updater) validateRemoteURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return errors.New("下载地址无效")
	}
	if parsed.Scheme != "https" && !(u.cfg.allowHTTP && parsed.Scheme == "http") {
		return errors.New("更新仅允许 HTTPS 地址")
	}
	return nil
}

func (u *updater) request(ctx context.Context, raw string) (*http.Response, error) {
	if err := u.validateRemoteURL(raw); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json, application/json;q=0.9, */*;q=0.1")
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("User-Agent", "maa-mygo/runtime-updater")
	return u.httpClient().Do(req)
}

func (u *updater) getJSON(raw string, limit int64, github bool, dst any) error {
	if err := contextError(u.ctx); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(u.ctx, 45*time.Second)
	defer cancel()
	if github {
		data, err := ghrelease.Metadata(ctx, raw, limit)
		if err != nil {
			if u.ctx.Err() != nil {
				return contextError(u.ctx)
			}
			return &githubUnavailable{cause: err}
		}
		if data != nil {
			return decodeMetadata(data, dst)
		}
	}
	response, err := u.request(ctx, raw)
	if err != nil {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		if github {
			return &githubUnavailable{cause: err}
		}
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		err := fmt.Errorf("服务器返回 HTTP %d", response.StatusCode)
		if github && (response.StatusCode == 403 || response.StatusCode == 429 || response.StatusCode >= 500) {
			return &githubUnavailable{cause: err}
		}
		return err
	}
	if response.ContentLength > limit {
		return errors.New("更新元数据超出大小限制")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		return err
	}
	if int64(len(data)) > limit || len(data) == 0 {
		return errors.New("更新元数据为空或超出大小限制")
	}
	return decodeMetadata(data, dst)
}

func decodeMetadata(data []byte, dst any) error {
	dec := json.NewDecoder(strings.NewReader(string(data)))
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("更新元数据格式错误: %w", err)
	}
	if err := dec.Decode(new(json.RawMessage)); err != io.EOF {
		return errors.New("更新元数据末尾有多余内容")
	}
	return nil
}

type releaseAsset struct {
	url    string
	size   int64
	digest string
}

func validateDigest(digest string) error {
	hexDigest, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hexDigest) != sha256.Size*2 {
		return errors.New("GitHub 未提供有效的 SHA-256，已取消安装")
	}
	if _, err := hex.DecodeString(hexDigest); err != nil {
		return errors.New("GitHub 未提供有效的 SHA-256，已取消安装")
	}
	return nil
}

func fileSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	hash := sha256.New()
	if _, err := copyContext(ctx, hash, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func (a releaseAsset) verify(ctx context.Context, path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != a.size {
		return errors.New("发布包大小校验失败")
	}
	digest, err := fileSHA256(ctx, path)
	if err != nil {
		return err
	}
	if !strings.EqualFold(digest, a.digest) {
		return errors.New("发布包 SHA-256 校验失败")
	}
	return nil
}

func (u *updater) fetchVerified(asset releaseAsset, dest string) error {
	if err := validateDigest(asset.digest); err != nil {
		return err
	}
	if asset.size <= 0 || asset.size >= maxReleaseArchive {
		return errors.New("发布包大小异常")
	}
	attempts := []string{asset.url}
	if u.cfg.proxyPrefix != "" {
		attempts = append(attempts, u.cfg.proxyPrefix+asset.url)
	}
	var last error
	for i, raw := range attempts {
		if err := contextError(u.ctx); err != nil {
			return err
		}
		if i > 0 {
			u.log("直连下载失败，改用备用 CDN…")
		}
		_ = os.Remove(dest)
		if err := u.download(raw, dest, asset.size, &asset.size); err != nil {
			var limit *ghrelease.LimitError
			if errors.As(err, &limit) || errors.Is(err, errNoRelay) {
				return err
			}
			last = err
			continue
		}
		if err := asset.verify(u.ctx, dest); err != nil {
			last = err
			_ = os.Remove(dest)
			continue
		}
		return nil
	}
	return fmt.Errorf("下载或校验发布包失败: %w", last)
}

var errNoRelay = errors.New("已跳过备用下载")

// download creates dest exclusively and removes it on every failure. expected
// is a cryptographically selected exact size; limit is only a safety cap when
// expected is nil.
func (u *updater) download(raw, dest string, limit int64, expected *int64) (err error) {
	if err := contextError(u.ctx); err != nil {
		return err
	}
	if limit <= 0 {
		return errors.New("下载大小限制无效")
	}
	ctx, cancel := context.WithTimeout(u.ctx, 30*time.Minute)
	defer cancel()
	response, err := u.request(ctx, raw)
	if err != nil {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		return err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		if response.StatusCode == 403 || response.StatusCode == 404 || response.StatusCode == 429 {
			return fmt.Errorf("下载失败，服务器返回 HTTP %d · %w", response.StatusCode, errNoRelay)
		}
		return fmt.Errorf("下载失败，服务器返回 HTTP %d", response.StatusCode)
	}
	if response.ContentLength > limit {
		return errors.New("下载内容超出大小限制")
	}
	if expected != nil && response.ContentLength >= 0 && response.ContentLength != *expected {
		return errors.New("服务器声明的发布包大小不符")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return err
	}
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if closeErr := f.Close(); err == nil {
			err = closeErr
		}
		if !complete || err != nil {
			_ = os.Remove(dest)
		}
	}()
	written, err := copyContext(ctx, f, io.LimitReader(response.Body, limit+1))
	if err != nil {
		if contextError(u.ctx) != nil {
			return contextError(u.ctx)
		}
		return err
	}
	if written == 0 || written > limit {
		return errors.New("服务器返回了空文件或超出大小限制")
	}
	if expected != nil && written != *expected {
		return errors.New("发布包实际大小不符")
	}
	if err := f.Sync(); err != nil {
		return err
	}
	complete = true
	return nil
}

func copyContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buffer := make([]byte, 128<<10)
	var total int64
	for {
		if err := contextError(ctx); err != nil {
			return total, err
		}
		n, readErr := src.Read(buffer)
		if n > 0 {
			written, err := dst.Write(buffer[:n])
			total += int64(written)
			if err != nil {
				return total, err
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return total, nil
			}
			return total, readErr
		}
	}
}
