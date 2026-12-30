// Package ghrelease reads public GitHub release pages without REST credentials.
// Download locations are constructed locally. Never follow a link from release notes.
package ghrelease

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/net/html"
)

type Source struct {
	Client     *http.Client
	Base, Repo string
}

func (s Source) page(ctx context.Context, suffix string) (string, []byte, error) {
	raw := s.Base + "/" + s.Repo + "/releases/" + suffix
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Accept", "text/html")
	resp, err := s.Client.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("GitHub 发布页 HTTP %d", resp.StatusCode)
	}
	final := resp.Request.URL.String()
	if suffix != "latest" && final != raw {
		return "", nil, errors.New("发布附件列表重定向异常")
	}
	const limit = 2 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) == 0 || len(b) > limit {
		return "", nil, errors.New("无法读取 GitHub 发布页")
	}
	return final, b, nil
}

// Latest uses the repository's latest redirect, never headings or user-written links.
func (s Source) Latest(ctx context.Context) (string, string, error) {
	final, b, err := s.page(ctx, "latest")
	if err != nil {
		return "", "", err
	}
	tag, ok := strings.CutPrefix(final, s.Base+"/"+s.Repo+"/releases/tag/")
	if !ok || tag == "" || strings.ContainsAny(tag, "/?#%") {
		return "", "", errors.New("GitHub 最新发布地址不符")
	}
	return tag, notes(b), nil
}

func attr(t html.Token, name string) string {
	for _, a := range t.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}

func notes(b []byte) string {
	z := html.NewTokenizer(bytes.NewReader(b))
	depth := 0
	var text strings.Builder
	for {
		switch z.Next() {
		case html.ErrorToken:
			return ""
		case html.StartTagToken:
			t := z.Token()
			if t.Data == "div" && (depth > 0 || attr(t, "data-test-selector") == "body-content") {
				depth++
			}
		case html.EndTagToken:
			if depth > 0 && z.Token().Data == "div" {
				depth--
				if depth == 0 {
					return strings.Join(strings.Fields(text.String()), " ")
				}
			}
		case html.TextToken:
			if depth > 0 {
				text.Write(z.Text())
				text.WriteByte(' ')
			}
		}
	}
}

// AssetDigest binds the exact download path and the digest within the same
// GitHub-generated asset row. Missing/ambiguous metadata needs the API.
func (s Source) AssetDigest(ctx context.Context, tag, name string) (string, error) {
	_, b, err := s.page(ctx, "expanded_assets/"+tag)
	if err != nil {
		return "", err
	}
	want := "/" + s.Repo + "/releases/download/" + tag + "/" + name
	z := html.NewTokenizer(bytes.NewReader(b))
	var digest, found string
	var row, match bool
	bad := errors.New("GitHub 发布页缺少唯一、可核验的附件")
	for {
		switch z.Next() {
		case html.ErrorToken:
			if z.Err() != io.EOF || row || found == "" {
				return "", bad
			}
			return found, nil
		case html.StartTagToken:
			t := z.Token()
			switch t.Data {
			case "li":
				if row {
					return "", bad
				}
				row, match, digest = true, false, ""
			case "a":
				if row && attr(t, "href") == want {
					if match {
						return "", bad
					}
					match = true
				}
			case "clipboard-copy":
				if v := attr(t, "value"); row && strings.HasPrefix(v, "sha256:") {
					if digest != "" {
						return "", bad
					}
					digest = v
				}
			}
		case html.EndTagToken:
			if z.Token().Data != "li" {
				continue
			}
			if row && match {
				d, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
				if found != "" || err != nil || len(d) != 32 {
					return "", bad
				}
				found = strings.ToLower(digest)
			}
			row = false
		}
	}
}

// GitHub displays rounded sizes on the assets page. Request only headers to
// obtain the exact byte count when the official feed doesn't already have it.
func (s Source) Size(ctx context.Context, tag, name string) (int64, error) {
	raw := s.Base + "/" + s.Repo + "/releases/download/" + tag + "/" + name
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, raw, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := s.Client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength <= 0 || resp.ContentLength >= 1<<30 {
		return 0, errors.New("无法确认发布附件大小")
	}
	return resp.ContentLength, nil
}
