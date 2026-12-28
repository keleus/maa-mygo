// Package copilot resolves local Copilot, ParadoxCopilot and SSSCopilot task
// parameters into MaaCore-ready absolute paths without network access or
// mutating caller inputs.
package copilot

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

const (
	limit        = 200
	maxFileBytes = 8 << 20
	maxMetaBytes = 32 << 20
)

var (
	cp437High  = []rune("ÇüéâäàåçêëèïîìÄÅÉæÆôöòûùÿÖÜ¢£¥₧ƒáíóúñÑªº¿⌐¬½¼¡«»░▒▓│┤╡╢╖╕╣║╗╝╜╛┐└┴┬├─┼╞╟╚╔╩╦╠═╬╧╨╤╥╙╘╒╓╫╪┘┌█▄▌▐▀αßΓπΣσµτΦΘΩδ∞φε∩≡±≥≤⌠⌡÷≈°∙·√ⁿ²■\u00a0")
	shareHosts = []string{"zoot.plus", "prts.plus", "www.zoot.plus", "www.prts.plus"}
	routeKinds = map[string]int{"operation": 1, "copilot": 1, "operation-set": 2, "set": 2}
	queryKinds = map[string]int{"operationid": 1, "copilotid": 1, "operation": 1, "operationsetid": 2, "setid": 2, "operation-set": 2}
	kindLabels = map[string][2]string{"Copilot": {"普通作业", "自动战斗"}, "ParadoxCopilot": {"悖论模拟", "悖论模拟"}, "SSSCopilot": {"保全派驻", "保全派驻"}}
)

type stageEntry struct{ id, code string }

type copilotDoc struct {
	StageName  string          `json:"stage_name"`
	Type       json.RawMessage `json:"type"`
	Difficulty json.RawMessage `json:"difficulty"`
	Opers      json.RawMessage `json:"opers"`
	Groups     json.RawMessage `json:"groups"`
	Actions    json.RawMessage `json:"actions"`
	Equipment  json.RawMessage `json:"equipment"`
	ToolMen    json.RawMessage `json:"tool_men"`
	Stages     json.RawMessage `json:"stages"`
}

type resolvedRow struct {
	filePath, kind, nav string
	isRaid, hasID       bool
	id                  int32
}

