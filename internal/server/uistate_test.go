package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HosHaggag/rubban/internal/logging"
)

func (f *fixture) uiState(t *testing.T) (map[string]any, int64) {
	t.Helper()
	r := f.get("/api/ui-state")
	if r.Status != 200 {
		t.Fatalf("GET /api/ui-state: %d %s", r.Status, r.Raw)
	}
	values, ok := r.Value["values"].(map[string]any)
	if !ok {
		t.Fatalf("values is not an object: %s", r.Raw)
	}
	return values, int64(r.Value["savedAt"].(float64))
}

func (f *fixture) saveUIState(t *testing.T, set map[string]any) (refused map[string]any, savedAt int64) {
	t.Helper()
	r := f.do("PUT", "/api/ui-state", map[string]any{"set": set}, nil)
	if r.Status != 200 || r.Value["ok"] != true {
		t.Fatalf("PUT /api/ui-state: %d %.300s", r.Status, r.Raw)
	}
	return r.Value["refused"].(map[string]any), int64(r.Value["savedAt"].(float64))
}

func TestWhatThePageRemembersIsKeptInTheDataFolder(t *testing.T) {
	f := newFixture(t, nil)
	if values, savedAt := f.uiState(t); len(values) != 0 || savedAt != 0 {
		t.Fatalf("before anything was saved: %v at %d", values, savedAt)
	}
	before := time.Now().UnixMilli()
	tabs := map[string]any{"active": 1.0, "tabs": []any{map[string]any{"context": "arn:aws:eks:eu:1:cluster/shop", "title": "Pods <all> & \"more\" عربي"}}}
	set := map[string]any{"rubban.tabs": tabs, "rubban.table.resource:pods": map[string]any{"hidden": []any{"node"}, "widths": map[string]any{"name": 212.5}}, "rubban.sidebarCollapsed": true, "rubban.when": 1766966400123.0}
	refused, savedAt := f.saveUIState(t, set)
	if len(refused) != 0 || savedAt < before || savedAt > time.Now().UnixMilli() {
		t.Fatalf("refused %v, saved at %d", refused, savedAt)
	}
	values, at := f.uiState(t)
	if !reflect.DeepEqual(values, set) || at != savedAt {
		t.Fatalf("round trip %v at %d", values, at)
	}
	// A change names its own keys only: the others stay, and null deletes.
	f.saveUIState(t, map[string]any{"rubban.sidebarCollapsed": nil, "rubban.dock.height": 340})
	values, _ = f.uiState(t)
	if _, kept := values["rubban.sidebarCollapsed"]; kept || values["rubban.dock.height"] != 340.0 || !reflect.DeepEqual(values["rubban.tabs"], tabs) {
		t.Fatalf("after a second save %v", values)
	}

	file := filepath.Join(f.b.dataDir, "ui-state.json")
	st, err := os.Stat(file)
	if err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("file %v %v", st, err)
	}
	entries, _ := os.ReadDir(f.b.dataDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("left %s behind", e.Name())
		}
	}
	// Another run on the same folder starts with it.
	next := New(Options{DataDir: f.b.dataDir, Runner: f.b.runner})
	again, err := next.readUIState()
	if err != nil || string(again.Values["rubban.dock.height"]) != "340" {
		t.Fatalf("a second run reads %v %v", again, err)
	}
}

func TestARefusedKeyDoesNotHoldBackTheRest(t *testing.T) {
	f := newFixture(t, nil)
	big := strings.Repeat("x", uiStateValueLimit)
	refused, _ := f.saveUIState(t, map[string]any{
		"rubban.tabs":                          "kept",
		"rubban.big":                           big,
		"rubban.edge":                          big[:uiStateValueLimit-2], // with its quotes exactly the limit
		"theme":                                "dark",
		"rubban.":                              1,
		"rubban.a/b":                           1,
		"rubban." + strings.Repeat("a", 100):   1,
		"rubban." + strings.Repeat("a", 101):   1,
		"rubban.table.resource:pods.metrics-x": 1,
	})
	values, _ := f.uiState(t)
	for key, why := range map[string]string{"rubban.big": "256 KiB", "theme": "must be rubban.", "rubban.": "must be rubban.", "rubban.a/b": "must be rubban.", "rubban." + strings.Repeat("a", 101): "at most 100"} {
		if text, _ := refused[key].(string); !strings.Contains(text, why) {
			t.Errorf("%.40s: refused with %q, want %q", key, text, why)
		}
		if _, kept := values[key]; kept {
			t.Errorf("%.40s was saved", key)
		}
	}
	if len(refused) != 5 || len(values) != 4 || values["rubban.tabs"] != "kept" {
		t.Fatalf("%d refused, %d saved", len(refused), len(values))
	}
	// Nothing taken: nothing written, and the time stays the one of the last save.
	_, at := f.uiState(t)
	time.Sleep(3 * time.Millisecond)
	if _, savedAt := f.saveUIState(t, map[string]any{"nope": 1}); savedAt != at {
		t.Fatalf("a save that took nothing moved savedAt from %d to %d", at, savedAt)
	}
	for _, body := range []map[string]any{{}, {"set": []any{"rubban.tabs"}}, {"rubban.tabs": 1}} {
		if r := f.do("PUT", "/api/ui-state", body, nil); r.Status != 400 {
			t.Fatalf("%v: %d", body, r.Status)
		}
	}
}

