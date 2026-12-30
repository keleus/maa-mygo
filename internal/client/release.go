// Package client updates only the application bundle. It never resolves,
// downloads or selects a MaaCore installation.
package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/ghrelease"
)

const (
	Version = "0.4.11"
	Repo    = "keleus/maa-mygo"
	Bundle  = "local.maamac.desktop"
	AppName = "MaaMyGO"
	feed    = "https://api.github.com/repos/" + Repo + "/releases"
)

type Release struct {
	Tag, Notes, URL, Digest string
	Size                    int64
	Newer                   bool
}

func (r Release) Downloadable() bool { return r.Newer && r.URL != "" }

func (r Release) Label() string {
	switch {
	case r.Tag == "":
		return "尚未发布稳定版"
	case !r.Newer:
		return "当前已是最新版本 · v" + Version
	case !r.Downloadable():
		return r.Tag + " · 暂无匹配的 DMG"
	default:
		return "可更新至 " + r.Tag
	}
}

func stable(tag string) ([3]uint64, error) {
	var v [3]uint64
	bad := errors.New("客户端发布标签应为 v主版本.次版本.修订号")
	fields := strings.Split(strings.TrimPrefix(tag, "v"), ".")
	if !strings.HasPrefix(tag, "v") || len(fields) != 3 {
		return v, bad
	}
	for i, s := range fields {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil || strconv.FormatUint(n, 10) != s {
			return v, bad
		}
		v[i] = n
	}
	return v, nil
}

func parse(b []byte) (Release, error) {
	var data struct {
		Tag        string `json:"tag_name"`
		Draft      *bool  `json:"draft"`
		Prerelease *bool  `json:"prerelease"`
		Body       string `json:"body"`
		Assets     []struct {
			Name, State, Digest string
			Size                int64
			URL                 string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(b, &data); err != nil || data.Draft == nil || *data.Draft || data.Prerelease == nil || *data.Prerelease || data.Assets == nil {
		return Release{}, errors.New("客户端发布信息无效")
	}
	r, err := releaseInfo(data.Tag, data.Body)
	if err != nil {
		return Release{}, err
	}
	name := fmt.Sprintf("%s-%s-macos-aarch64.dmg", AppName, data.Tag)
	want := "https://github.com/" + Repo + "/releases/download/" + data.Tag + "/" + name
	for _, a := range data.Assets {
		if a.Name != name || a.State != "uploaded" || a.URL != want || a.Size < 1 || a.Size >= 1<<30 {
			continue
		}
		digest, ok := strings.CutPrefix(a.Digest, "sha256:")
		raw, err := hex.DecodeString(digest)
		if !ok || err != nil || len(raw) != sha256.Size {
			continue
		}
		if r.URL != "" {
			return Release{}, errors.New("存在重复的客户端附件")
		}
		r.URL, r.Size, r.Digest = a.URL, a.Size, strings.ToLower(digest)
	}
	return r, nil
}

func releaseInfo(tag, notes string) (Release, error) {
	candidate, err := stable(tag)
	if err != nil {
		return Release{}, err
	}
	current, err := stable("v" + Version)
	if err != nil {
		return Release{}, err
	}
	body := []rune(strings.Join(strings.Fields(notes), " "))
	r := Release{Tag: tag, Notes: string(body[:min(len(body), 160)])}
	for i, n := range candidate {
		if n != current[i] {
			r.Newer = n > current[i]
			break
		}
	}
	return r, nil
}

func get(ctx context.Context, url string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", AppName+"/"+Version)
	return httpClient().Do(request)
}

func httpClient() *http.Client {
	return &http.Client{
		Timeout:   10 * time.Minute,
		Transport: ghrelease.RespectLimits(http.DefaultTransport),
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme != "https" || len(via) > 5 {
				return errors.New("更新地址重定向异常")
			}
			return nil
		},
	}
}

func Check(ctx context.Context) (Release, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	b, cliErr := ghrelease.Metadata(ctx, feed+"/latest", 2<<20)
	if b != nil {
		return parse(b)
	}
	var limit *ghrelease.LimitError
	if cliErr != nil && !errors.As(cliErr, &limit) {
		return Release{}, cliErr
	}
	pageCtx, stop := context.WithTimeout(ctx, 15*time.Second)
	r, pageErr := checkPage(pageCtx, ghrelease.Source{Client: httpClient(), Base: "https://github.com", Repo: Repo})
	stop()
	if pageErr == nil {
		return r, nil
	}
	if cliErr != nil {
		return Release{}, errors.Join(cliErr, pageErr)
	}
	if errors.As(pageErr, &limit) {
		return Release{}, pageErr
	}
	if ctx.Err() != nil {
		return Release{}, ctx.Err()
	}
	r, err := checkAPI(ctx)
	if err != nil {
		return Release{}, fmt.Errorf("发布页不可用（%v），接口查询失败 · %w", pageErr, err)
	}
	return r, nil
}

func checkPage(ctx context.Context, src ghrelease.Source) (Release, error) {
	tag, notes, err := src.Latest(ctx)
	if err != nil {
		return Release{}, err
	}
	r, err := releaseInfo(tag, notes)
	if err != nil || !r.Newer {
		return r, err
	}
	name := AppName + "-" + tag + "-macos-aarch64.dmg"
	digest, err := src.AssetDigest(ctx, tag, name)
	if err != nil {
		return Release{}, err
	}
	size, err := src.Size(ctx, tag, name)
	if err != nil {
		return Release{}, err
	}
	r.URL = "https://github.com/" + Repo + "/releases/download/" + tag + "/" + name
	r.Size, r.Digest = size, strings.TrimPrefix(digest, "sha256:")
	return r, nil
}

func checkAPI(ctx context.Context) (Release, error) {
	resp, err := get(ctx, feed+"/latest")
	if err != nil {
		return Release{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		list, err := get(ctx, feed+"?per_page=1")
		if err != nil {
			return Release{}, err
		}
		defer list.Body.Close()
		var rows []json.RawMessage
		if list.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(list.Body, 2<<20)).Decode(&rows) == nil && rows != nil {
			return Release{}, nil
		}
	}
	if resp.StatusCode != http.StatusOK {
		return Release{}, fmt.Errorf("查询客户端更新失败 · HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(b) > 2<<20 {
		return Release{}, errors.New("无法读取客户端发布信息")
	}
	return parse(b)
}

func saveImage(src io.Reader, file string, release Release) (err error) {
	out, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(file)
		}
	}()
	hash := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, hash), io.LimitReader(src, release.Size+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != release.Size || hex.EncodeToString(hash.Sum(nil)) != release.Digest {
		return errors.New("DMG 长度或 SHA-256 不符")
	}
	complete = true
	return nil
}