// Resolve validates and expands local copilot files, cached URIs and roster
// paths for Copilot, ParadoxCopilot and SSSCopilot tasks without mutating params.
func Resolve(home string, layers []string, profileID, kind string, params map[string]any) (map[string]any, error) {
	out := maps.Clone(params)
	if out == nil {
		out = map[string]any{}
	}
	if _, ok := kindLabels[kind]; !ok {
		return out, nil
	}
	if home == "" || !filepath.IsAbs(home) {
		return nil, errors.New("配置目录必须为绝对路径")
	}
	home = filepath.Clean(home)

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

	stageMap := loadOverview(layers)
	multi := isList || len(inputs) > 1
	rows := make([]resolvedRow, 0, len(inputs))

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
		ck, cid, err := parseCode(rawSrc)
		if err != nil {
			return nil, err
		}
		sources := []string{strings.TrimSpace(rawSrc)}
		if ck == 1 {
			sources = []string{fmt.Sprintf("maa://%d", cid)}
		} else if ck == 2 {
			if kind == "SSSCopilot" {
				return nil, errors.New("保全派驻仅支持单个作业")
			}
			multi = true
			if sources, err = expandSet(home, cid); err != nil {
				return nil, err
			}
		}
		if len(rows)+len(sources) > limit {
			return nil, fmt.Errorf("展开作业集后超过 %d 项", limit)
		}

		var nav string
		var explicitID int32
		var hasID, explicitRaid, hasRaid bool
		if row != nil {
			if nv, ok := row["nav_name_override"]; ok {
				s, ok := nv.(string)
				if !ok {
					return nil, errors.New("导航关卡应为文本")
				}
				if nav = strings.TrimSpace(s); utf8.RuneCountInString(nav) > 96 || strings.IndexFunc(nav, unicode.IsControl) >= 0 || strings.ContainsAny(nav, ":',.()|[]?，。【】｛｝；：") {
					return nil, errors.New("导航关卡名请填地图上的关卡编号，如 EX-1，或留空自动识别")
				}
			}
			if iv, ok := row["id"]; ok && iv != nil {
				explicitID, hasID = asInt32(iv)
			}
			explicitRaid, hasRaid = row["is_raid"].(bool)
		}

		for _, src := range sources {
			filePath, doc, err := loadCopilot(home, layers, src)
			if err != nil {
				return nil, err
			}
			entryKind, stage := classifyStage(stageMap, doc)
			if multi && entryKind == "SSSCopilot" {
				return nil, fmt.Errorf("「%s」为保全派驻，请作为单个作业导入", stage)
			}
			if entryKind != kind {
				lbl := kindLabels[entryKind]
				return nil, fmt.Errorf("「%s」是%s，请使用「%s」任务", stage, lbl[0], lbl[1])
			}
			modes := []bool{false}
			if multi && entryKind == "Copilot" {
				if hasRaid {
					modes = []bool{explicitRaid}
				} else if d := string(bytes.TrimSpace(doc.Difficulty)); d == "3" {
					modes = []bool{false, true}
				} else if d == "2" {
					modes = []bool{true}
				}
			}
			if len(rows)+len(modes) > limit {
				return nil, fmt.Errorf("展开普通和突袭后超过 %d 项", limit)
			}
			for _, raid := range modes {
				rows = append(rows, resolvedRow{filePath, entryKind, nav, raid, hasID, explicitID})
			}
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("请至少勾选一份作业")
	}

	if !multi {
		out["filename"] = rows[0].filePath
	} else {
		entries := make([]any, 0, len(rows))
		for _, r := range rows {
			id := len(entries)
			if r.hasID {
				id = int(r.id)
			} else if r.kind == "ParadoxCopilot" {
				id = -1
			}
			item := map[string]any{"filename": r.filePath, "id": id}
			if r.kind == "Copilot" {
				item["is_raid"] = r.isRaid
				if r.nav != "" {
					item["nav_name_override"] = r.nav
				}
			}
			entries = append(entries, item)
		}
		delete(out, "filename")
		delete(out, "loop_times")
		out[listKey] = entries
	}
	if kind == "Copilot" {
		if err := resolveRoster(home, profileID, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func resolveRoster(home, profileID string, out map[string]any) error {
	if out["formation"] != true || out["assist_operbox"] != true {
		delete(out, "operbox_data_path")
		return nil
	}
	if profileID == "" || profileID == "." || profileID == ".." || strings.ContainsAny(profileID, "/\\\x00") || !utf8.ValidString(profileID) {
		return errors.New("配置 ID 无效")
	}
	name, missing := "OperBox.json", "请先运行干员识别，再使用干员名册预检"
	if out["use_imported_roster"] == true {
		name, missing = "OperBoxData.json", "请先为当前配置导入 Windows 干员名册，或切换至本机识别"
	}
	sub := filepath.Join("results", profileID)
	p := filepath.Join(home, sub, name)
	f, err := openVerified(p, home, sub, maxFileBytes, missing, "干员名册路径越界或为符号链接")
	if err != nil {
		return err
	}
	f.Close()
	out["operbox_data_path"] = p
	return nil
}

func parseCode(input string) (int, uint32, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return 0, 0, errors.New("请粘贴作业码或选择作业文件")
	}
	if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
		return 0, 0, errors.New("作业路径无效")
	}
	if s[0] == '{' || s[0] == '/' || strings.HasPrefix(s, "builtin://") || strings.HasPrefix(s, "local://") {
		return 0, 0, nil
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") {
		u, err := url.Parse(lower)
		if err != nil || u.Host == "" {
			return 0, 0, errors.New("作业站链接格式有误")
		}
		if !slices.Contains(shareHosts, u.Hostname()) {
			return 0, 0, errors.New("只支持作业站分享链接、作业码或本地 JSON")
		}
		route := u.Path
		if strings.HasPrefix(u.Fragment, "/") {
			route = u.Fragment
		}
		route, _, _ = strings.Cut(route, "?")
		if k, id, ok := strings.Cut(strings.Trim(route, "/"), "/"); ok {
			if ck := routeKinds[k]; ck != 0 {
				n, err := parsePosU32(id)
				return ck, n, err
			}
		}
		for pair := range strings.SplitSeq(u.RawQuery, "&") {
			k, v, _ := strings.Cut(pair, "=")
			if dk, e := url.QueryUnescape(k); e == nil {
				k = dk
			}
			if dv, e := url.QueryUnescape(v); e == nil {
				v = dv
			}
			if ck := queryKinds[k]; ck != 0 {
				n, err := parsePosU32(v)
				return ck, n, err
			}
		}
		return 0, 0, errors.New("请在作业站复制单份作业码或作业集码")
	}
	prefixed, rest := false, lower
	if r, ok := strings.CutPrefix(lower, "maa://"); ok {
		prefixed, rest = true, r
	} else if r, ok := strings.CutPrefix(lower, "prts://"); ok {
		prefixed, rest = true, r
	}
	ck, id := 1, rest
	if r, ok := strings.CutPrefix(rest, "s"); ok {
		ck, id = 2, strings.TrimPrefix(r, "/")
	}
	if !prefixed && !allDigits(id) {
		return 0, 0, nil
	}
	n, err := parsePosU32(id)
	return ck, n, err
}

func expandSet(home string, id uint32) ([]string, error) {
	p := filepath.Join(home, "copilot", fmt.Sprintf("s%d.json", id))
	raw, err := readFile(p, home, "copilot", maxFileBytes, fmt.Sprintf("作业集 s%d 未在本地缓存，离线模式不联网下载", id), "作业集缓存路径越界或为符号链接")
	if err != nil {
		return nil, err
	}
	raw = trimJSON(raw)
	var items []json.RawMessage
	if isJSON(raw, '[') {
		err = strictUnmarshal(raw, &items)
	} else {
		var obj struct {
			IDs json.RawMessage `json:"copilot_ids"`
		}
		if err = strictUnmarshal(raw, &obj); err != nil || !isJSON(obj.IDs, '[') || strictUnmarshal(obj.IDs, &items) != nil {
			err = errors.New("bad")
		}
	}
	if err != nil {
		return nil, fmt.Errorf("作业集 s%d 格式有误", id)
	}
	if len(items) == 0 || len(items) > limit {
		return nil, fmt.Errorf("作业集为空或超过 %d 项", limit)
	}
	out := make([]string, 0, len(items))
	for _, elem := range items {
		tok := strings.TrimSpace(string(elem))
		if strings.HasPrefix(tok, `"`) && json.Unmarshal(elem, &tok) != nil {
			return nil, fmt.Errorf("作业集 s%d 含无效编号", id)
		}
		n, err := parsePosU32(tok)
		if err != nil {
			return nil, fmt.Errorf("作业集 s%d · %w", id, err)
		}
		out = append(out, fmt.Sprintf("maa://%d", n))
	}
	return out, nil
}

func loadCopilot(home string, layers []string, source string) (string, copilotDoc, error) {
	var p, root, subdir, missing, escape string
	switch {
	case strings.HasPrefix(source, "{"):
		return "", copilotDoc{}, errors.New("离线只读模式不支持内联作业 JSON，请先保存为本地文件")
	case strings.HasPrefix(source, "builtin://"):
		var err error
		if p, root, err = builtinPath(layers, source[10:]); err != nil {
			return "", copilotDoc{}, err
		}
		subdir, missing, escape = filepath.Join("resource", "copilot"), "当前资源中找不到该内置作业，请重新选择或同步资源", "内置作业路径越界"
	case strings.HasPrefix(source, "local://"):
		key := source[8:]
		if len(key) != 64 || strings.IndexFunc(key, func(r rune) bool {
			return !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F'))
		}) >= 0 {
			return "", copilotDoc{}, errors.New("本地作业标识无效")
		}
		subdir = filepath.Join("copilot", "local")
		p, root, missing, escape = filepath.Join(home, subdir, key+".json"), home, "找不到本地作业缓存", "本地作业路径越界或为符号链接"
	case strings.HasPrefix(source, "maa://"):
		cid, err := parsePosU32(source[6:])
		if err != nil {
			return "", copilotDoc{}, err
		}
		subdir, root = "copilot", home
		p, missing, escape = filepath.Join(home, subdir, fmt.Sprintf("%d.json", cid)), fmt.Sprintf("作业 %d 未在本地缓存，离线模式不联网下载", cid), "作业缓存路径越界或为符号链接"
	case strings.Contains(source, "://") && !filepath.IsAbs(source):
		return "", copilotDoc{}, errors.New("不支持的作业地址")
	case !filepath.IsAbs(source):
		return "", copilotDoc{}, errors.New("作业文件路径必须为绝对路径")
	default:
		p, missing = filepath.Clean(source), fmt.Sprintf("找不到作业文件 · %s", filepath.Clean(source))
	}
	raw, err := readFile(p, root, subdir, maxFileBytes, missing, escape)
	if err != nil {
		return "", copilotDoc{}, err
	}
	raw = trimJSON(raw)
	var doc copilotDoc
	if !isJSON(raw, '{') || strictUnmarshal(raw, &doc) != nil {
		return "", copilotDoc{}, errors.New("作业 JSON 格式有误")
	}
	return p, doc, checkCopilot(doc)
}

func builtinPath(layers []string, name string) (string, string, error) {
	key := builtinKey(name)
	if key == "" || strings.HasPrefix(key, "/") || strings.ContainsAny(key, "\\\x00") || !utf8.ValidString(key) || !strings.EqualFold(filepath.Ext(key), ".json") {
		return "", "", errors.New("内置作业路径无效")
	}
	for seg := range strings.SplitSeq(key, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", "", errors.New("内置作业路径无效")
		}
	}
	cands := []string{key}
	if strings.IndexFunc(key, func(r rune) bool { return r >= 128 }) >= 0 {
		var b strings.Builder
		for i := range len(key) {
			if key[i] < 128 {
				b.WriteByte(key[i])
			} else {
				b.WriteRune(cp437High[key[i]-128])
			}
		}
		cands = append(cands, b.String())
	}
	sub := filepath.Join("resource", "copilot")
	for _, layer := range slices.Backward(layers) {
		if layer == "" || !filepath.IsAbs(layer) {
			continue
		}
		for _, cand := range cands {
			p := filepath.Join(layer, sub, filepath.FromSlash(cand))
			info, err := os.Lstat(p)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return "", "", fmt.Errorf("无法读取内置作业 · %w", err)
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return "", "", errors.New("内置作业路径越界")
			}
			if info.Mode().IsRegular() {
				return p, layer, nil
			}
		}
	}
	return "", "", errors.New("当前资源中找不到该内置作业，请重新选择或同步资源")
}

