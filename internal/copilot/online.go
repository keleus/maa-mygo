package copilot

import (
	"bytes"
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
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/store"
)

const (
	apiBaseURL            = "https://prts.maa.plus"
	apiHost               = "prts.maa.plus"
	defaultRequestTimeout = 15 * time.Second
	defaultMaxRequests    = 256
)

// defaultTransport is nil in production so defaultClient uses a hardened
// http.Transport. Tests in this package may swap it to an in-memory RoundTripper.
var defaultTransport http.RoundTripper

// Client fetches and caches public copilot operations and operation sets from
// prts.maa.plus. It only performs read-only GET requests, never executes
// scripts, and never submits ratings.
type Client struct {
	Transport   http.RoundTripper
	Timeout     time.Duration
	MaxRequests int
	MaxBytes    int64
	// Refresh attempts to fetch the latest remote copy even when a valid local
	// cache exists, falling back to the valid local cache if the network fails.
	Refresh bool
}

func defaultClient() *Client {
	return &Client{
		Transport:   defaultTransport,
		Timeout:     defaultRequestTimeout,
		MaxRequests: defaultMaxRequests,
		MaxBytes:    maxFileBytes,
	}
}

func (c *Client) timeout() time.Duration {
	if c != nil && c.Timeout > 0 {
		return c.Timeout
	}
	return defaultRequestTimeout
}

func (c *Client) maxRequests() int {
	if c != nil && c.MaxRequests > 0 {
		return c.MaxRequests
	}
	return defaultMaxRequests
}

func (c *Client) maxBytes() int64 {
	if c != nil && c.MaxBytes > 0 && c.MaxBytes <= maxFileBytes {
		return c.MaxBytes
	}
	return maxFileBytes
}

func (c *Client) refresh() bool {
	return c != nil && c.Refresh
}

func (c *Client) transport() http.RoundTripper {
	if c != nil && c.Transport != nil {
		return c.Transport
	}
	if defaultTransport != nil {
		return defaultTransport
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 10 * time.Second
	tr.ResponseHeaderTimeout = c.timeout()
	tr.ExpectContinueTimeout = time.Second
	return tr
}

func (c *Client) httpClient() *http.Client {
	return &http.Client{
		Transport: c.transport(),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("作业站请求不允许重定向")
		},
	}
}

// Prepare populates missing or invalid remote copilot caches for all enabled
// Copilot, ParadoxCopilot and SSSCopilot tasks in p before Resolve runs.
// Disabled tasks, unchecked list items, local files, local:// copies and
// builtin:// entries are left untouched. In test mode no network request is
// ever issued and only existing local caches are read.
func Prepare(ctx context.Context, home string, p model.Profile, log func(string)) error {
	return defaultClient().Prepare(ctx, home, p, log)
}

