package server

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/HosHaggag/rubban/internal/logging"
)

type change = map[string]any

func (f *fixture) merge(changes ...change) response {
	f.t.Helper()
	list := make([]any, len(changes))
	for i, c := range changes {
		list[i] = c
	}
	return f.post("/api/preferences/merge", map[string]any{"changes": list})
}

func set(value any, path ...any) change { return change{"path": path, "value": value} }

func TestAMergeChangesWhatItsPathsNameAndNothingElse(t *testing.T) {
	f := newFixture(t, nil)
	// The first change creates the file and the objects on the way to its value.
	arn := "arn:aws:eks:eu-west-1:1234:cluster/shop"
	r := f.merge(set("Shop", "clusters", arn, "label"), set("dark", "theme"), set(false, "updates", "auto"))
	want := map[string]any{"clusters": map[string]any{arn: map[string]any{"label": "Shop"}}, "theme": "dark", "updates": map[string]any{"auto": false}}
	if r.Status != 200 || !reflect.DeepEqual(r.Value, want) {
		t.Fatalf("merge into nothing: %d %s", r.Status, r.Raw)
	}
	r = f.merge(set("production", "clusters", arn, "env"), set(nil, "theme"), set([]any{arn}, "favoriteContexts"), set(nil, "prometheusByContext", "gone"), set(nil, "never"))
	want = map[string]any{"clusters": map[string]any{arn: map[string]any{"label": "Shop", "env": "production"}}, "updates": map[string]any{"auto": false}, "favoriteContexts": []any{arn}}
	if r.Status != 200 || !reflect.DeepEqual(r.Value, want) {
		t.Fatalf("second merge: %d %s", r.Status, r.Raw)
	}
	if got := f.get("/api/preferences"); !reflect.DeepEqual(got.Value, want) {
		t.Fatalf("the file holds %s", got.Raw)
	}
}

func TestAMergeIsSavedWholeOrNotAtAll(t *testing.T) {
	f := newFixture(t, nil)
	f.merge(set("dark", "theme"), set(map[string]any{"prod": map[string]any{"label": "Prod"}}, "clusters"))
	before, _ := os.ReadFile(f.b.preferencesPath())
	long := strings.Repeat("é", 254)
	many := make([]change, maxPreferenceChanges+1)
	for i := range many {
		many[i] = set(i, "count")
	}
	for name, c := range map[string]struct {
		changes []change
		status  int
		says    string
	}{
		"a value the check refuses":     {[]change{set("light", "theme"), set("x", "nodeShellImage"), set("sepia", "theme")}, 400, "Invalid theme"},
		"a cluster entry it refuses":    {[]change{set("light", "theme"), set("nope", "clusters", "prod", "icon")}, 400, "icon"},
		"a Metrics entry it refuses":    {[]change{set(map[string]any{"mode": "service", "namespace": "Bad NS"}, "prometheusByContext", "prod")}, 400, `Metrics for "prod"`},
		"a path through a value":        {[]change{set("light", "theme"), set(1, "theme", "dark")}, 400, "theme holds a value"},
		"a path through a nested value": {[]change{set(1, "clusters", "prod", "label"), set(1, "clusters", "prod", "label", "x")}, 400, "1 to 3 names"},
		"no value":                      {[]change{set("light", "theme"), {"path": []any{"theme"}}}, 400, "Preference change 2 has no value"},
		"no path":                       {[]change{{"value": 1}}, 400, "1 to 3 names"},
		"an empty path":                 {[]change{{"path": []any{}, "value": 1}}, 400, "1 to 3 names"},
		"an empty name":                 {[]change{set(1, "clusters", "")}, 400, "1 to 253 characters"},
		"a name that is not text":       {[]change{set(1, "clusters", 7)}, 400, "1 to 253 characters"},
		"a long name":                   {[]change{set(1, "clusters", long)}, 400, "1 to 253 characters"},
		"a first name with a dot":       {[]change{set(1, "a.b")}, 400, `"a.b" is not the name of a preference`},
		"a first name with a number":    {[]change{set(1, "1a")}, 400, "not the name"},
		"a prototype":                   {[]change{set(1, "__proto__", "x")}, 400, "not the name"},
		"no change":                     {nil, 400, "Send 1 to 20"},
		"too many":                      {many, 400, "Send 1 to 20"},
		"too large":                     {[]change{set("light", "theme"), set(strings.Repeat("x", 256*1024), "notes")}, 413, "too large"},
	} {
		if r := f.merge(c.changes...); r.Status != c.status || !strings.Contains(fmt.Sprint(r.Value["error"]), c.says) {
			t.Errorf("%s: %d %.200s", name, r.Status, r.Raw)
		}
	}
	if r := f.post("/api/preferences/merge", map[string]any{"changes": map[string]any{"theme": "light"}}); r.Status != 400 {
		t.Errorf("changes that are not a list: %d", r.Status)
	}
	if after, _ := os.ReadFile(f.b.preferencesPath()); string(after) != string(before) {
		t.Fatalf("a refused merge changed the file:\n%s", after)
	}
	if r := f.merge(set(1, "clusters", strings.Repeat("é", 253), "x")); r.Status != 200 {
		t.Fatalf("a name of 253 characters: %d %s", r.Status, r.Raw)
	}
}