func builtinKey(name string) string {
	if strings.IndexFunc(name, func(r rune) bool { return r >= 128 }) < 0 {
		return name
	}
	buf := make([]byte, 0, len(name))
	for _, r := range name {
		if r < 128 {
			buf = append(buf, byte(r))
		} else if idx := slices.Index(cp437High, r); idx >= 0 {
			buf = append(buf, byte(128+idx))
		} else {
			return name
		}
	}
	if utf8.Valid(buf) {
		return string(buf)
	}
	return name
}

func checkCopilot(doc copilotDoc) error {
	if strings.TrimSpace(doc.StageName) == "" {
		return errors.New("作业缺少关卡名 stage_name")
	}
	if nonNull(doc.Opers) && !validOpsJSON(doc.Opers) {
		return errors.New("作业干员列表格式有误，请检查姓名")
	}
	if nonNull(doc.Groups) {
		var groups []struct {
			Name  string          `json:"name"`
			Opers json.RawMessage `json:"opers"`
		}
		if !isJSON(doc.Groups, '[') || json.Unmarshal(doc.Groups, &groups) != nil {
			return errors.New("作业的替代组需要组名和可选干员")
		}
		for _, g := range groups {
			if strings.TrimSpace(g.Name) == "" || !validOpsJSON(g.Opers) || bytes.Equal(bytes.TrimSpace(g.Opers), []byte("[]")) {
				return errors.New("作业的替代组需要组名和可选干员")
			}
		}
	}
	if !isSSSDoc(doc) {
		if !validActionsJSON(doc.Actions) {
			return errors.New("作业缺少有效的操作列表 actions")
		}
		return nil
	}
	if nonNull(doc.Equipment) {
		var eq []string
		if !isJSON(doc.Equipment, '[') || json.Unmarshal(doc.Equipment, &eq) != nil || slices.ContainsFunc(eq, func(s string) bool { return !slices.Contains([]string{"A", "B", "a", "b"}, s) }) {
			return errors.New("保全战术装备应为 A 或 B")
		}
	}
	var stages []struct {
		StageName      string          `json:"stage_name"`
		DrawAsPossible *bool           `json:"draw_as_possible"`
		Actions        json.RawMessage `json:"actions"`
		Strategies     json.RawMessage `json:"strategies"`
	}
	if !validCountsJSON(doc.ToolMen) || !isJSON(doc.Stages, '[') || json.Unmarshal(doc.Stages, &stages) != nil || len(stages) == 0 {
		return errors.New("保全作业缺少职业人数、关卡或部署策略")
	}
	for _, st := range stages {
		var strats []struct {
			ToolMen  json.RawMessage `json:"tool_men"`
			Location []*int32        `json:"location"`
		}
		if strings.TrimSpace(st.StageName) == "" || st.DrawAsPossible == nil || !validActionsJSON(st.Actions) || !isJSON(st.Strategies, '[') || json.Unmarshal(st.Strategies, &strats) != nil {
			return errors.New("保全作业缺少职业人数、关卡或部署策略")
		}
		for _, s := range strats {
			if !validCountsJSON(s.ToolMen) || len(s.Location) != 2 || s.Location[0] == nil || s.Location[1] == nil {
				return errors.New("保全作业缺少职业人数、关卡或部署策略")
			}
		}
	}
	return nil
}

