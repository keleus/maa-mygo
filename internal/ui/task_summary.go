package ui

import (
	"fmt"
	"github.com/keleus/maa-mygo/internal/catalog"
)

func paramValue(params map[string]any, key string) string {
	switch v := params[key].(type) {
	case nil:
		return ""
	case []any, []string, []int:
		return catalog.Display(catalog.Field{Type: "strings"}, v)
	default:
		return fmt.Sprint(v)
	}
}