func TestFiftyMergesAtOnceAllSurvive(t *testing.T) {
	f := newFixture(t, nil)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := f.merge(set(map[string]any{"added": []any{"argocd"}}, "addonsByContext", fmt.Sprintf("cluster-%d", i))); r.Status != 200 {
				t.Errorf("merge %d: %d %s", i, r.Status, r.Raw)
			}
		}()
	}
	wg.Wait()
	prefs, err := f.b.ReadPreferences()
	if saved := prefs["addonsByContext"].(map[string]any); err != nil || len(saved) != 50 {
		t.Fatalf("%d of 50 choices are left, %v", len(saved), err)
	}
}

// A window that read the preferences before another one added an add-on saves the theme.
func TestAWindowWithAnOldCopyDoesNotEraseAnothersChoice(t *testing.T) {
	f := newFixture(t, nil)
	f.merge(set([]any{"prod"}, "favoriteContexts"))
	f.merge(set(map[string]any{"added": []any{"argocd"}}, "addonsByContext", "prod")) // the first window
	r := f.merge(set("dark", "theme"))                                                // the second, which never saw it
	want := map[string]any{"favoriteContexts": []any{"prod"}, "theme": "dark", "addonsByContext": map[string]any{"prod": map[string]any{"added": []any{"argocd"}}}}
	if r.Status != 200 || !reflect.DeepEqual(r.Value, want) {
		t.Fatalf("%d %s", r.Status, r.Raw)
	}
}