// Prepare runs Prepare using the receiver's client settings.
func (c *Client) Prepare(ctx context.Context, home string, p model.Profile, log func(string)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cleanHome, err := cleanAbsHome(home)
	if err != nil {
		return err
	}

	s := newSession(c)
	seenSets := make(map[uint32]bool)
	seenOps := make(map[uint32]bool)

	for _, task := range p.Tasks {
		if !task.Enabled {
			continue
		}
		if _, ok := kindLabels[task.Kind]; !ok {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sources, err := activeTaskSources(task.Kind, task.Params)
		if err != nil {
			return err
		}
		for _, rawSrc := range sources {
			if err := ctx.Err(); err != nil {
				return err
			}
			ck, cid, err := parseCode(rawSrc)
			if err != nil {
				return err
			}
			switch ck {
			case 0:
				// Local file, builtin://, local:// or inline JSON: leave as-is.
				continue
			case 1:
				if seenOps[cid] {
					continue
				}
				seenOps[cid] = true
				if _, _, err := s.ensureCopilot(ctx, cleanHome, cid, log); err != nil {
					return err
				}
			case 2:
				if task.Kind == "SSSCopilot" {
					return errors.New("保全派驻仅支持单个作业")
				}
				if seenSets[cid] {
					continue
				}
				seenSets[cid] = true
				ids, _, err := s.ensureSet(ctx, cleanHome, cid, log)
				if err != nil {
					return err
				}
				for _, mid := range ids {
					if err := ctx.Err(); err != nil {
						return err
					}
					if seenOps[mid] {
						continue
					}
					seenOps[mid] = true
					if _, _, err := s.ensureCopilot(ctx, cleanHome, mid, log); err != nil {
						return err
					}
				}
			}
		}
	}
	return nil
}

// FetchCopilot returns the validated JSON bytes for a single online operation,
// reading from or populating home/copilot/<id>.json according to Client settings.
func (c *Client) FetchCopilot(ctx context.Context, home string, id uint32, log func(string)) ([]byte, error) {
	if id == 0 {
		return nil, errors.New("作业编号应为正整数")
	}
	cleanHome, err := cleanAbsHome(home)
	if err != nil {
		return nil, err
	}
	raw, _, err := newSession(c).ensureCopilot(ctx, cleanHome, id, log)
	return raw, err
}

// FetchSet returns the validated member IDs and summary note for an online
// operation set, reading from or populating home/copilot/s<id>.json.
func (c *Client) FetchSet(ctx context.Context, home string, id uint32, log func(string)) ([]uint32, string, error) {
	if id == 0 {
		return nil, "", errors.New("作业编号应为正整数")
	}
	cleanHome, err := cleanAbsHome(home)
	if err != nil {
		return nil, "", err
	}
	return newSession(c).ensureSet(ctx, cleanHome, id, log)
}

func activeTaskSources(kind string, params map[string]any) ([]string, error) {
	listKey := "copilot_list"
	if kind == "ParadoxCopilot" {
		listKey = "list"
	}
	fileStr, _ := params["filename"].(string)
	hasFile := strings.TrimSpace(fileStr) != ""
	rawList, hasListKey := params[listKey]
	inputs, isList := asSlice(rawList)
	if hasFile && hasListKey && rawList != nil {
		return nil, errors.New("单个作业与作业列表只能设置一项")
	}
	if !isList {
		if !hasFile {
			return nil, errors.New("请选择作业文件或填写列表")
		}
		inputs = []any{fileStr}
	}
	if len(inputs) == 0 || len(inputs) > limit {
		return nil, fmt.Errorf("请选择 1 至 %d 份作业", limit)
	}
	if kind == "SSSCopilot" && isList {
		return nil, errors.New("保全派驻仅支持单个作业")
	}

	out := make([]string, 0, len(inputs))
	for _, input := range inputs {
		row, _ := input.(map[string]any)
		if row != nil {
			for _, k := range []string{"checked", "is_raid"} {
				if v, ok := row[k]; ok {
					if _, ok := v.(bool); !ok {
						return nil, errors.New("作业勾选或突袭设置无效")
					}
				}
			}
			if b, ok := row["checked"].(bool); ok && !b {
				continue
			}
		}
		rawSrc, ok := input.(string)
		if !ok && row != nil {
			rawSrc, ok = row["filename"].(string)
		}
		if !ok || strings.TrimSpace(rawSrc) == "" {
			return nil, errors.New("作业缺少路径")
		}
		out = append(out, rawSrc)
	}
	if len(out) == 0 {
		return nil, errors.New("请至少勾选一份作业")
	}
	return out, nil
}

type cacheState int

const (
	cacheMissing cacheState = iota
	cacheValid
	cacheCorrupt
	cacheUnsafe
)

type fetchSession struct {
	client     *Client
	httpClient *http.Client
	mu         sync.Mutex
	requests   int
}

func newSession(c *Client) *fetchSession {
	if c == nil {
		c = defaultClient()
	}
	return &fetchSession{
		client:     c,
		httpClient: c.httpClient(),
	}
}

func (s *fetchSession) consumeBudget() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.requests >= s.client.maxRequests() {
		return fmt.Errorf("本次作业请求次数已达上限（%d 次）", s.client.maxRequests())
	}
	s.requests++
	return nil
}

func validateAPIURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return errors.New("作业站请求地址无效")
	}
	if u.Scheme != "https" {
		return errors.New("作业站仅允许 HTTPS 请求")
	}
	if !strings.EqualFold(u.Hostname(), apiHost) {
		return errors.New("仅允许访问指定作业站域名 prts.maa.plus")
	}
	if port := u.Port(); port != "" && port != "443" {
		return errors.New("作业站端口无效")
	}
	return nil
}

func (s *fetchSession) getEnvelope(ctx context.Context, rawURL string, expectedID uint32) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if store.TestMode() {
		return nil, errors.New("测试模式禁止联网下载作业")
	}
	if err := validateAPIURL(rawURL); err != nil {
		return nil, err
	}
	if err := s.consumeBudget(); err != nil {
		return nil, err
	}

	reqCtx, cancel := context.WithTimeout(ctx, s.client.timeout())
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "maa-mygo/copilot")

	resp, err := s.httpClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("连接作业站超时")
		}
		return nil, fmt.Errorf("无法连接作业站 · %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("作业站返回 HTTP %d", resp.StatusCode)
	}

	limitBytes := s.client.maxBytes()
	if resp.ContentLength > limitBytes {
		return nil, errors.New("作业站返回内容超出大小限制")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limitBytes+1))
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("读取作业站响应超时")
		}
		return nil, fmt.Errorf("读取作业站响应失败 · %w", err)
	}
	if len(body) == 0 || int64(len(body)) > limitBytes {
		return nil, errors.New("作业站返回内容为空或超出大小限制")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return parseEnvelope(body, expectedID)
}

func parseEnvelope(body []byte, expectedID uint32) (json.RawMessage, error) {
	raw := trimJSON(body)
	if !isJSON(raw, '{') {
		return nil, errors.New("作业站响应格式有误")
	}
	var env struct {
		StatusCode json.RawMessage `json:"status_code"`
		Message    string          `json:"message"`
		Data       json.RawMessage `json:"data"`
	}
	if err := strictUnmarshal(raw, &env); err != nil {
		return nil, errors.New("作业站响应格式有误")
	}
	code, ok := parseExactInt64(env.StatusCode)
	if !ok || code != 200 {
		msg := sanitizeLogText(env.Message, 120)
		if msg == "" {
			msg = "请求未成功"
		}
		return nil, fmt.Errorf("作业站 · %s", msg)
	}
	dataRaw := bytes.TrimSpace(env.Data)
	if !isJSON(dataRaw, '{') {
		return nil, errors.New("作业站未返回有效数据")
	}
	var head struct {
		ID json.RawMessage `json:"id"`
	}
	if err := strictUnmarshal(dataRaw, &head); err != nil {
		return nil, errors.New("作业站数据格式有误")
	}
	if nonNull(head.ID) {
		gotID, ok := parseExactUint32(head.ID)
		if !ok || gotID != expectedID {
			return nil, errors.New("作业站返回了其他编号的数据")
		}
	}
	return dataRaw, nil
}

