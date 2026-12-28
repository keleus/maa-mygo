package copilot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/catalog"
	"github.com/keleus/maa-mygo/internal/model"
)

// SelectionWarning returns a user-facing Chinese message when book's current
// selection cannot be compiled into a runnable task, or "" when compatible.
func SelectionWarning(book model.Book) string {
	if book.Multi {
		for _, r := range book.Items {
			if r.Checked && entryNeedsDownload(r) {
				return "勾选的作业中有未下载的编号，请先点「补齐作业」确认关卡与类型"
			}
		}
		if len(book.Items) == 0 {
			return ""
		}
		var first *model.Entry
		for i := range book.Items {
			r := &book.Items[i]
			if !r.Checked {
				continue
			}
			if first == nil {
				first = r
				continue
			}
			if r.Kind == "Sss" || first.Kind == "Sss" {
				return "保全派驻一次只能运行一份，请在预览中点「仅勾选这份」"
			}
			if r.Kind != first.Kind {
				return "普通作业和悖论模拟不能混跑，请只勾选同一类型"
			}
		}
		if first == nil {
			return "请至少勾选一份作业"
		}
		return ""
	}
	if book.Single != nil && entryNeedsDownload(*book.Single) {
		return "请先下载这份作业确认关卡与类型"
	}
	return ""
}

// Task compiles a configured Copilot workspace Book into a runnable Copilot,
// ParadoxCopilot or SSSCopilot model.Task ready for catalog.Validate and
// copilot.Resolve. Caller inputs are never mutated.
func Task(book model.Book) (model.Task, error) {
	if err := validateBook(book); err != nil {
		return model.Task{}, err
	}
	if issue := SelectionWarning(book); issue != "" {
		return model.Task{}, errors.New(issue)
	}

	kind, err := activeBookKind(book)
	if err != nil {
		return model.Task{}, err
	}
	taskKind, ok := bookTaskKind(kind)
	if !ok {
		return model.Task{}, errors.New("作业类型有误")
	}

	task := model.NewTask(taskKind)
	options := configureBookOptions(book)

	switch kind {
	case "Normal":
		task.Params = options
		if book.SkipAdditional {
			delete(task.Params, "user_additional")
		}
		if book.Multi {
			delete(task.Params, "loop_times")
		} else {
			task.Params["use_sanity_potion"] = false
		}
	case "Sss":
		task.Params = map[string]any{
			"loop_times": options["loop_times"],
		}
	case "Paradox":
		task.Params = map[string]any{}
	}

	if book.Multi && kind != "Sss" {
		listKey := "copilot_list"
		if kind == "Paradox" {
			listKey = "list"
		}
		list := make([]any, 0, len(book.Items))
		for i, row := range book.Items {
			if !row.Checked {
				continue
			}
			item := map[string]any{
				"filename": row.Filename,
				"id":       i,
			}
			if kind == "Normal" {
				item["is_raid"] = row.IsRaid
				if row.NavNameOverride != "" {
					item["nav_name_override"] = row.NavNameOverride
				}
			}
			list = append(list, item)
		}
		if len(list) == 0 {
			return model.Task{}, errors.New("请至少勾选一份作业")
		}
		task.Params[listKey] = list
	} else {
		var selected *model.Entry
		if book.Multi {
			for i := range book.Items {
				if book.Items[i].Checked {
					selected = &book.Items[i]
					break
				}
			}
		} else {
			selected = book.Single
		}
		if selected == nil {
			return model.Task{}, errors.New("请先导入作业")
		}
		task.Params["filename"] = selected.Filename
	}

	if err := catalog.Validate(task.Kind, task.Params); err != nil {
		return model.Task{}, err
	}
	return task, nil
}

