package results

import (
	"bytes"
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/store"
)

const (
	maxDisplayItems   = 60
	maxDisplayOpers   = 50
	maxDisplayRecruit = 30
)

// Result describes one persisted recognition/result file for UI display and copying.
type Result struct {
	Name, Summary, Path string
}

// List inspects existing result files under <home>/results/<profileID>/ and
// builds Chinese human-readable summaries using only whitelisted safe fields.
// Local resource layers are consulted for item_index.json when needed.
func List(home, profileID string, layers []string) ([]Result, error) {
	dir, exists, err := existingProfileDir(home, profileID)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []Result{}, nil
	}

	// Pre-check item index only when a file that may need item names exists.
	var itemNames map[string]string
	itemsLoaded := false
	ensureItems := func() (map[string]string, error) {
		if itemsLoaded {
			return itemNames, nil
		}
		var loadErr error
		itemNames, loadErr = LoadItemIndex(layers)
		if loadErr != nil {
			return nil, loadErr
		}
		itemsLoaded = true
		return itemNames, nil
	}

	out := make([]Result, 0, 6)

	// 1. 仓库库存 (Depot.json)
	if data, mtime, ok, err := readResultFile(filepath.Join(dir, "Depot.json"), maxResultBytes); err != nil {
		return nil, err
	} else if ok {
		names, err := ensureItems()
		if err != nil {
			return nil, err
		}
		syncTime, hasSync, err := readDepotSync(filepath.Join(dir, "DepotSync.json"))
		if err != nil {
			return nil, err
		}
		when, label := mtime, "更新于"
		if hasSync {
			when, label = syncTime, "同步于"
		}
		out = append(out, Result{
			Name:    "材料库存",
			Summary: summarizeDepot(data, names, label, when),
			Path:    filepath.Join(dir, "Depot.json"),
		})
	}

	// 2. 本地干员识别 (OperBox.json, fallback OperBoxInfo.json)
	operPath := filepath.Join(dir, "OperBox.json")
	operData, operMtime, operOK, err := readResultFile(operPath, maxResultBytes)
	if err != nil {
		return nil, err
	}
	if !operOK {
		operPath = filepath.Join(dir, "OperBoxInfo.json")
		operData, operMtime, operOK, err = readResultFile(operPath, maxResultBytes)
		if err != nil {
			return nil, err
		}
	}
	if operOK {
		out = append(out, Result{
			Name:    "干员名册",
			Summary: summarizeOperators(operData, operMtime, false),
			Path:    operPath,
		})
	}

	// 3. 导入名册 (OperBoxData.json, independent of OperBox.json)
	importedPath := filepath.Join(dir, "OperBoxData.json")
	if data, mtime, ok, err := readResultFile(importedPath, maxRosterBytes); err != nil {
		return nil, err
	} else if ok {
		out = append(out, Result{
			Name:    "导入名册",
			Summary: summarizeOperators(data, mtime, true),
			Path:    importedPath,
		})
	}

	// 4. 公招结果 (RecruitResult.json, fallback RecruitTagsDetected.json)
	recruitPath := filepath.Join(dir, "RecruitResult.json")
	if data, mtime, ok, err := readResultFile(recruitPath, maxResultBytes); err != nil {
		return nil, err
	} else if ok {
		out = append(out, Result{
			Name:    "公招组合",
			Summary: summarizeRecruit(data, mtime),
			Path:    recruitPath,
		})
	} else {
		tagsPath := filepath.Join(dir, "RecruitTagsDetected.json")
		if data, mtime, ok, err := readResultFile(tagsPath, maxResultBytes); err != nil {
			return nil, err
		} else if ok {
			out = append(out, Result{
				Name:    "公招标签",
				Summary: summarizeRecruitTags(data, mtime),
				Path:    tagsPath,
			})
		}
	}

	// 5. 作战掉落 (StageDrops.json)
	dropsPath := filepath.Join(dir, "StageDrops.json")
	if data, mtime, ok, err := readResultFile(dropsPath, maxResultBytes); err != nil {
		return nil, err
	} else if ok {
		names, err := ensureItems()
		if err != nil {
			return nil, err
		}
		out = append(out, Result{
			Name:    "作战掉落",
			Summary: summarizeStageDrops(data, names, mtime),
			Path:    dropsPath,
		})
	}

	// 6. 录像识别 (VideoRecognition.json)
	videoPath := filepath.Join(dir, "VideoRecognition.json")
	if data, mtime, ok, err := readResultFile(videoPath, maxResultBytes); err != nil {
		return nil, err
	} else if ok {
		out = append(out, Result{
			Name:    "录像结果",
			Summary: summarizeVideo(data, mtime),
			Path:    videoPath,
		})
	}

	return out, nil
}