func (s *fetchSession) ensureCopilot(ctx context.Context, home string, id uint32, log func(string)) ([]byte, copilotDoc, error) {
	if err := ctx.Err(); err != nil {
		return nil, copilotDoc{}, err
	}
	cachedRaw, cachedDoc, state, cacheErr := readCachedCopilot(home, id)
	if state == cacheUnsafe {
		return nil, copilotDoc{}, cacheErr
	}
	if state == cacheValid && !s.client.refresh() {
		return cachedRaw, cachedDoc, nil
	}
	if store.TestMode() {
		if state == cacheValid {
			return cachedRaw, cachedDoc, nil
		}
		return nil, copilotDoc{}, fmt.Errorf("作业 %d 未在本地缓存，测试模式禁止联网下载", id)
	}

	if log != nil {
		log(fmt.Sprintf("正在获取作业 %d…", id))
	}
	rawURL := fmt.Sprintf("%s/copilot/get/%d", apiBaseURL, id)
	dataRaw, err := s.getEnvelope(ctx, rawURL, id)
	if err != nil {
		if ctx.Err() == nil && state == cacheValid {
			if log != nil {
				log(fmt.Sprintf("作业 %d 远端获取失败，已回退本地缓存", id))
			}
			return cachedRaw, cachedDoc, nil
		}
		return nil, copilotDoc{}, fmt.Errorf("作业 %d · %w", id, err)
	}

	compact, doc, err := parseRemoteCopilot(dataRaw, s.client.maxBytes())
	if err != nil {
		if ctx.Err() == nil && state == cacheValid {
			if log != nil {
				log(fmt.Sprintf("作业 %d 远端校验未通过，已回退本地缓存", id))
			}
			return cachedRaw, cachedDoc, nil
		}
		return nil, copilotDoc{}, fmt.Errorf("作业 %d · %w", id, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, copilotDoc{}, err
	}
	if err := writeCacheAtomic(home, "copilot", fmt.Sprintf("%d.json", id), compact); err != nil {
		return nil, copilotDoc{}, fmt.Errorf("作业 %d · %w", id, err)
	}
	return compact, doc, nil
}

func parseRemoteCopilot(dataRaw []byte, maxBytes int64) ([]byte, copilotDoc, error) {
	var payload struct {
		Type      json.RawMessage `json:"type"`
		Available *bool           `json:"available"`
		Content   *string         `json:"content"`
	}
	if err := strictUnmarshal(dataRaw, &payload); err != nil {
		return nil, copilotDoc{}, errors.New("作业站数据格式有误")
	}
	if bytes.Equal(bytes.TrimSpace(payload.Type), []byte(`"VIDEO"`)) {
		return nil, copilotDoc{}, errors.New("这是视频投稿，请改用包含操作步骤的作业码")
	}
	if payload.Available != nil && !*payload.Available {
		return nil, copilotDoc{}, errors.New("该作业已不可用，请选择其他作业")
	}
	if payload.Content == nil || strings.TrimSpace(*payload.Content) == "" {
		return nil, copilotDoc{}, errors.New("作业站未返回作业内容")
	}
	return validateCopilotBytes([]byte(*payload.Content), maxBytes)
}

func validateCopilotBytes(raw []byte, maxBytes int64) ([]byte, copilotDoc, error) {
	if int64(len(raw)) > maxBytes {
		return nil, copilotDoc{}, errors.New("作业超过 8 MB")
	}
	if !utf8.Valid(raw) {
		return nil, copilotDoc{}, errors.New("作业 JSON 格式有误")
	}
	trimmed := trimJSON(raw)
	if !isJSON(trimmed, '{') {
		return nil, copilotDoc{}, errors.New("作业 JSON 格式有误")
	}
	var doc copilotDoc
	if err := strictUnmarshal(trimmed, &doc); err != nil {
		return nil, copilotDoc{}, errors.New("作业 JSON 格式有误")
	}
	if err := checkCopilot(doc); err != nil {
		return nil, copilotDoc{}, err
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err != nil {
		return nil, copilotDoc{}, errors.New("作业 JSON 格式有误")
	}
	return compact.Bytes(), doc, nil
}

func (s *fetchSession) ensureSet(ctx context.Context, home string, id uint32, log func(string)) ([]uint32, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	cachedIDs, cachedNote, state, cacheErr := readCachedSet(home, id)
	if state == cacheUnsafe {
		return nil, "", cacheErr
	}
	if state == cacheValid && !s.client.refresh() {
		return cachedIDs, cachedNote, nil
	}
	if store.TestMode() {
		if state == cacheValid {
			return cachedIDs, cachedNote, nil
		}
		return nil, "", fmt.Errorf("作业集 s%d 未在本地缓存，测试模式禁止联网下载", id)
	}

	if log != nil {
		log(fmt.Sprintf("正在获取作业集 s%d…", id))
	}
	rawURL := fmt.Sprintf("%s/set/get?id=%d", apiBaseURL, id)
	dataRaw, err := s.getEnvelope(ctx, rawURL, id)
	if err != nil {
		if ctx.Err() == nil && state == cacheValid {
			if log != nil {
				log(fmt.Sprintf("作业集 s%d 远端获取失败，已回退本地缓存", id))
			}
			return cachedIDs, cachedNote, nil
		}
		return nil, "", fmt.Errorf("作业集 s%d · %w", id, err)
	}

	ids, note, cacheBytes, err := parseRemoteSet(dataRaw, id)
	if err != nil {
		if ctx.Err() == nil && state == cacheValid {
			if log != nil {
				log(fmt.Sprintf("作业集 s%d 远端校验未通过，已回退本地缓存", id))
			}
			return cachedIDs, cachedNote, nil
		}
		return nil, "", fmt.Errorf("作业集 s%d · %w", id, err)
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if err := writeCacheAtomic(home, "copilot", fmt.Sprintf("s%d.json", id), cacheBytes); err != nil {
		return nil, "", fmt.Errorf("作业集 s%d · %w", id, err)
	}
	return ids, note, nil
}

func parseRemoteSet(dataRaw []byte, id uint32) ([]uint32, string, []byte, error) {
	var payload struct {
		IDs         json.RawMessage `json:"copilot_ids"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
	}
	if err := strictUnmarshal(dataRaw, &payload); err != nil {
		return nil, "", nil, fmt.Errorf("作业集 s%d 格式有误", id)
	}
	ids, err := parseSetIDs(payload.IDs, id)
	if err != nil {
		return nil, "", nil, err
	}
	cacheObj := struct {
		IDs         []uint32 `json:"copilot_ids"`
		Name        string   `json:"name,omitempty"`
		Description string   `json:"description,omitempty"`
	}{
		IDs:         ids,
		Name:        payload.Name,
		Description: payload.Description,
	}
	cacheBytes, err := json.Marshal(cacheObj)
	if err != nil {
		return nil, "", nil, err
	}
	return ids, formatSetInfo(payload.Name, payload.Description), cacheBytes, nil
}

func parseSetIDs(raw json.RawMessage, setID uint32) ([]uint32, error) {
	if !isJSON(raw, '[') {
		return nil, fmt.Errorf("作业集 s%d 格式有误", setID)
	}
	var items []json.RawMessage
	if err := strictUnmarshal(raw, &items); err != nil {
		return nil, fmt.Errorf("作业集 s%d 格式有误", setID)
	}
	if len(items) == 0 || len(items) > limit {
		return nil, fmt.Errorf("作业集为空或超过 %d 项", limit)
	}
	out := make([]uint32, 0, len(items))
	for _, elem := range items {
		tok := strings.TrimSpace(string(elem))
		if strings.HasPrefix(tok, `"`) {
			if err := json.Unmarshal(elem, &tok); err != nil {
				return nil, fmt.Errorf("作业集 s%d 含无效编号", setID)
			}
		}
		n, err := parsePosU32(tok)
		if err != nil {
			return nil, fmt.Errorf("作业集 s%d · %w", setID, err)
		}
		out = append(out, n)
	}
	return out, nil
}

func readCachedCopilot(home string, id uint32) ([]byte, copilotDoc, cacheState, error) {
	raw, state, err := readCacheBytes(home, "copilot", fmt.Sprintf("%d.json", id), "作业缓存路径越界或为符号链接")
	if state != cacheValid {
		return nil, copilotDoc{}, state, err
	}
	compact, doc, err := validateCopilotBytes(raw, maxFileBytes)
	if err != nil {
		return nil, copilotDoc{}, cacheCorrupt, err
	}
	return compact, doc, cacheValid, nil
}

func readCachedSet(home string, id uint32) ([]uint32, string, cacheState, error) {
	raw, state, err := readCacheBytes(home, "copilot", fmt.Sprintf("s%d.json", id), "作业集缓存路径越界或为符号链接")
	if state != cacheValid {
		return nil, "", state, err
	}
	trimmed := trimJSON(raw)
	if isJSON(trimmed, '[') {
		ids, err := parseSetIDs(trimmed, id)
		if err != nil {
			return nil, "", cacheCorrupt, err
		}
		return ids, "", cacheValid, nil
	}
	if !isJSON(trimmed, '{') {
		return nil, "", cacheCorrupt, fmt.Errorf("作业集 s%d 格式有误", id)
	}
	var obj struct {
		IDs         json.RawMessage `json:"copilot_ids"`
		Name        string          `json:"name"`
		Description string          `json:"description"`
	}
	if err := strictUnmarshal(trimmed, &obj); err != nil {
		return nil, "", cacheCorrupt, fmt.Errorf("作业集 s%d 格式有误", id)
	}
	ids, err := parseSetIDs(obj.IDs, id)
	if err != nil {
		return nil, "", cacheCorrupt, err
	}
	return ids, formatSetInfo(obj.Name, obj.Description), cacheValid, nil
}

func readCacheBytes(home, subdir, filename, escapeMsg string) ([]byte, cacheState, error) {
	realHome, err := verifyHomeDir(home)
	if err != nil {
		return nil, cacheUnsafe, err
	}
	dir, exists, err := inspectSafeSubdir(home, realHome, subdir, escapeMsg)
	if err != nil {
		return nil, cacheUnsafe, err
	}
	if !exists {
		return nil, cacheMissing, nil
	}
	target := filepath.Join(dir, filename)
	f, err := os.OpenFile(target, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, cacheMissing, nil
		}
		if errors.Is(err, syscall.ELOOP) {
			return nil, cacheUnsafe, errors.New(escapeMsg)
		}
		return nil, cacheUnsafe, fmt.Errorf("无法读取缓存文件 · %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, cacheUnsafe, fmt.Errorf("无法读取缓存文件 · %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, cacheUnsafe, errors.New(escapeMsg)
	}
	realFile, err := filepath.EvalSymlinks(target)
	if err != nil || filepath.Dir(realFile) != filepath.Join(realHome, subdir) {
		return nil, cacheUnsafe, errors.New(escapeMsg)
	}
	if info.Size() > maxFileBytes {
		return nil, cacheCorrupt, errors.New("作业超过 8 MB")
	}
	buf, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, cacheCorrupt, err
	}
	if int64(len(buf)) > maxFileBytes {
		return nil, cacheCorrupt, errors.New("作业超过 8 MB")
	}
	return buf, cacheValid, nil
}

func cleanAbsHome(home string) (string, error) {
	if home == "" || !filepath.IsAbs(home) {
		return "", errors.New("配置目录必须为绝对路径")
	}
	return filepath.Clean(home), nil
}

func verifyHomeDir(home string) (string, error) {
	clean, err := cleanAbsHome(home)
	if err != nil {
		return "", err
	}
	info, err := os.Lstat(clean)
	if err != nil {
		return "", fmt.Errorf("配置目录无效 · %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("配置目录不能为符号链接")
	}
	realHome, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", fmt.Errorf("配置目录无效 · %w", err)
	}
	return realHome, nil
}

func inspectSafeSubdir(home, realHome, subdir, escapeMsg string) (string, bool, error) {
	cur := home
	for _, seg := range strings.Split(filepath.ToSlash(subdir), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", false, errors.New(escapeMsg)
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, errors.New(escapeMsg)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", false, errors.New(escapeMsg)
		}
	}
	realDir, err := filepath.EvalSymlinks(cur)
	if err != nil || realDir != filepath.Join(realHome, subdir) {
		return "", false, errors.New(escapeMsg)
	}
	return cur, true, nil
}

