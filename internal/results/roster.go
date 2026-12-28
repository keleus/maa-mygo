package results

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxOperators     = 4096
	maxTextBytes     = 160
	maxSkillsPerOper = 3
	maxEquipsPerOper = 16
	maxBranchBytes   = 16
)

// importedRoster keeps only formation-relevant fields and an optional syncTime,
// discarding any credentials, tokens, or unrelated fields from Windows exports.
type importedRoster struct {
	Source   string             `json:"source"`
	SyncTime *string            `json:"syncTime,omitempty"`
	OwnOpers []importedOperator `json:"own_opers"`
}

type importedOperator struct {
	ID             string          `json:"id"`
	Name           string          `json:"name"`
	Elite          uint8           `json:"elite"`
	Level          uint8           `json:"level"`
	Own            bool            `json:"own"`
	Potential      uint8           `json:"potential"`
	Rarity         uint8           `json:"rarity"`
	MainSkillLevel *uint8          `json:"mainSkillLevel,omitempty"`
	Skills         []importedSkill `json:"skills,omitempty"`
	Equips         []importedEquip `json:"equips,omitempty"`
}

type importedSkill struct {
	ID    string `json:"id"`
	Level uint8  `json:"level"`
}

type importedEquip struct {
	ID     string `json:"id"`
	Branch string `json:"type"`
	Level  uint8  `json:"level"`
}

// ImportRoster validates a Windows OperBoxData.json export, strips all
// non-formation fields, verifies operators against installed resource layers
// (when resource/battle_data.json is present), and atomically writes the clean
// roster to <home>/results/<profileID>/OperBoxData.json without touching
// OperBox.json.
func ImportRoster(home, profileID string, layers []string, data []byte) (string, error) {
	if _, err := validateHome(home); err != nil {
		return "", err
	}
	if !validProfileID(profileID) {
		return "", errors.New("配置 ID 路径无效")
	}
	if len(data) > maxRosterBytes {
		return "", errors.New("请选择不超过 8 MB 的 OperBoxData.json")
	}
	raw := bytes.TrimPrefix(data, utf8BOM)
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	if !utf8.Valid(raw) || !validSurrogates(raw) {
		return "", errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}

	known, err := loadKnownChars(layers)
	if err != nil {
		return "", err
	}

	roster, syncAt, err := parseAndValidateRoster(raw, known)
	if err != nil {
		return "", err
	}

	dir, err := ensureProfileDir(home, profileID)
	if err != nil {
		return "", err
	}
	target := filepath.Join(dir, "OperBoxData.json")
	if err := writeJSONAtomic(target, roster); err != nil {
		return "", err
	}

	if syncAt != nil {
		return fmt.Sprintf("已导入 %d 名干员的练度 · 同步于 %s", len(roster.OwnOpers), syncAt.In(time.Local).Format("2006-01-02 15:04")), nil
	}
	return fmt.Sprintf("已导入 %d 名干员的练度", len(roster.OwnOpers)), nil
}

func validText(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= maxTextBytes && utf8.ValidString(s) && !hasControl(s)
}

func isNullJSON(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// decodeObjectKeys parses a single JSON object, returning only the requested
// case-sensitive keys and rejecting duplicate known keys or trailing tokens.
func decodeObjectKeys(raw []byte, wanted map[string]bool) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errors.New("需要 JSON 对象")
	}
	out := make(map[string]json.RawMessage, len(wanted))
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, errors.New("JSON 字段格式有误")
		}
		key, ok := tok.(string)
		if !ok {
			return nil, errors.New("JSON 字段格式有误")
		}
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, errors.New("JSON 字段格式有误")
		}
		if !wanted[key] {
			continue
		}
		if _, dup := out[key]; dup {
			return nil, fmt.Errorf("字段 %s 重复", key)
		}
		out[key] = val
	}
	if end, err := dec.Token(); err != nil || end != json.Delim('}') {
		return nil, errors.New("JSON 对象不完整")
	}
	if err := dec.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return nil, errors.New("JSON 末尾有多余内容")
	}
	return out, nil
}