// Inspect loads a local file, inline JSON, builtin:// path, local:// cache,
// operation code/link, or operation set code/link and returns candidate
// model.Entry items ready to be added to a Book.
//
// Contract (不重复、不静默加选):
//   - Entries are deduplicated by (Filename, IsRaid) while preserving
//     first-seen order, so duplicate IDs in a set or input list never create
//     repeated Book rows.
//   - Every returned Entry has Checked == false so inspecting or appending
//     candidate entries never silently enables unconfirmed or kind-conflicting
//     operations in a multi-operation Book. In single mode (Book.Multi == false),
//     Task uses Book.Single regardless of Checked; in multi mode, the caller or
//     user explicitly sets Checked = true on the desired compatible entries.
//   - Local JSON files and pasted JSON documents are validated and atomically
//     copied into home/copilot/local/<sha256>.json (returning local://<sha256>),
//     builtin entries return normalized UTF-8 builtin://<key>, and remote
//     codes/sets cache under home/copilot/ and return maa://<id>.
//   - In test mode, no network request is performed and only existing caches
//     are read.
func Inspect(ctx context.Context, home string, layers []string, source string) ([]model.Entry, error) {
	return defaultClient().Inspect(ctx, home, layers, source)
}

// Inspect runs Inspect using the receiver's client settings.
func (c *Client) Inspect(ctx context.Context, home string, layers []string, source string) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cleanHome, err := cleanAbsHome(home)
	if err != nil {
		return nil, err
	}
	inputs, err := parseInspectInputs(source)
	if err != nil {
		return nil, err
	}

	stageMap := loadOverview(layers)
	chars := loadCharacters(layers)
	s := newSession(c)

	multi := len(inputs) > 1
	type entryKey struct {
		filename string
		isRaid   bool
	}
	seen := make(map[entryKey]bool, len(inputs))
	entries := make([]model.Entry, 0, len(inputs))

	type loadedOp struct {
		filename string
		raw      []byte
		doc      copilotDoc
	}
	remoteCache := make(map[uint32]loadedOp)

	addEntry := func(filename string, raw []byte, doc copilotDoc, expandDifficulty bool) error {
		base := describeDoc(stageMap, chars, filename, raw, doc)
		modes := []bool{false}
		if expandDifficulty && base.Kind == "Normal" {
			modes = difficultyModes(doc.Difficulty)
		}
		for _, raid := range modes {
			k := entryKey{filename: base.Filename, isRaid: raid}
			if seen[k] {
				continue
			}
			if len(entries) >= limit {
				return fmt.Errorf("作业列表不能超过 %d 项", limit)
			}
			seen[k] = true
			e := base
			e.IsRaid = raid
			e.Checked = false
			entries = append(entries, e)
		}
		return nil
	}

	for _, src := range inputs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if strings.HasPrefix(src, "{") {
			compact, doc, err := validateCopilotBytes([]byte(src), maxFileBytes)
			if err != nil {
				return nil, err
			}
			localURI, err := writeLocalCopy(cleanHome, compact)
			if err != nil {
				return nil, err
			}
			if err := addEntry(localURI, compact, doc, multi); err != nil {
				return nil, err
			}
			continue
		}

		ck, cid, err := parseCode(src)
		if err != nil {
			return nil, err
		}
		switch ck {
		case 2:
			multi = true
			ids, _, err := s.ensureSet(ctx, cleanHome, cid, nil)
			if err != nil {
				return nil, err
			}
			for _, mid := range ids {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				op, ok := remoteCache[mid]
				if !ok {
					raw, doc, err := s.ensureCopilot(ctx, cleanHome, mid, nil)
					if err != nil {
						return nil, err
					}
					op = loadedOp{
						filename: fmt.Sprintf("maa://%d", mid),
						raw:      raw,
						doc:      doc,
					}
					remoteCache[mid] = op
				}
				if err := addEntry(op.filename, op.raw, op.doc, true); err != nil {
					return nil, err
				}
			}
		case 1:
			op, ok := remoteCache[cid]
			if !ok {
				raw, doc, err := s.ensureCopilot(ctx, cleanHome, cid, nil)
				if err != nil {
					return nil, err
				}
				op = loadedOp{
					filename: fmt.Sprintf("maa://%d", cid),
					raw:      raw,
					doc:      doc,
				}
				remoteCache[cid] = op
			}
			if err := addEntry(op.filename, op.raw, op.doc, multi); err != nil {
				return nil, err
			}
		default:
			filename, raw, doc, err := loadLocalOrBuiltin(cleanHome, layers, src)
			if err != nil {
				return nil, err
			}
			if err := addEntry(filename, raw, doc, multi); err != nil {
				return nil, err
			}
		}
	}

	if len(entries) == 0 {
		return nil, errors.New("没有可导入的作业")
	}
	return entries, nil
}