func ensureSafeSubdir(home, realHome, subdir, escapeMsg string) (string, error) {
	cur := home
	for _, seg := range strings.Split(filepath.ToSlash(subdir), "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New(escapeMsg)
		}
		cur = filepath.Join(cur, seg)
		info, err := os.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := os.Mkdir(cur, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return "", fmt.Errorf("无法创建作业缓存目录 · %w", mkErr)
			}
			info, err = os.Lstat(cur)
		}
		if err != nil {
			return "", errors.New(escapeMsg)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return "", errors.New(escapeMsg)
		}
	}
	realDir, err := filepath.EvalSymlinks(cur)
	if err != nil || realDir != filepath.Join(realHome, subdir) {
		return "", errors.New(escapeMsg)
	}
	return cur, nil
}

// writeCacheAtomic verifies every directory component under home is a real
// directory (never a symlink), ensures target is not a symlink, writes to a
// private temp file, fsyncs, and atomically renames into place.
func writeCacheAtomic(home, subdir, filename string, data []byte) error {
	const escapeMsg = "作业缓存路径越界或为符号链接"
	if filename == "" || filename == "." || filename == ".." || strings.ContainsAny(filename, "/\\\x00") {
		return errors.New(escapeMsg)
	}
	realHome, err := verifyHomeDir(home)
	if err != nil {
		return err
	}
	dir, err := ensureSafeSubdir(home, realHome, subdir, escapeMsg)
	if err != nil {
		return err
	}
	target := filepath.Join(dir, filename)
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New(escapeMsg)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("无法检查作业缓存 · %w", err)
	}

	tmp, err := os.CreateTemp(dir, ".copilot-*.tmp")
	if err != nil {
		return fmt.Errorf("无法写入作业缓存 · %w", err)
	}
	tmpName := tmp.Name()
	success := false
	defer func() {
		if !success {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("无法写入作业缓存 · %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("无法落盘作业缓存 · %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("无法关闭作业缓存 · %w", err)
	}

	// Re-verify directory and target immediately before atomic rename.
	if realDir, err := filepath.EvalSymlinks(dir); err != nil || realDir != filepath.Join(realHome, subdir) {
		return errors.New(escapeMsg)
	}
	if info, err := os.Lstat(target); err == nil {
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			return errors.New(escapeMsg)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return errors.New(escapeMsg)
	}
	if err := os.Rename(tmpName, target); err != nil {
		return fmt.Errorf("无法更新作业缓存 · %w", err)
	}
	success = true
	return nil
}

// writeLocalCopy stores a validated copilot JSON document under
// home/copilot/local/<sha256>.json and returns its local://<sha256> URI.
func writeLocalCopy(home string, compact []byte) (string, error) {
	sum := sha256.Sum256(compact)
	key := hex.EncodeToString(sum[:])
	subdir := filepath.Join("copilot", "local")
	filename := key + ".json"

	existing, state, err := readCacheBytes(home, subdir, filename, "本地作业路径越界或为符号链接")
	if state == cacheUnsafe {
		return "", err
	}
	if state == cacheValid && bytes.Equal(existing, compact) {
		return "local://" + key, nil
	}
	if err := writeCacheAtomic(home, subdir, filename, compact); err != nil {
		return "", err
	}
	return "local://" + key, nil
}

func parseExactInt64(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s[0] == '"' || strings.ContainsAny(s, ".eE+") {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

func parseExactUint32(raw json.RawMessage) (uint32, bool) {
	s := strings.TrimSpace(string(raw))
	if !allDigits(s) {
		return 0, false
	}
	n, err := strconv.ParseUint(s, 10, 32)
	return uint32(n), err == nil && n > 0
}

func formatSetInfo(name, description string) string {
	parts := make([]string, 0, 2)
	for _, s := range []string{name, description} {
		if t := sanitizeLogText(s, 240); t != "" {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, " · ")
}

func sanitizeLogText(s string, maxRunes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' {
			b.WriteByte(' ')
		} else if !unicode.IsControl(r) {
			b.WriteRune(r)
		}
	}
	return clipRunes(strings.TrimSpace(b.String()), maxRunes)
}

func clipRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	var b strings.Builder
	count := 0
	for _, r := range s {
		if count >= maxRunes {
			b.WriteRune('…')
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}