func loadOverview(layers []string) map[string]stageEntry {
	sub := filepath.Join("resource", "Arknights-Tile-Pos")
	for _, layer := range slices.Backward(layers) {
		if layer == "" || !filepath.IsAbs(layer) {
			continue
		}
		raw, err := readFile(filepath.Join(layer, sub, "overview.json"), layer, sub, maxMetaBytes, "", "")
		if err != nil {
			continue
		}
		var doc map[string]struct{ StageID, Code, LevelID, Name string }
		if json.Unmarshal(trimJSON(raw), &doc) != nil {
			continue
		}
		index := make(map[string]stageEntry, len(doc)*2)
		for _, m := range doc {
			if id, code := strings.TrimSpace(m.StageID), strings.TrimSpace(m.Code); id != "" && code != "" {
				for _, k := range []string{id, code, strings.TrimSpace(m.LevelID), strings.TrimSpace(m.Name)} {
					if _, exists := index[k]; k != "" && !exists {
						index[k] = stageEntry{id, code}
					}
				}
			}
		}
		return index
	}
	return nil
}

func classifyStage(stageMap map[string]stageEntry, doc copilotDoc) (string, string) {
	stage := strings.TrimSpace(doc.StageName)
	id, code := stage, stage
	if e, ok := stageMap[stage]; ok {
		id, code = e.id, e.code
	}
	if isSSSDoc(doc) {
		return "SSSCopilot", stage
	}
	if strings.HasPrefix(id, "mem_") || strings.HasPrefix(stage, "obt/memory/") {
		return "ParadoxCopilot", code
	}
	return "Copilot", code
}