func readResultFile(path string, limit int64) ([]byte, time.Time, bool, error) {
	info, exists, err := checkRegularOrMissing(path)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	if !exists {
		return nil, time.Time{}, false, nil
	}
	data, err := store.ReadDocument(path, limit)
	if err != nil {
		return nil, time.Time{}, false, err
	}
	return bytes.TrimPrefix(data, utf8BOM), info.ModTime(), true, nil
}

func readDepotSync(path string) (time.Time, bool, error) {
	data, _, ok, err := readResultFile(path, maxSyncMarkerBytes)
	if err != nil || !ok {
		return time.Time{}, false, err
	}
	var text string
	if err := decodeStrictJSON(data, &text); err != nil {
		return time.Time{}, false, nil
	}
	t, err := time.Parse(time.RFC3339Nano, text)
	if err != nil {
		return time.Time{}, false, nil
	}
	return t, true, nil
}

func formatTime(t time.Time) string {
	return t.In(time.Local).Format("2006-01-02 15:04")
}

func summarizeDepot(data []byte, items map[string]string, timeLabel string, when time.Time) string {
	var raw map[string]any
	if err := decodeStrictJSON(data, &raw); err != nil || raw == nil {
		return "无法读取结果文件"
	}
	type entry struct {
		id   string
		name string
		qty  uint64
	}
	entries := make([]entry, 0, len(raw))
	for id, val := range raw {
		cleanID := sanitizeText(id)
		if cleanID == "" {
			continue
		}
		qty, ok := parseAnyUint64(val)
		if !ok {
			continue
		}
		name := items[id]
		if name == "" {
			name = cleanID
		}
		entries = append(entries, entry{id: cleanID, name: name, qty: qty})
	}
	if len(entries) == 0 {
		return "暂无有效材料库存"
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].id < entries[j].id
	})

	limit := min(len(entries), maxDisplayItems)
	parts := make([]string, limit)
	for i := 0; i < limit; i++ {
		parts[i] = fmt.Sprintf("%s × %d", entries[i].name, entries[i].qty)
	}
	line := strings.Join(parts, "、")
	if len(entries) > limit {
		line += fmt.Sprintf(" 等共 %d 项", len(entries))
	}
	return fmt.Sprintf("共 %d 项材料 · %s %s\n%s", len(entries), timeLabel, formatTime(when), line)
}

func summarizeOperators(data []byte, mtime time.Time, imported bool) string {
	var doc map[string]any
	if err := decodeStrictJSON(data, &doc); err != nil || doc == nil {
		return "无法读取结果文件"
	}
	rawOps, ok := doc["own_opers"].([]any)
	if !ok || len(rawOps) == 0 {
		return "暂无有效干员名册"
	}

	when := mtime
	label := "识别于"
	if imported {
		label = "导入于"
	}
	if st, ok := doc["syncTime"].(string); ok {
		if parsed, err := time.Parse(time.RFC3339Nano, st); err == nil {
			when = parsed
			label = "同步于"
		}
	}

	lines := make([]string, 0, min(len(rawOps), maxDisplayOpers)+2)
	validCount := 0
	for _, item := range rawOps {
		op, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := sanitizeText(stringField(op["name"]))
		if name == "" {
			name = sanitizeText(stringField(op["id"]))
		}
		if name == "" {
			continue
		}
		validCount++
		if len(lines) >= maxDisplayOpers {
			continue
		}
		meta := []string{
			"精英 " + uintDisplay(op["elite"]),
			"等级 " + uintDisplay(op["level"]),
			"潜能 " + uintDisplay(op["potential"]),
		}
		if imported {
			meta = append(meta, operatorTraining(op)...)
		}
		lines = append(lines, fmt.Sprintf("%s（%s）", name, strings.Join(meta, " · ")))
	}
	if validCount == 0 {
		return "暂无有效干员名册"
	}

	header := fmt.Sprintf("共 %d 名干员 · %s %s", validCount, label, formatTime(when))
	out := make([]string, 0, len(lines)+2)
	out = append(out, header)
	out = append(out, lines...)
	if validCount > len(lines) {
		out = append(out, fmt.Sprintf("… 等共 %d 名干员", validCount))
	}
	return strings.Join(out, "\n")
}

