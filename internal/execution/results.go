// Package execution runs prepared MaaCore queues and persists their callback
// products. It contains no scheduler, notification or host power actions.
package execution

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/keleus/maa-mygo/internal/maacore"
	"github.com/keleus/maa-mygo/internal/model"
	"github.com/keleus/maa-mygo/internal/plan"
	"github.com/keleus/maa-mygo/internal/store"
)

type results struct {
	home, dir, client string
	now               func() time.Time
}

func newResults(home string, p model.Profile) *results {
	client, _ := p.Device["client"].(string)
	return &results{home: home, dir: filepath.Join(home, "results", p.ID), client: client, now: time.Now}
}

func secureDir(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		if err = os.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("结果目录 %s 无效", filepath.Base(path))
	}
	return nil
}

func (r *results) prepare() error {
	if !filepath.IsAbs(r.home) {
		return errors.New("结果目录必须位于绝对路径")
	}
	root := filepath.Join(r.home, "results")
	if err := secureDir(root); err != nil {
		return err
	}
	return secureDir(r.dir)
}

func encodeJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func (r *results) write(name string, value any) error {
	if filepath.Base(name) != name || filepath.Ext(name) != ".json" {
		return errors.New("结果文件名无效")
	}
	if err := r.prepare(); err != nil {
		return err
	}
	path := filepath.Join(r.dir, name)
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("结果文件 %s 无效", name)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	data, err := encodeJSON(value)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(r.dir, ".maamac-result-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	dir, openErr := os.Open(r.dir)
	if openErr != nil {
		return openErr
	}
	syncErr := dir.Sync()
	closeErr := dir.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}

func decodeAny(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("JSON 包含多余内容")
	}
	return nil
}

func eventDetails(e maacore.Event) map[string]any {
	details, _ := e.Data["details"].(map[string]any)
	return details
}

func positive(v any) (uint64, bool) {
	switch n := v.(type) {
	case json.Number:
		u, err := strconv.ParseUint(string(n), 10, 64)
		return u, err == nil && u > 0
	case uint64:
		return n, n > 0
	case int:
		return uint64(n), n > 0
	case int64:
		return uint64(n), n > 0
	}
	return 0, false
}

func nonnegative(v any) (uint64, bool) {
	if n, ok := positive(v); ok {
		return n, true
	}
	switch n := v.(type) {
	case json.Number:
		return 0, n == "0"
	case int:
		return 0, n == 0
	case int64:
		return 0, n == 0
	case uint64:
		return 0, n == 0
	}
	return 0, false
}

func dropRows(value any) []any {
	switch rows := value.(type) {
	case []any:
		return rows
	case []map[string]any:
		out := make([]any, len(rows))
		for i := range rows {
			out[i] = rows[i]
		}
		return out
	}
	return nil
}

func addDrops(stock map[string]any, value any) (bool, error) {
	changed := false
	for _, raw := range dropRows(value) {
		row, _ := raw.(map[string]any)
		id, _ := row["itemId"].(string)
		amount, ok := positive(row["quantity"])
		if id == "" || !ok {
			continue
		}
		current := uint64(0)
		if old, present := stock[id]; present {
			var valid bool
			current, valid = nonnegative(old)
			if !valid {
				return false, errors.New("库存数量异常")
			}
		}
		if amount > math.MaxUint64-current {
			return false, errors.New("库存数量超出范围")
		}
		stock[id] = current + amount
		changed = true
	}
	return changed, nil
}

func (r *results) updateInventory(drops any) error {
	stock, err := plan.LoadInventory(r.home, filepath.Base(r.dir))
	if err != nil {
		return nil // A drop callback does not create a synthetic full inventory.
	}
	changed, err := addDrops(stock, drops)
	if err != nil || !changed {
		return err
	}
	depot := filepath.Join(r.dir, "Depot.json")
	if _, err := os.Lstat(filepath.Join(r.dir, "DepotSync.json")); errors.Is(err, os.ErrNotExist) {
		if info, statErr := os.Lstat(depot); statErr == nil && info.Mode().IsRegular() {
			if writeErr := r.write("DepotSync.json", info.ModTime().UTC().Format(time.RFC3339)); writeErr != nil {
				return writeErr
			}
		}
	}
	return r.write("Depot.json", stock)
}

func (r *results) storeVideo(details map[string]any) error {
	name, _ := details["filename"].(string)
	if name == "" {
		return errors.New("录像结果缺少文件路径")
	}
	file, err := filepath.EvalSymlinks(name)
	if err != nil {
		return errors.New("找不到录像生成的作业")
	}
	cache, err := filepath.EvalSymlinks(filepath.Join(r.home, "core-data", "cache", "CombatRecord"))
	if err != nil || filepath.Dir(file) != cache || filepath.Ext(file) != ".json" {
		return errors.New("录像作业不在核心输出目录中")
	}
	data, err := store.ReadDocument(file, 32<<20)
	if err != nil {
		return err
	}
	var value map[string]any
	if err = decodeAny(data, &value); err != nil {
		return err
	}
	stage, _ := value["stage_name"].(string)
	if strings.TrimSpace(stage) == "" || dropRows(value["actions"]) == nil {
		return errors.New("录像作业没有有效关卡或操作列表")
	}
	return r.write("VideoRecognition.json", value)
}

// Observe persists only fixed, profile-scoped products. Callback-provided
// paths are accepted solely for a canonicalized VideoRecognition cache file.
func (r *results) Observe(e maacore.Event) error {
	if e.Code != 20003 {
		return nil
	}
	chain, _ := e.Data["taskchain"].(string)
	what, _ := e.Data["what"].(string)
	details := eventDetails(e)
	if chain == "OperBox" && details["done"] == true && dropRows(details["own_opers"]) != nil {
		return r.write("OperBox.json", details)
	}
	switch what {
	case "DepotInfo":
		if details["done"] != true {
			return nil
		}
		raw, _ := details["data"].(string)
		var stock map[string]any
		if raw == "" || decodeAny([]byte(raw), &stock) != nil || len(stock) == 0 {
			return errors.New("未获得有效库存，已停止补货")
		}
		if err := r.write("Depot.json", stock); err != nil {
			return err
		}
		return r.write("DepotSync.json", r.now().UTC().Format(time.RFC3339))
	case "Finished", "VideoRecognition":
		if chain == "VideoRecognition" {
			if _, ok := details["filename"].(string); ok {
				return r.storeVideo(details)
			}
		}
	}
	switch what {
	case "StageDrops", "RecruitResult", "VideoRecognition", "RecruitTagsDetected":
		if err := r.write(what+".json", details); err != nil {
			return err
		}
		if what == "StageDrops" {
			return r.updateInventory(details["drops"])
		}
	}
	return nil
}