func openVerified(path, root, subdir string, maxBytes int64, missingMsg, escapeMsg string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errors.New(missingMsg)
		}
		if errors.Is(err, syscall.ELOOP) {
			if escapeMsg != "" {
				return nil, errors.New(escapeMsg)
			}
			return nil, errors.New("作业文件不能为符号链接")
		}
		return nil, fmt.Errorf("无法读取作业文件 · %w", err)
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		f.Close()
		return nil, errors.New("请选择不超过 8 MB 的作业 JSON 文件")
	}
	if root != "" {
		realRoot, err1 := filepath.EvalSymlinks(root)
		realFile, err2 := filepath.EvalSymlinks(path)
		rel, err3 := filepath.Rel(filepath.Join(realRoot, subdir), realFile)
		if err1 != nil || err2 != nil || err3 != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			f.Close()
			return nil, errors.New(escapeMsg)
		}
	}
	return f, nil
}

func readFile(path, root, subdir string, maxBytes int64, missingMsg, escapeMsg string) ([]byte, error) {
	f, err := openVerified(path, root, subdir, maxBytes, missingMsg, escapeMsg)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("无法读取作业文件 · %w", err)
	}
	if int64(len(buf)) > maxBytes {
		return nil, errors.New("作业超过 8 MB")
	}
	return buf, nil
}