func decodeString(raw json.RawMessage) (string, error) {
	if isNullJSON(raw) {
		return "", errors.New("需要字符串")
	}
	var s string
	if err := decodeStrictJSON(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func decodeBool(raw json.RawMessage) (bool, error) {
	if isNullJSON(raw) {
		return false, errors.New("需要布尔值")
	}
	var b bool
	if err := decodeStrictJSON(raw, &b); err != nil {
		return false, err
	}
	return b, nil
}

func decodeRawArray(raw json.RawMessage) ([]json.RawMessage, error) {
	if isNullJSON(raw) {
		return nil, errors.New("需要数组")
	}
	var arr []json.RawMessage
	if err := decodeStrictJSON(raw, &arr); err != nil {
		return nil, err
	}
	return arr, nil
}

var (
	rootKeys = map[string]bool{
		"source":    true,
		"syncTime":  true,
		"own_opers": true,
	}
	operKeys = map[string]bool{
		"id":             true,
		"name":           true,
		"elite":          true,
		"level":          true,
		"own":            true,
		"potential":      true,
		"rarity":         true,
		"mainSkillLevel": true,
		"skills":         true,
		"equips":         true,
	}
	skillKeys = map[string]bool{
		"id":    true,
		"level": true,
	}
	equipKeys = map[string]bool{
		"id":    true,
		"type":  true,
		"level": true,
	}
)

func parseAndValidateRoster(raw []byte, known map[string]struct{}) (importedRoster, *time.Time, error) {
	fields, err := decodeObjectKeys(raw, rootKeys)
	if err != nil {
		return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	sourceRaw, ok := fields["source"]
	if !ok {
		return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	source, err := decodeString(sourceRaw)
	if err != nil {
		return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}

	var syncTimeStr *string
	var syncAt *time.Time
	if stRaw, hasSync := fields["syncTime"]; hasSync && !isNullJSON(stRaw) {
		s, err := decodeString(stRaw)
		if err != nil {
			return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
		}
		parsed, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
		}
		formatted := parsed.Format(time.RFC3339Nano)
		syncTimeStr = &formatted
		syncAt = &parsed
	}

	opersRaw, ok := fields["own_opers"]
	if !ok {
		return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	rawOpers, err := decodeRawArray(opersRaw)
	if err != nil {
		return importedRoster{}, nil, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	if source != "yituliu" || len(rawOpers) == 0 || len(rawOpers) > maxOperators {
		return importedRoster{}, nil, errors.New("需要一图流同步后的 Windows 干员名册")
	}

	ids := make(map[string]struct{}, len(rawOpers))
	opers := make([]importedOperator, 0, len(rawOpers))
	detailed := false

	for _, opRaw := range rawOpers {
		op, hasSkills, err := parseAndValidateOperator(opRaw, known, ids)
		if err != nil {
			return importedRoster{}, nil, err
		}
		if hasSkills {
			detailed = true
		}
		opers = append(opers, op)
	}
	if !detailed {
		return importedRoster{}, nil, errors.New("名册没有技能信息，请先在 Windows 版同步干员练度")
	}

	return importedRoster{
		Source:   source,
		SyncTime: syncTimeStr,
		OwnOpers: opers,
	}, syncAt, nil
}

func parseAndValidateOperator(raw json.RawMessage, known, seenIDs map[string]struct{}) (importedOperator, bool, error) {
	fields, err := decodeObjectKeys(raw, operKeys)
	if err != nil {
		return importedOperator{}, false, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}

	idRaw, okID := fields["id"]
	nameRaw, okName := fields["name"]
	eliteRaw, okElite := fields["elite"]
	levelRaw, okLevel := fields["level"]
	ownRaw, okOwn := fields["own"]
	if !okID || !okName || !okElite || !okLevel || !okOwn {
		return importedOperator{}, false, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}

	id, err := decodeString(idRaw)
	if err != nil {
		return importedOperator{}, false, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	name, err := decodeString(nameRaw)
	if err != nil {
		return importedOperator{}, false, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}
	own, err := decodeBool(ownRaw)
	if err != nil {
		return importedOperator{}, false, errors.New("请选择 Windows 版同步练度后的 OperBoxData.json")
	}

	if !own || !validText(id) || !strings.HasPrefix(id, "char_") || !validText(name) {
		return importedOperator{}, false, errors.New("名册中有重复或无效的干员")
	}
	if _, dup := seenIDs[id]; dup {
		return importedOperator{}, false, errors.New("名册中有重复或无效的干员")
	}
	seenIDs[id] = struct{}{}

	if known != nil {
		if _, exists := known[id]; !exists {
			return importedOperator{}, false, fmt.Errorf("当前游戏资源未收录「%s」，请更新资源后再导入", name)
		}
	}

	elite, err := parseStrictUint64(eliteRaw)
	if err != nil {
		return importedOperator{}, false, fmt.Errorf("「%s」的干员练度超出范围", name)
	}
	level, err := parseStrictUint64(levelRaw)
	if err != nil {
		return importedOperator{}, false, fmt.Errorf("「%s」的干员练度超出范围", name)
	}

	var potential uint64
	if potRaw, ok := fields["potential"]; ok {
		potential, err = parseStrictUint64(potRaw)
		if err != nil {
			return importedOperator{}, false, fmt.Errorf("「%s」的干员练度超出范围", name)
		}
	}
	var rarity uint64
	if rarRaw, ok := fields["rarity"]; ok {
		rarity, err = parseStrictUint64(rarRaw)
		if err != nil {
			return importedOperator{}, false, fmt.Errorf("「%s」的干员练度超出范围", name)
		}
	}
	var mainSkill *uint8
	if mslRaw, ok := fields["mainSkillLevel"]; ok && !isNullJSON(mslRaw) {
		msl, err := parseStrictUint64(mslRaw)
		if err != nil || msl > 7 {
			return importedOperator{}, false, fmt.Errorf("「%s」的干员练度超出范围", name)
		}
		v := uint8(msl)
		mainSkill = &v
	}

	if elite > 2 || level < 1 || level > 90 || potential > 6 || rarity > 6 {
		return importedOperator{}, false, fmt.Errorf("「%s」的干员练度超出范围", name)
	}

	var skills []importedSkill
	hasSkills := false
	if skillsRaw, ok := fields["skills"]; ok && !isNullJSON(skillsRaw) {
		arr, err := decodeRawArray(skillsRaw)
		if err != nil {
			return importedOperator{}, false, fmt.Errorf("「%s」的技能信息无效", name)
		}
		if len(arr) > 0 {
			if len(arr) > maxSkillsPerOper || mainSkill == nil || *mainSkill == 0 {
				return importedOperator{}, false, fmt.Errorf("「%s」的技能信息无效", name)
			}
			skills = make([]importedSkill, 0, len(arr))
			for _, item := range arr {
				sFields, err := decodeObjectKeys(item, skillKeys)
				if err != nil {
					return importedOperator{}, false, fmt.Errorf("「%s」的技能信息无效", name)
				}
				sIDRaw, okSID := sFields["id"]
				sLvRaw, okSLv := sFields["level"]
				if !okSID || !okSLv {
					return importedOperator{}, false, fmt.Errorf("「%s」的技能信息无效", name)
				}
				sID, err := decodeString(sIDRaw)
				if err != nil || !validText(sID) {
					return importedOperator{}, false, fmt.Errorf("「%s」的技能信息无效", name)
				}
				sLv, err := parseStrictUint64(sLvRaw)
				if err != nil || sLv > 3 {
					return importedOperator{}, false, fmt.Errorf("「%s」的技能信息无效", name)
				}
				skills = append(skills, importedSkill{ID: sID, Level: uint8(sLv)})
			}
			hasSkills = true
		}
	}

	var equips []importedEquip
	if equipsRaw, ok := fields["equips"]; ok && !isNullJSON(equipsRaw) {
		arr, err := decodeRawArray(equipsRaw)
		if err != nil {
			return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
		}
		if len(arr) > maxEquipsPerOper {
			return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
		}
		if len(arr) > 0 {
			equips = make([]importedEquip, 0, len(arr))
			for _, item := range arr {
				eFields, err := decodeObjectKeys(item, equipKeys)
				if err != nil {
					return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
				}
				eIDRaw, okEID := eFields["id"]
				eLvRaw, okELv := eFields["level"]
				if !okEID || !okELv {
					return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
				}
				eID, err := decodeString(eIDRaw)
				if err != nil || !validText(eID) {
					return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
				}
				eLv, err := parseStrictUint64(eLvRaw)
				if err != nil || eLv > 3 {
					return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
				}
				branch := ""
				if bRaw, okB := eFields["type"]; okB {
					branch, err = decodeString(bRaw)
					if err != nil || len(branch) > maxBranchBytes || !utf8.ValidString(branch) || hasControl(branch) {
						return importedOperator{}, false, fmt.Errorf("「%s」的模组信息无效", name)
					}
				}
				equips = append(equips, importedEquip{ID: eID, Branch: branch, Level: uint8(eLv)})
			}
		}
	}

	return importedOperator{
		ID:             id,
		Name:           name,
		Elite:          uint8(elite),
		Level:          uint8(level),
		Own:            true,
		Potential:      uint8(potential),
		Rarity:         uint8(rarity),
		MainSkillLevel: mainSkill,
		Skills:         skills,
		Equips:         equips,
	}, hasSkills, nil
}