func loadLocalOrBuiltin(home string, layers []string, source string) (string, []byte, copilotDoc, error) {
	switch {
	case strings.HasPrefix(source, "builtin://"):
		name := source[10:]
		p, root, err := builtinPath(layers, name)
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		raw, err := readFile(p, root, filepath.Join("resource", "copilot"), maxFileBytes,
			"当前资源中找不到该内置作业，请重新选择或同步资源", "内置作业路径越界")
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		compact, doc, err := validateCopilotBytes(raw, maxFileBytes)
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		return "builtin://" + builtinKey(name), compact, doc, nil

	case strings.HasPrefix(source, "local://"):
		key := source[8:]
		if len(key) != 64 || strings.IndexFunc(key, func(r rune) bool {
			return !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F'))
		}) >= 0 {
			return "", nil, copilotDoc{}, errors.New("本地作业标识无效")
		}
		subdir := filepath.Join("copilot", "local")
		p := filepath.Join(home, subdir, key+".json")
		raw, err := readFile(p, home, subdir, maxFileBytes, "找不到本地作业缓存", "本地作业路径越界或为符号链接")
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		compact, doc, err := validateCopilotBytes(raw, maxFileBytes)
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		return source, compact, doc, nil

	case strings.Contains(source, "://") && !filepath.IsAbs(source):
		return "", nil, copilotDoc{}, errors.New("不支持的作业地址")

	case !filepath.IsAbs(source):
		return "", nil, copilotDoc{}, errors.New("作业文件路径必须为绝对路径")

	default:
		cleanPath := filepath.Clean(source)
		raw, err := readFile(cleanPath, "", "", maxFileBytes,
			fmt.Sprintf("找不到作业文件 · %s", cleanPath), "作业文件不能为符号链接")
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		compact, doc, err := validateCopilotBytes(raw, maxFileBytes)
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		localURI, err := writeLocalCopy(home, compact)
		if err != nil {
			return "", nil, copilotDoc{}, err
		}
		return localURI, compact, doc, nil
	}
}

func parseInspectInputs(text string) ([]string, error) {
	if len(text) > maxFileBytes {
		return nil, errors.New("作业内容超过 8 MB")
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return nil, errors.New("作业路径无效")
	}
	s := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "\ufeff"))
	if s == "" {
		return nil, errors.New("请粘贴作业码或选择作业文件")
	}
	if strings.HasPrefix(s, "{") {
		return []string{s}, nil
	}
	out := make([]string, 0, 4)
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") ||
			strings.HasPrefix(line, "builtin://") ||
			strings.HasPrefix(line, "local://") ||
			(!strings.Contains(line, "://") && strings.HasSuffix(strings.ToLower(line), ".json")) {
			out = append(out, line)
			if len(out) > limit {
				return nil, fmt.Errorf("作业列表不能超过 %d 项", limit)
			}
			continue
		}
		words := strings.FieldsFunc(line, func(r rune) bool {
			return unicode.IsSpace(r) || strings.ContainsRune("，,；;、", r)
		})
		for _, word := range words {
			ck, cid, err := parseCode(word)
			if err != nil {
				return nil, err
			}
			if ck == 0 {
				return nil, fmt.Errorf("无法识别「%s」，请复制完整的作业码", clipRunes(word, 42))
			}
			if ck == 2 {
				out = append(out, fmt.Sprintf("maa://s%d", cid))
			} else {
				out = append(out, fmt.Sprintf("maa://%d", cid))
			}
			if len(out) > limit {
				return nil, fmt.Errorf("作业列表不能超过 %d 项", limit)
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("请粘贴作业码或选择作业文件")
	}
	return out, nil
}

