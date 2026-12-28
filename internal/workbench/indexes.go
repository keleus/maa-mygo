package workbench

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/keleus/maa-mygo/internal/calendar"
	"github.com/keleus/maa-mygo/internal/results"
	"github.com/keleus/maa-mygo/internal/store"
	"golang.org/x/text/encoding/charmap"
)

// Catalogs are immutable once published. Invalidate both on installation
// changes, but don't scan the copilot library just to open a stage picker.
type indexes struct {
	mu      sync.Mutex
	active  store.Runtime
	used    time.Time
	stages  *calendar.Catalog
	library []builtinRow
}

func (idx *indexes) clear() {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	idx.stages, idx.library = nil, nil
}

func (idx *indexes) expire(now time.Time) {
	// Don't delay a scheduled job behind a large library scan.
	if !idx.mu.TryLock() {
		return
	}
	defer idx.mu.Unlock()
	if now.Sub(idx.used) >= 5*time.Minute {
		idx.stages, idx.library = nil, nil
	}
}

type builtinRow struct {
	result Result
	search string
}

// Missing runtime data must not prevent browsing saved results, loading
// local operations or editing a queue using the permanent stage list.
func activeResources(home string) (store.Runtime, []string) {
	installation, err := store.ReadInstallation(home)
	if err == nil {
		if layers, err := installation.Active.Layers(home); err == nil {
			return installation.Active, layers
		}
	}
	return store.Runtime{}, nil
}

func (idx *indexes) resources(home string) []string {
	idx.used = time.Now()
	rt, layers := activeResources(home)
	if !reflect.DeepEqual(rt, idx.active) {
		idx.active, idx.stages, idx.library = rt, nil, nil
	}
	return layers
}

func (idx *indexes) stageCatalog(home string) *calendar.Catalog {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	layers := idx.resources(home)
	if idx.stages == nil {
		idx.stages = calendar.LoadCatalog(layers, idx.active.Core)
	}
	return idx.stages
}

func (idx *indexes) operations(home string) []builtinRow {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	layers := idx.resources(home)
	if idx.library == nil {
		idx.library = loadBuiltinRows(layers)
	}
	return idx.library
}

func (s *service) results() ([]Result, error) {
	cfg := s.editor.settings()
	_, layers := activeResources(s.editor.home)
	rows, err := results.List(s.editor.home, cfg.Profiles[cfg.Selected].ID, layers)
	if err != nil {
		return nil, err
	}
	out := make([]Result, len(rows))
	for i, row := range rows {
		out[i] = Result(row)
	}
	return out, nil
}

func (s *service) stages(query string, openOnly bool) []Stage {
	// This callback runs for each keystroke. Read only the selected client
	// instead of cloning all profiles and their queues.
	s.editor.mu.Lock()
	settings := s.editor.saved
	client, _ := settings.Profiles[settings.Selected].Device["client"].(string)
	s.editor.mu.Unlock()
	catalog := s.catalog.stageCatalog(s.editor.home)
	choices := catalog.Search(client, time.Now(), query, calendar.SearchOptions{OnlyOpen: openOnly, AllowLast: true})
	rows := make([]Stage, 0, len(choices))
	for _, item := range choices {
		if item.Disabled {
			continue // The picker has no way to select a required core version.
		}
		name := item.Label
		if name == item.Code {
			name = item.Group
		}
		rows = append(rows, Stage{Code: item.Code, Name: name, Detail: item.Info, Open: !item.Closed})
	}
	return rows
}

func (s *service) builtins(query string) []Result {
	q := strings.ToLower(strings.TrimSpace(query))
	entries := s.catalog.operations(s.editor.home)
	rows := make([]Result, 0, len(entries))
	for _, row := range entries {
		if strings.Contains(row.search, q) {
			rows = append(rows, row.result)
		}
	}
	return rows
}

// Legacy ZIPs decoded UTF-8 names as CP437. Use the same UTF-8 key as the
// copilot resolver so a newer overlay can replace a legacy entry in place.
func builtinName(rel string) string {
	if raw, err := charmap.CodePage437.NewEncoder().String(rel); err == nil && utf8.ValidString(raw) {
		return raw
	}
	return rel
}

func loadBuiltinRows(layers []string) []builtinRow {
	files := make(map[string]string)
	for _, layer := range layers {
		root := filepath.Join(layer, "resource", "copilot")
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || !strings.EqualFold(filepath.Ext(path), ".json") {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err == nil && filepath.IsLocal(rel) && utf8.ValidString(rel) && !strings.ContainsAny(rel, "\\\r\n") {
				files[builtinName(filepath.ToSlash(rel))] = path
			}
			return nil
		})
	}
	aliases := builtinStageCodes(layers)
	rows := make([]builtinRow, 0, len(files))
	for name, path := range files {
		// Only index searchable metadata. Inspect performs full validation
		// against the then-active installation when the user chooses a row.
		data, err := store.ReadDocument(path, 8<<20)
		if err != nil {
			continue
		}
		var doc struct {
			Stage           string `json:"stage_name"`
			Buff            string
			Doc             struct{ Title string }
			Opers           []struct{ Name string }
			Actions, Stages json.RawMessage
		}
		if json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &doc) != nil || strings.TrimSpace(doc.Stage) == "" ||
			!bytes.HasPrefix(doc.Actions, []byte("[")) && !bytes.HasPrefix(doc.Stages, []byte("[")) {
			continue
		}
		stage := strings.TrimSpace(doc.Stage)
		if code := aliases[stage]; code != "" {
			stage = code
		}
		title := strings.Join(strings.Fields(doc.Doc.Title), " ")
		if title == "" {
			title = strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
		}
		parts := []string{stage, name}
		for _, op := range doc.Opers {
			if op.Name != "" {
				parts = append(parts, op.Name)
			}
		}
		result := Result{Name: title, Summary: strings.Join(parts, " · "), Path: "builtin://" + name}
		rows = append(rows, builtinRow{result, strings.ToLower(title + " " + result.Summary + " " + doc.Stage + " " + doc.Buff)})
	}
	slices.SortFunc(rows, func(a, b builtinRow) int {
		oldA, oldB := strings.HasPrefix(strings.ToLower(a.result.Path), "builtin://old/"), strings.HasPrefix(strings.ToLower(b.result.Path), "builtin://old/")
		if oldA != oldB {
			if oldA {
				return 1
			}
			return -1
		}
		return cmp.Compare(a.result.Path, b.result.Path)
	})
	return rows
}

func builtinStageCodes(layers []string) map[string]string {
	for _, layer := range slices.Backward(layers) {
		dir := filepath.Join(layer, "resource", "Arknights-Tile-Pos")
		if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
			continue
		}
		data, err := store.ReadDocument(filepath.Join(dir, "overview.json"), 32<<20)
		if err != nil {
			continue
		}
		var overview map[string]struct{ StageID, LevelID, Name, Code string }
		if json.Unmarshal(bytes.TrimPrefix(data, []byte("\ufeff")), &overview) != nil {
			continue
		}
		codes := make(map[string]string, len(overview))
		for _, entry := range overview {
			for _, key := range []string{entry.StageID, entry.LevelID, entry.Name} {
				if key != "" && entry.Code != "" {
					codes[key] = entry.Code
				}
			}
		}
		return codes
	}
	return nil
}