func trimJSON(b []byte) []byte { return bytes.TrimSpace(bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})) }
func nonNull(b []byte) bool {
	t := bytes.TrimSpace(b)
	return len(t) > 0 && !bytes.Equal(t, []byte("null"))
}
func isJSON(b []byte, c byte) bool { t := bytes.TrimSpace(b); return len(t) > 0 && t[0] == c }
func isSSSDoc(d copilotDoc) bool {
	return bytes.Equal(bytes.TrimSpace(d.Type), []byte(`"SSS"`)) || isJSON(d.Stages, '[')
}
func allDigits(s string) bool {
	return s != "" && strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

func strictUnmarshal(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func validOpsJSON(raw json.RawMessage) bool {
	var ops []struct {
		Name string `json:"name"`
	}
	return isJSON(raw, '[') && json.Unmarshal(raw, &ops) == nil && !slices.ContainsFunc(ops, func(o struct {
		Name string `json:"name"`
	}) bool {
		return strings.TrimSpace(o.Name) == ""
	})
}

func validActionsJSON(raw json.RawMessage) bool {
	var actions []map[string]any
	return isJSON(raw, '[') && json.Unmarshal(raw, &actions) == nil && !slices.ContainsFunc(actions, func(m map[string]any) bool { return m == nil })
}

func validCountsJSON(raw json.RawMessage) bool {
	var counts map[string]*int32
	if !isJSON(raw, '{') || json.Unmarshal(raw, &counts) != nil {
		return false
	}
	for _, v := range counts {
		if v == nil || *v < 0 {
			return false
		}
	}
	return true
}

func parsePosU32(s string) (uint32, error) {
	n, err := strconv.ParseUint(s, 10, 32)
	if !allDigits(s) || err != nil || n == 0 {
		return 0, errors.New("作业编号应为正整数")
	}
	return uint32(n), nil
}

func asSlice(v any) ([]any, bool) {
	switch s := v.(type) {
	case []any:
		return s, true
	case []string:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, true
	case []map[string]any:
		out := make([]any, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out, true
	}
	return nil, false
}

func asInt32(v any) (int32, bool) {
	var n int64
	switch x := v.(type) {
	case json.Number:
		i, err := strconv.ParseInt(string(x), 10, 64)
		if err != nil {
			return 0, false
		}
		n = i
	case int:
		n = int64(x)
	case int32:
		n = int64(x)
	case int64:
		n = x
	case uint32:
		n = int64(x)
	case float64:
		if math.IsNaN(x) || math.IsInf(x, 0) || math.Trunc(x) != x || x < math.MinInt32 || x > math.MaxInt32 {
			return 0, false
		}
		n = int64(x)
	default:
		return 0, false
	}
	return int32(n), n >= math.MinInt32 && n <= math.MaxInt32
}
