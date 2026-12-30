package ghrelease

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

// Only public metadata for these fixed repositories can reach the user's gh.
// A nil result means no usable CLI session: try the public page or anonymous API.
func Metadata(ctx context.Context, raw string, limit int64) ([]byte, error) {
	endpoint := apiEndpoint(raw)
	if endpoint == "" || store.TestMode() {
		return nil, nil
	}
	if err := githubLimits.check("api.github.com"); err != nil {
		return nil, err
	}
	// Finder-launched apps generally don't inherit the shell's Homebrew PATH.
	for _, name := range []string{"/opt/homebrew/bin/gh", "/usr/local/bin/gh", "gh"} {
		if exe, err := exec.LookPath(name); err == nil && filepath.IsAbs(exe) {
			return cliMetadata(ctx, exe, endpoint, limit, &githubLimits)
		}
	}
	return nil, nil
}

func apiEndpoint(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "api.github.com" || u.User != nil || u.Fragment != "" ||
		u.RawPath != "" || strings.ContainsAny(raw, "{}\\") || strings.Contains(u.Path, "..") {
		return ""
	}
	for _, prefix := range []string{"/repos/keleus/maa-mygo/releases/",
		"/repos/MaaAssistantArknights/MaaAssistantArknights/releases/",
		"/repos/MaaAssistantArknights/MaaAssistantArknights/actions/",
		"/repos/MaaAssistantArknights/MaaAssistantArknights/commits/",
		"/repos/MaaAssistantArknights/MaaResource/git/trees/"} {
		if strings.HasPrefix(u.Path, prefix) {
			return u.RequestURI()
		}
	}
	return ""
}

func cliMetadata(parent context.Context, exe, endpoint string, limit int64, limits *cooldowns) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	args := []string{"api", "--hostname", "github.com", "--method", "GET", "--include"}
	if strings.Contains(endpoint, "/actions/") {
		args = append(args, "--cache", "2m")
	}
	cmd := exec.CommandContext(ctx, exe, append(args, endpoint)...)
	cmd.Dir = "/"
	cmd.Env = append(os.Environ(), "GH_HOST=github.com", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "GH_NO_EXTENSION_UPDATE_NOTIFIER=1", "GH_DEBUG=", "GH_PAGER=cat", "GH_FORCE_TTY=", "NO_COLOR=1")
	// No auth token, shell expansion, or login prompts. Never log stderr.
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, nil
	}
	if err = cmd.Start(); err != nil {
		return nil, parent.Err()
	}
	const extra = 64 << 10
	raw, readErr := io.ReadAll(io.LimitReader(out, limit+extra+1))
	if readErr != nil || int64(len(raw)) > limit+extra {
		cancel()
	}
	waitErr := cmd.Wait()
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	if int64(len(raw)) > limit+extra {
		return nil, errors.New("GitHub CLI 返回的元数据过大")
	}
	if readErr != nil || ctx.Err() != nil {
		return nil, nil
	}
	// --include renders decoded body bytes, independent of Transfer-Encoding.
	r := bufio.NewReader(bytes.NewReader(raw))
	tr := textproto.NewReader(r)
	line, err := tr.ReadLine()
	fields := strings.Fields(line)
	if err != nil || len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return nil, nil
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return nil, nil
	}
	headers, err := tr.ReadMIMEHeader()
	if err != nil {
		return nil, nil
	}
	if err := limits.observe("api.github.com", status, http.Header(headers)); err != nil {
		return nil, err
	}
	if waitErr != nil || status != 200 {
		return nil, nil
	}
	body, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil || len(body) == 0 || int64(len(body)) > limit {
		return nil, errors.New("GitHub CLI 返回的元数据为空或超出限制")
	}
	return body, nil
}