func describeDoc(stageMap map[string]stageEntry, chars map[string]string, filename string, raw []byte, doc copilotDoc) model.Entry {
	stageName := strings.TrimSpace(doc.StageName)
	id, code := stageName, stageName
	if e, ok := stageMap[stageName]; ok {
		id, code = e.id, e.code
	}

	kind := "Normal"
	stage := code
	switch {
	case isSSSDoc(doc):
		kind = "Sss"
		stage = stageName
	case strings.HasPrefix(id, "mem_") || strings.HasPrefix(stageName, "obt/memory/"):
		kind = "Paradox"
		if name, ok := paradoxOperatorName(chars, id); ok {
			stage = name
		}
	}

	var meta struct {
		Doc struct {
			Title string `json:"title"`
		} `json:"doc"`
	}
	_ = json.Unmarshal(raw, &meta)
	title := strings.TrimSpace(meta.Doc.Title)
	if title == "" {
		title = stageName
	}

	return model.Entry{
		Filename: filename,
		Stage:    clipRunes(stage, 96),
		Title:    clipRunes(title, 160),
		Kind:     kind,
		Checked:  false,
		IsRaid:   false,
	}
}

func paradoxOperatorName(chars map[string]string, stageID string) (string, bool) {
	rest, ok := strings.CutPrefix(stageID, "mem_")
	if !ok {
		return "", false
	}
	idx := strings.LastIndexByte(rest, '_')
	if idx <= 0 {
		return "", false
	}
	name, ok := chars[rest[:idx]]
	return name, ok && name != ""
}

func loadCharacters(layers []string) map[string]string {
	for _, layer := range slices.Backward(layers) {
		if layer == "" || !filepath.IsAbs(layer) {
			continue
		}
		raw, err := readFile(filepath.Join(layer, "resource", "battle_data.json"), layer, "resource", maxMetaBytes, "", "")
		if err != nil {
			continue
		}
		var data struct {
			Chars map[string]struct {
				Name string `json:"name"`
			} `json:"chars"`
		}
		if json.Unmarshal(trimJSON(raw), &data) != nil || len(data.Chars) == 0 {
			continue
		}
		chars := make(map[string]string, len(data.Chars))
		for id, op := range data.Chars {
			if !strings.HasPrefix(id, "char_") {
				continue
			}
			name := strings.TrimSpace(op.Name)
			if name == "" {
				continue
			}
			parts := strings.SplitN(id, "_", 3)
			if len(parts) == 3 && parts[2] != "" {
				chars[parts[2]] = name
			}
		}
		return chars
	}
	return nil
}

func difficultyModes(raw json.RawMessage) []bool {
	switch string(bytes.TrimSpace(raw)) {
	case "3":
		return []bool{false, true}
	case "2":
		return []bool{true}
	default:
		return []bool{false}
	}
}

func entryNeedsDownload(e model.Entry) bool {
	return e.WindowsID != nil && !strings.HasPrefix(e.Filename, "local://")
}

func activeBookKind(book model.Book) (string, error) {
	if book.Multi {
		for _, e := range book.Items {
			if e.Checked {
				return e.Kind, nil
			}
		}
		if len(book.Items) == 0 {
			return "", errors.New("请先导入作业")
		}
		return "", errors.New("请至少勾选一份作业")
	}
	if book.Single == nil {
		return "", errors.New("请先导入作业")
	}
	return book.Single.Kind, nil
}