func operatorTraining(op map[string]any) []string {
	var fields []string
	if lv, ok := parseAnyUint64(op["mainSkillLevel"]); ok && lv > 0 {
		fields = append(fields, fmt.Sprintf("技能 %d", lv))
	}
	if rawSkills, ok := op["skills"].([]any); ok && len(rawSkills) > 0 {
		var levels []string
		for _, item := range rawSkills {
			skill, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if lv, ok := parseAnyUint64(skill["level"]); ok {
				levels = append(levels, strconv.FormatUint(lv, 10))
			}
		}
		if len(levels) > 0 {
			fields = append(fields, "专精 "+strings.Join(levels, "/"))
		}
	}
	if rawEquips, ok := op["equips"].([]any); ok && len(rawEquips) > 0 {
		var equips []string
		for _, item := range rawEquips {
			eq, ok := item.(map[string]any)
			if !ok {
				continue
			}
			lv, ok := parseAnyUint64(eq["level"])
			if !ok || lv == 0 {
				continue
			}
			branch := sanitizeText(stringField(eq["type"]))
			if branch == "" {
				continue
			}
			equips = append(equips, fmt.Sprintf("%s%d", branch, lv))
		}
		if len(equips) > 0 {
			fields = append(fields, "模组 "+strings.Join(equips, "/"))
		}
	}
	return fields
}

func summarizeRecruit(data []byte, mtime time.Time) string {
	var doc map[string]any
	if err := decodeStrictJSON(data, &doc); err != nil || doc == nil {
		return "无法读取结果文件"
	}
	detected := extractStrings(doc["tags"])
	rawCombos, _ := doc["result"].([]any)

	var combos []string
	totalCombos := 0
	for _, item := range rawCombos {
		entry, ok := item.(map[string]any)
		if !ok {
			continue
		}
		tags := extractStrings(entry["tags"])
		if len(tags) == 0 {
			continue
		}
		totalCombos++
		if len(combos) >= maxDisplayRecruit {
			continue
		}
		var operNames []string
		if rawOpers, ok := entry["opers"].([]any); ok {
			for _, o := range rawOpers {
				if om, ok := o.(map[string]any); ok {
					if name := sanitizeText(stringField(om["name"])); name != "" {
						operNames = append(operNames, name)
					}
				}
			}
		}
		star := uintDisplay(entry["level"]) + "★"
		line := star + " " + strings.Join(tags, " + ")
		if len(operNames) > 0 {
			line += "：" + strings.Join(operNames, "、")
		}
		combos = append(combos, line)
	}

	if totalCombos == 0 {
		if len(detected) > 0 {
			return fmt.Sprintf("识别到 %d 个标签 · 更新于 %s\n标签：%s\n暂无可展示组合", len(detected), formatTime(mtime), strings.Join(detected, "、"))
		}
		return "暂无有效公招组合"
	}

	out := make([]string, 0, len(combos)+3)
	out = append(out, fmt.Sprintf("共 %d 组公招组合 · 更新于 %s", totalCombos, formatTime(mtime)))
	if len(detected) > 0 {
		out = append(out, "标签："+strings.Join(detected, "、"))
	}
	out = append(out, combos...)
	if totalCombos > len(combos) {
		out = append(out, fmt.Sprintf("… 等共 %d 组", totalCombos))
	}
	return strings.Join(out, "\n")
}