func TestTheUIStateFileStopsGrowingAt4MiB(t *testing.T) {
	f := newFixture(t, nil)
	part := strings.Repeat("x", 250*1024)
	saved := 0
	var refused map[string]any
	for i := 0; i < 20 && len(refused) == 0; i++ {
		refused, _ = f.saveUIState(t, map[string]any{fmt.Sprintf("rubban.part%02d", i): part, "rubban.small": i})
		if len(refused) == 0 {
			saved++
		}
	}
	if saved != 16 || !strings.Contains(fmt.Sprint(refused), "4 MiB") {
		t.Fatalf("%d parts of 250 KiB were saved, then %.200v", saved, refused)
	}
	if st, _ := os.Stat(f.b.uiStatePath()); st.Size() > uiStateFileLimit {
		t.Fatalf("the file is %d bytes", st.Size())
	}
	values, _ := f.uiState(t)
	if values["rubban.small"] != 16.0 {
		t.Fatalf("the small value sent beside the refused one: %v", values["rubban.small"])
	}
	// What is deleted makes room for what is saved with it, and a value replaces its older self.
	if refused, _ := f.saveUIState(t, map[string]any{"rubban.part16": part, "rubban.part00": nil, "rubban.part01": part}); len(refused) != 0 {
		t.Fatalf("refused after making room: %.200v", refused)
	}
}

func TestADamagedUIStateFileIsMovedAside(t *testing.T) {
	f := newFixture(t, nil)
	f.b.logger = logging.New(filepath.Join(t.TempDir(), "logs"), 0, 0)
	f.saveUIState(t, map[string]any{"rubban.tabs": "old"})
	if err := os.WriteFile(f.b.uiStatePath(), []byte(`{"savedAt":1766966400123,"values":{"rubban.tabs":{"act`), 0o600); err != nil {
		t.Fatal(err)
	}
	if values, savedAt := f.uiState(t); len(values) != 0 || savedAt != 0 {
		t.Fatalf("a damaged file reads as %v at %d", values, savedAt)
	}
	if bad, err := os.ReadFile(f.b.uiStatePath() + ".bad"); err != nil || !strings.Contains(string(bad), `{"act`) {
		t.Fatalf("the damaged file is not kept beside it: %q %v", bad, err)
	}
	log, _ := os.ReadFile(f.b.logger.File)
	if strings.Count(string(log), "ui-state.json is damaged. It was moved to ui-state.json.bad") != 1 {
		t.Fatalf("log %s", log)
	}
	f.saveUIState(t, map[string]any{"rubban.tabs": "new"})
	if values, _ := f.uiState(t); values["rubban.tabs"] != "new" {
		t.Fatalf("after a save %v", values)
	}
	// An empty object, as a user might leave to start over, is not damage.
	if err := os.WriteFile(f.b.uiStatePath(), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.saveUIState(t, map[string]any{"rubban.dock.height": 300})
	if values, _ := f.uiState(t); len(values) != 1 {
		t.Fatalf("over an empty object %v", values)
	}
}

func TestAnUnreadableUIStateFileIsNotReplaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file modes do not keep this user out")
	}
	f := newFixture(t, nil)
	f.saveUIState(t, map[string]any{"rubban.tabs": "mine"})
	if err := os.Chmod(f.b.uiStatePath(), 0); err != nil {
		t.Fatal(err)
	}
	if r := f.do("PUT", "/api/ui-state", map[string]any{"set": map[string]any{"rubban.dock.height": 1}}, nil); r.Status != 500 {
		t.Fatalf("a save over a file that cannot be read: %d %s", r.Status, r.Raw)
	}
	if r := f.get("/api/ui-state"); r.Status != 500 {
		t.Fatalf("GET %d %s", r.Status, r.Raw)
	}
	_ = os.Chmod(f.b.uiStatePath(), 0o600)
	if values, _ := f.uiState(t); values["rubban.tabs"] != "mine" {
		t.Fatalf("lost what was saved: %v", values)
	}
}

func TestFiftyUIStateSavesAtOnceAllSurvive(t *testing.T) {
	f := newFixture(t, nil)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body, _ := json.Marshal(i)
			r := f.do("PUT", "/api/ui-state", map[string]any{"set": map[string]any{fmt.Sprintf("rubban.k%d", i): json.RawMessage(body)}}, nil)
			if r.Status != 200 {
				t.Errorf("save %d: %d %s", i, r.Status, r.Raw)
			}
		}()
	}
	wg.Wait()
	values, _ := f.uiState(t)
	for i := 0; i < 50; i++ {
		if values[fmt.Sprintf("rubban.k%d", i)] != float64(i) {
			t.Fatalf("save %d is gone: %d values left", i, len(values))
		}
	}
}