func bookTaskKind(entryKind string) (string, bool) {
	switch entryKind {
	case "Normal":
		return "Copilot", true
	case "Paradox":
		return "ParadoxCopilot", true
	case "Sss":
		return "SSSCopilot", true
	default:
		return "", false
	}
}

var copilotOptionKeys = func() map[string]bool {
	spec, ok := catalog.Lookup("Copilot")
	if !ok {
		panic("copilot: missing Copilot spec in catalog")
	}
	keys := make(map[string]bool, len(spec.Fields))
	for _, f := range spec.Fields {
		if f.Key == "filename" || f.Key == "copilot_list" {
			continue
		}
		keys[f.Key] = true
	}
	return keys
}()

func configureBookOptions(book model.Book) map[string]any {
	opts := model.NewTask("Copilot").Params
	opts["formation"] = book.Multi
	for k, v := range book.Options {
		if copilotOptionKeys[k] {
			opts[k] = cloneJSONValue(v)
		}
	}
	return opts
}

func validateBook(book model.Book) error {
	if len(book.Items) > limit {
		return fmt.Errorf("作业列表不能超过 %d 项", limit)
	}
	entries := make([]model.Entry, 0, len(book.Items)+1)
	entries = append(entries, book.Items...)
	if book.Single != nil {
		entries = append(entries, *book.Single)
	}
	for _, row := range entries {
		if _, ok := bookTaskKind(row.Kind); !ok || !utf8.ValidString(row.Stage) || !utf8.ValidString(row.Title) {
			return errors.New("作业类型或名称有误")
		}
		if strings.TrimSpace(row.Filename) == "" || strings.ContainsRune(row.Filename, 0) || !utf8.ValidString(row.Filename) {
			return errors.New("请重新导入无效作业")
		}
		ck, cid, err := parseCode(row.Filename)
		if err != nil || ck == 2 {
			return errors.New("请重新导入无效作业")
		}
		if err := catalog.ValidateNavigation(row.NavNameOverride); err != nil {
			return err
		}
		if row.WindowsID != nil {
			if *row.WindowsID == 0 || (!strings.HasPrefix(row.Filename, "local://") && (ck != 1 || cid != *row.WindowsID)) {
				return errors.New("Windows 作业编号与来源不符")
			}
		}
	}
	if book.Options != nil {
		for k := range book.Options {
			if !copilotOptionKeys[k] {
				return errors.New("自动战斗设置含未知选项")
			}
		}
		if err := catalog.ValidateFields("Copilot", book.Options); err != nil {
			return err
		}
		if err := validateBookExtra(book.Options); err != nil {
			return err
		}
	}
	return nil
}

func validateBookExtra(opts map[string]any) error {
	raw, ok := opts["user_additional"]
	if !ok || raw == nil {
		return nil
	}
	rows, ok := asSlice(raw)
	if !ok {
		return errors.New("额外干员格式不正确")
	}
	for _, item := range rows {
		oper, ok := item.(map[string]any)
		if !ok || oper == nil {
			return errors.New("额外干员需要姓名，技能应为 0 至 3")
		}
		name, _ := oper["name"].(string)
		if strings.TrimSpace(name) == "" {
			return errors.New("额外干员需要姓名，技能应为 0 至 3")
		}
		if sv, exists := oper["skill"]; exists {
			n, ok := asInt32(sv)
			if !ok || n < 0 || n > 3 {
				return errors.New("额外干员需要姓名，技能应为 0 至 3")
			}
		}
		if mv, exists := oper["module"]; exists {
			n, ok := asInt32(mv)
			if !ok || n < -1 || n > 5 {
				return errors.New("额外干员的模组编号应为 -1 至 5")
			}
		}
	}
	return nil
}

func cloneJSONValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			out[k] = cloneJSONValue(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneJSONValue(val)
		}
		return out
	case []map[string]any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = cloneJSONValue(val)
		}
		return out
	case []string:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = val
		}
		return out
	default:
		return v
	}
}