func summarizeRecruitTags(data []byte, mtime time.Time) string {
	var doc map[string]any
	if err := decodeStrictJSON(data, &doc); err != nil || doc == nil {
		return "无法读取结果文件"
	}
	tags := extractStrings(doc["tags"])
	if len(tags) == 0 {
		return "暂无有效公招标签"
	}
	return fmt.Sprintf("识别到 %d 个标签 · 更新于 %s\n%s", len(tags), formatTime(mtime), strings.Join(tags, "、"))
}

func summarizeStageDrops(data []byte, items map[string]string, mtime time.Time) string {
	var doc map[string]any
	if err := decodeStrictJSON(data, &doc); err != nil || doc == nil {
		return "无法读取结果文件"
	}

	var stageCode string
	switch st := doc["stage"].(type) {
	case string:
		stageCode = sanitizeText(st)
	case map[string]any:
		stageCode = sanitizeText(stringField(st["stageCode"]))
		if stageCode == "" {
			stageCode = sanitizeText(stringField(st["stageId"]))
		}
	}

	rows, _ := doc["stats"].([]any)
	if len(rows) == 0 {
		rows, _ = doc["drops"].([]any)
	}

	var parts []string
	totalItems := 0
	for _, item := range rows {
		row, ok := item.(map[string]any)
		if !ok {
			continue
		}
		qty, ok := parseAnyUint64(row["quantity"])
		if !ok {
			continue
		}
		name := sanitizeText(stringField(row["itemName"]))
		if name == "" {
			id := sanitizeText(stringField(row["itemId"]))
			if mapped := items[id]; mapped != "" {
				name = mapped
			} else {
				name = id
			}
		}
		if name == "" {
			continue
		}
		totalItems++
		if len(parts) < maxDisplayItems {
			parts = append(parts, fmt.Sprintf("%s × %d", name, qty))
		}
	}

	if totalItems == 0 {
		return "暂无有效作战掉落"
	}

	header := fmt.Sprintf("共 %d 项掉落 · 更新于 %s", totalItems, formatTime(mtime))
	if stageCode != "" {
		header = fmt.Sprintf("关卡 %s · %s", stageCode, header)
	}
	line := strings.Join(parts, "、")
	if totalItems > len(parts) {
		line += fmt.Sprintf(" 等共 %d 项", totalItems)
	}
	return header + "\n" + line
}

func summarizeVideo(data []byte, mtime time.Time) string {
	var doc map[string]any
	if err := decodeStrictJSON(data, &doc); err != nil || doc == nil {
		return "无法读取结果文件"
	}
	stage := sanitizeText(stringField(doc["stage_name"]))
	rawActions, hasActions := doc["actions"].([]any)
	if stage == "" && !hasActions {
		return "暂无有效录像结果"
	}
	if stage == "" {
		stage = "录像作业"
	}

	var names []string
	if rawOpers, ok := doc["opers"].([]any); ok {
		for _, item := range rawOpers {
			op, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if name := sanitizeText(stringField(op["name"])); name != "" {
				names = append(names, name)
			}
		}
	}

	header := fmt.Sprintf("关卡 %s · %d 名干员 · %d 步操作 · 更新于 %s", stage, len(names), len(rawActions), formatTime(mtime))
	if len(names) == 0 {
		return header
	}
	limit := min(len(names), maxDisplayOpers)
	line := "干员：" + strings.Join(names[:limit], "、")
	if len(names) > limit {
		line += fmt.Sprintf(" 等共 %d 名", len(names))
	}
	return header + "\n" + line
}

func stringField(v any) string {
	s, _ := v.(string)
	return s
}

func uintDisplay(v any) string {
	if n, ok := parseAnyUint64(v); ok {
		return strconv.FormatUint(n, 10)
	}
	return "—"
}

func extractStrings(v any) []string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s := sanitizeText(stringField(item)); s != "" {
			out = append(out, s)
		}
	}
	return out
}
