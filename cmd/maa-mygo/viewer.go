package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/keleus/maa-mygo/internal/store"
	"github.com/keleus/maa-mygo/internal/ui"
)

func runViewer(home string) error {
	if store.TestMode() {
		return errors.New("测试模式禁止打开游戏窗口")
	}
	br := bufio.NewReader(os.Stdin)
	line, err := br.ReadString('\n')
	if err != nil && strings.TrimSpace(line) == "" {
		return errors.New("未收到游戏窗口启动参数")
	}
	var spec ui.ViewerSpec
	if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &spec); err != nil {
		return errors.New("游戏窗口参数格式无效")
	}
	spec.Home = home
	return ui.RunViewer(spec, br)
}
