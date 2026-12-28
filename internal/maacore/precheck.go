package maacore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// MaaCore reports formation errors asynchronously even when Append itself
// fails. Keep unrelated callbacks in order for a subsequent control request.
func (c *Core) precheckError() error {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	for len(c.pending) < maxEvents {
		raw, err := c.inbox.read(ctx)
		if err != nil {
			return nil
		}
		if raw.code == 20000 {
			var event struct {
				What, Why string
				Details   struct {
					Name  string
					Stage string `json:"stage_name"`
					Opers map[string][]struct{ Name string }
				}
			}
			if json.Unmarshal(raw.data, &event) == nil {
				d := event.Details
				var msg string
				switch event.What {
				case "UserAdditionalOperInvalid":
					msg = "额外干员名称无效 · " + d.Name
				case "CopilotFileReadError":
					msg = "核心无法解析作业，请检查文件格式"
				case "CopilotStageNotSupported":
					msg = fmt.Sprintf("当前地图资源不支持关卡「%s」，请先同步资源", d.Stage)
				case "OperboxDataParseFailed":
					msg = "干员名册与当前资源不匹配，请更新资源或重新获取名册"
				}
				if event.Why == "OperatorMissing" {
					var missing []string
					for _, name := range slices.Sorted(maps.Keys(d.Opers)) {
						var options []string
						for _, op := range d.Opers[name] {
							if op.Name != "" {
								options = append(options, op.Name)
							}
						}
						if len(options) > 0 && (len(options) > 1 || options[0] != name) {
							name += "（" + strings.Join(options, " / ") + "）"
						}
						missing = append(missing, name)
					}
					msg = "自动编队缺少干员 · " + strings.Join(missing, "、")
				}
				if msg != "" {
					c.inbox.bytes.Add(-int64(len(raw.data)))
					return errors.New(msg)
				}
			}
		}
		c.pending = append(c.pending, raw)
	}
	return nil
}