func TestAddonChoicesAreCheckedWhenTheyChange(t *testing.T) {
	f := newFixture(t, nil)
	list := func(n int) []any {
		out := make([]any, n)
		for i := range out {
			out[i] = fmt.Sprintf("a%d", i)
		}
		return out
	}
	entry := map[string]any{"added": []any{"argocd", "cert-manager"}, "removed": []any{"grafana"}, "seen": list(100)}
	r := f.merge(set(map[string]any{"added": entry["added"], "removed": entry["removed"], "seen": entry["seen"], "note": "x", "more": map[string]any{}}, "addonsByContext", "prod"))
	if r.Status != 200 || !reflect.DeepEqual(r.Value["addonsByContext"], map[string]any{"prod": entry}) {
		t.Fatalf("saved %d %.300s", r.Status, r.Raw)
	}
	for name, value := range map[string]any{
		"a list":             []any{"argocd"},
		"text":               "argocd",
		"a list that is not": map[string]any{"added": "argocd"},
		"an id in capitals":  map[string]any{"added": []any{"ArgoCD"}},
		"an id with a slash": map[string]any{"seen": []any{"a/b"}},
		"a long id":          map[string]any{"seen": []any{strings.Repeat("a", 42)}},
		"an id that is not":  map[string]any{"removed": []any{7}},
		"too many":           map[string]any{"seen": list(101)},
	} {
		if r := f.merge(set(value, "addonsByContext", "staging")); r.Status != 400 || !strings.Contains(fmt.Sprint(r.Value["error"]), `Add-ons of "staging"`) {
			t.Errorf("%s: %d %.200s", name, r.Status, r.Raw)
		}
	}
	if r := f.merge(set([]any{}, "addonsByContext")); r.Status != 400 {
		t.Errorf("a list in place of the object: %d", r.Status)
	}
	clusters := map[string]any{}
	for i := 0; i < maxAddonClusters+1; i++ {
		clusters[fmt.Sprintf("c%d", i)] = map[string]any{}
	}
	if r := f.merge(set(clusters, "addonsByContext")); r.Status != 400 || !strings.Contains(fmt.Sprint(r.Value["error"]), "500 clusters") {
		t.Errorf("501 clusters: %d %.200s", r.Status, r.Raw)
	}
	// What an older or newer version left in the file does not stop the user from saving something else.
	if err := os.WriteFile(f.b.preferencesPath(), []byte(`{"addonsByContext":{"old":{"added":["Not An Id"],"later":1}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := f.merge(set("dark", "theme"), set(map[string]any{"added": []any{"loki"}}, "addonsByContext", "prod")); r.Status != 200 {
		t.Fatalf("an unchanged old entry blocked the save: %d %s", r.Status, r.Raw)
	}
	if r := f.merge(set([]any{"argocd"}, "addonsByContext", "old", "seen")); r.Status != 400 {
		t.Fatalf("the old entry was not checked when it changed: %d %s", r.Status, r.Raw)
	}
}

func TestDamagedPreferencesAreMovedAsideByTheNextSave(t *testing.T) {
	f := newFixture(t, nil)
	f.b.logger = logging.New(filepath.Join(t.TempDir(), "logs"), 0, 0)
	f.merge(set("dark", "theme"))
	for i, save := range []func() response{
		func() response { return f.merge(set("light", "theme")) },
		func() response { return f.do("PUT", "/api/preferences", map[string]any{"theme": "light"}, nil) },
	} {
		damaged := []string{`{"theme":"dark","clusters":{"prod":{"env":"produ`, "null"}[i]
		if err := os.WriteFile(f.b.preferencesPath(), []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		if r := f.get("/api/preferences"); r.Status != 500 {
			t.Fatalf("a damaged file reads as %d %s", r.Status, r.Raw)
		}
		if r := f.merge(set("sepia", "theme")); r.Status != 400 {
			t.Fatalf("refused change %d", r.Status)
		}
		if kept, _ := os.ReadFile(f.b.preferencesPath()); string(kept) != damaged {
			t.Fatalf("a save that was refused moved the damaged file: %q", kept)
		}
		if r := save(); r.Status != 200 || !reflect.DeepEqual(r.Value, map[string]any{"theme": "light"}) {
			t.Fatalf("save over a damaged file: %d %s", r.Status, r.Raw)
		}
		if bad, _ := os.ReadFile(f.b.preferencesPath() + ".bad"); string(bad) != damaged {
			t.Fatalf("the damaged file is not kept beside it: %q", bad)
		}
	}
	if log, _ := os.ReadFile(f.b.logger.File); strings.Count(string(log), "preferences.json is damaged. It was moved to preferences.json.bad") != 2 {
		t.Fatalf("log %s", log)
	}
}

func TestPreferencesThatCannotBeReadAreNotReplaced(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("file modes do not keep this user out")
	}
	f := newFixture(t, nil)
	f.merge(set("dark", "theme"), set("production", "clusters", "prod", "env"))
	if err := os.Chmod(f.b.preferencesPath(), 0); err != nil {
		t.Fatal(err)
	}
	if r := f.merge(set([]any{"prod"}, "favoriteContexts")); r.Status != 500 || !strings.Contains(fmt.Sprint(r.Value["error"]), "nothing was saved") {
		t.Fatalf("merge: %d %s", r.Status, r.Raw)
	}
	if err := os.Chmod(f.b.preferencesPath(), 0o600); err != nil {
		t.Fatal(err)
	}
	if prefs, _ := f.b.ReadPreferences(); prefs["theme"] != "dark" || prefs["clusters"] == nil {
		t.Fatalf("the preferences were replaced: %v", prefs)
	}
}
