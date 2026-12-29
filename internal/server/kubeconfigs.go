package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/HosHaggag/rubban/internal/apierr"
	"github.com/HosHaggag/rubban/internal/procutil"
	"gopkg.in/yaml.v3"
)

const maxKubeconfigBytes = 1024 * 1024

// ClusterIcons and ClusterEnvs are the choices the Clusters page offers.
var ClusterIcons = []string{"cluster", "gcp", "aws", "azure", "local", "production", "staging", "development", "database", "globe", "shield", "flask", "rocket", "star", "bolt", "box"}
var ClusterEnvs = []string{"production", "staging", "development", "other", ""}

var (
	idRE    = regexp.MustCompile(`^[a-f0-9]{16}$`)
	colorRE = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
)

// KubeconfigEntry is one imported kubeconfig as stored in index.json.
type KubeconfigEntry struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Source   string   `json:"source"`
	FileName string   `json:"fileName"`
	AddedAt  string   `json:"addedAt"`
	Contexts []string `json:"contexts"`
	// Problem, when set, says why the import is left out of the kubeconfig list kubectl reads (it
	// breaks a rule added after it was imported). Computed on every listing, never stored.
	Problem string `json:"problem,omitempty"`
	// Exec lists the programs the import runs to get credentials (computed, never stored).
	Exec []ExecPlugin `json:"exec,omitempty"`
}

// ExecPlugin is a credential plugin an imported kubeconfig names: kubectl runs Command with its
// arguments, as the user, whenever one of Contexts is opened. Line is the command and arguments for
// display (its env is left out: it may hold secrets). Known says the command is a common sign-in
// plugin; anything else may be any program.
type ExecPlugin struct {
	Contexts []string `json:"contexts"`
	Line     string   `json:"line"`
	Known    bool     `json:"known"`
}

// signInPrograms are the credential plugins clouds and identity providers ship.
var signInPrograms = map[string]bool{"gke-gcloud-auth-plugin": true, "gcloud": true, "kubelogin": true, "az": true, "aws": true,
	"aws-iam-authenticator": true, "kubectl-oidc_login": true, "kubectl-oidc-login": true, "kubectl": true, "doctl": true,
	"oci": true, "ibmcloud": true, "tsh": true, "pinniped": true, "rancher": true, "kubectl-gs": true, "civo": true, "linode-cli": true}

// execPlugins reads the exec credential plugins of a kubeconfig document, per user, with the
// contexts that use each user.
func execPlugins(content string) []ExecPlugin {
	var doc struct {
		Users []struct {
			Name string `yaml:"name"`
			User struct {
				Exec *struct {
					Command string   `yaml:"command"`
					Args    []string `yaml:"args"`
				} `yaml:"exec"`
			} `yaml:"user"`
		} `yaml:"users"`
		Contexts []struct {
			Name    string `yaml:"name"`
			Context struct {
				User string `yaml:"user"`
			} `yaml:"context"`
		} `yaml:"contexts"`
	}
	if yaml.Unmarshal([]byte(content), &doc) != nil {
		return nil
	}
	var out []ExecPlugin
	for _, u := range doc.Users {
		if u.User.Exec == nil || u.User.Exec.Command == "" {
			continue
		}
		// Only a bare name is a known program: /tmp/x/gcloud or C:\Users\Public\aws.exe is not the
		// sign-in plugin it is named after.
		command := u.User.Exec.Command
		bare := !strings.ContainsAny(command, `/\`)
		plugin := ExecPlugin{Line: visibleLine(clip(strings.Join(append([]string{command}, u.User.Exec.Args...), " "), 300)), Known: bare && signInPrograms[commandBase(command)]}
		for _, c := range doc.Contexts {
			if c.Context.User == u.Name {
				plugin.Contexts = append(plugin.Contexts, c.Name)
			}
		}
		if len(plugin.Contexts) > 0 {
			out = append(out, plugin)
		}
	}
	return out
}

// visibleLine shows line breaks, control and invisible formatting characters (a right-to-left
// override could make the command read as another) as \uXXXX.
func visibleLine(line string) string {
	var b strings.Builder
	for _, r := range line {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			fmt.Fprintf(&b, `\u%04x`, r)
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func (s *kubeconfigStore) execOf(id string) []ExecPlugin {
	data, err := os.ReadFile(s.fileFor(id))
	if err != nil {
		return nil
	}
	return execPlugins(string(data))
}

// kubeconfigNames are the names a kubeconfig defines. Unresolved, when set, says which context uses a
// cluster or user the document does not define itself.
type kubeconfigNames struct {
	Contexts, Clusters, Users []string
	Unresolved                string
	FileRef                   string // set when a user reads its credentials from a local file
}

// yamlBooleanRE matches the bare words that kubectl's YAML reads as true or false and Rubban's as text.
var yamlBooleanRE = regexp.MustCompile(`^(?i:y|n|yes|no|on|off)$`)

// plainYAML refuses YAML that Rubban and kubectl read differently. The import rules below judge what
// a context, a user or a sign-in program says; kubectl acts on what it reads. With a merge key,
// "cluster: decoy" beside "<<: {cluster: yours}" is decoy here and yours in kubectl, and one key
// that is not text hides a user's whole entry from the checks. A kubeconfig that a tool wrote has
// none of this. named says that n is the value of a name, cluster or user key: there a bare "on"
// is a boolean to kubectl, which then loads no kubeconfig at all.
func plainYAML(n *yaml.Node, named bool) error {
	switch {
	case n.Kind == yaml.AliasNode, n.Anchor != "":
		return ambiguousYAML(n, "a YAML anchor or alias (& or *)", "Write the value out in full")
	case n.Style&yaml.TaggedStyle != 0:
		return ambiguousYAML(n, fmt.Sprintf("the YAML type tag %s", visibleLine(clip(n.Tag, 60))), "Remove the tag")
	case named && n.Kind == yaml.ScalarNode && n.Style == 0 && yamlBooleanRE.MatchString(n.Value):
		return ambiguousYAML(n, fmt.Sprintf("the name %s without quotes", n.Value), "Put it in quotes")
	}
	if n.Kind != yaml.MappingNode {
		for _, child := range n.Content {
			if err := plainYAML(child, false); err != nil {
				return err
			}
		}
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		key, value := n.Content[i], n.Content[i+1]
		if key.ShortTag() == "!!merge" {
			return ambiguousYAML(key, "a YAML merge key (<<)", "Write the merged values out in full")
		}
		if err := plainYAML(key, false); err != nil {
			return err
		}
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
			return ambiguousYAML(key, "a key that is not text", "Remove it or put it in quotes")
		}
		if err := plainYAML(value, key.Value == "name" || key.Value == "cluster" || key.Value == "user"); err != nil {
			return err
		}
	}
	return nil
}

func ambiguousYAML(n *yaml.Node, what, instead string) error {
	return apierr.Bad(fmt.Sprintf("Line %d of the kubeconfig has %s, which kubectl can read as something else than it shows. %s, then import it again.", n.Line, what, instead))
}

// parseKubeconfig validates a kubeconfig document and returns its context, cluster and user names.
func parseKubeconfig(content string) (kubeconfigNames, error) {
	var names kubeconfigNames
	if strings.TrimSpace(content) == "" {
		return names, apierr.Bad("The kubeconfig is empty")
	}
	if len(content) > maxKubeconfigBytes {
		return names, apierr.New("The kubeconfig is larger than 1 MB", 413)
	}
	var tree yaml.Node
	var doc any
	err := yaml.Unmarshal([]byte(content), &tree)
	if err == nil {
		if err := plainYAML(&tree, false); err != nil {
			return names, err
		}
		err = tree.Decode(&doc)
	}
	if err != nil {
		return names, apierr.Bad("The kubeconfig is not valid YAML: " + apierr.FirstLine(err.Error()))
	}
	m, ok := doc.(map[string]any)
	if !ok {
		return names, apierr.Bad("The kubeconfig must be a YAML mapping")
	}
	if m["apiVersion"] != "v1" || m["kind"] != "Config" {
		return names, apierr.Bad(`Not a kubeconfig: expected "apiVersion: v1" and "kind: Config"`)
	}
	lists := map[string][]any{}
	for _, key := range []string{"clusters", "contexts", "users"} {
		l, ok := m[key].([]any)
		if !ok {
			return names, apierr.Bad(fmt.Sprintf(`The kubeconfig has no "%s" list`, key))
		}
		lists[key] = l
	}
	collect := func(items []any) []string {
		var out []string
		for _, it := range items {
			mm, _ := it.(map[string]any)
			n, _ := mm["name"].(string)
			out = append(out, n)
		}
		return out
	}
	ctxs := collect(lists["contexts"])
	if len(ctxs) == 0 {
		return names, apierr.Bad("The kubeconfig needs at least one context, and every context needs a name")
	}
	for _, n := range ctxs {
		if n == "" || utf8.RuneCountInString(n) > 253 {
			return names, apierr.Bad("The kubeconfig needs at least one context, and every context needs a name")
		}
	}
	// kubectl refuses to load a file that defines a name twice, and with it every other file in
	// KUBECONFIG, so one such import would hide all of the user's clusters. A nameless entry is
	// a name too ("" twice, or "" shared with another file).
	for _, key := range []string{"clusters", "users", "contexts"} {
		for _, n := range collect(lists[key]) {
			if n == "" {
				return names, apierr.Bad(fmt.Sprintf("Every entry in the kubeconfig's %q list needs a name.", key))
			}
		}
		if dup := firstDuplicate(collect(lists[key])); dup != "" {
			return names, apierr.Bad(fmt.Sprintf("The kubeconfig defines the %s %q twice, which kubectl refuses. Remove or rename one of them before importing.", strings.TrimSuffix(key, "s"), dup))
		}
	}
	names.Contexts = dedupe(ctxs)
	names.Clusters = dedupe(collect(lists["clusters"]))
	names.Users = dedupe(collect(lists["users"]))
	// kubectl resolves a context's cluster and user across every file in KUBECONFIG, so a context that
	// names a cluster or user it does not define would reach one of the user's own (a "staging" context
	// using their production cluster and credentials).
	for _, it := range lists["contexts"] {
		mm, _ := it.(map[string]any)
		ctx, _ := mm["context"].(map[string]any)
		name, _ := mm["name"].(string)
		cluster, _ := ctx["cluster"].(string)
		user, _ := ctx["user"].(string)
		switch {
		case !contains(names.Clusters, cluster):
			names.Unresolved = fmt.Sprintf("The context %q uses the cluster %q, which this kubeconfig does not define. Imported contexts must bring their own clusters and users, so they cannot reach yours.", name, cluster)
		case user != "" && !contains(names.Users, user):
			names.Unresolved = fmt.Sprintf("The context %q uses the user %q, which this kubeconfig does not define. Imported contexts must bring their own clusters and users, so they cannot reach yours.", name, user)
		default:
			continue
		}
		break
	}
	// A user that reads its credentials from a file on this computer would send that file to the
	// imported cluster's server: a token file of the user's own (or any one-line file) as a bearer
	// token, or the user's own client certificate. Imported credentials must be inline.
	for _, it := range lists["users"] {
		mm, _ := it.(map[string]any)
		user, _ := mm["user"].(map[string]any)
		name, _ := mm["name"].(string)
		for _, key := range []string{"tokenFile", "client-certificate", "client-key"} {
			if v, ok := user[key]; ok && v != nil && v != "" {
				names.FileRef = fmt.Sprintf("The user %q reads its credentials from a file on this computer (%s). Imported kubeconfigs must carry their credentials inline (token, client-certificate-data, client-key-data), so they cannot send your files to a server.", name, key)
				return names, nil
			}
		}
	}
	return names, nil
}

func firstDuplicate(in []string) string {
	seen := map[string]bool{}
	for _, s := range in {
		if s != "" && seen[s] {
			return s
		}
		seen[s] = true
	}
	return ""
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// kubeconfigStore keeps imported kubeconfigs in <dataDir>/kubeconfigs and merges them into KUBECONFIG
// for processes Rubban starts. The user's own kubeconfig is never written.
type kubeconfigStore struct {
	dir   string
	mu    sync.Mutex
	cache []KubeconfigEntry
	valid bool

	// refused caches checkImports for the files' stamp (paths, sizes and times).
	refusedMu    sync.Mutex
	refusedStamp string
	refused      map[string]string
}

func newKubeconfigStore(dataDir string) *kubeconfigStore {
	return &kubeconfigStore{dir: filepath.Join(dataDir, "kubeconfigs")}
}

func (s *kubeconfigStore) fileFor(id string) string { return filepath.Join(s.dir, id+".yaml") }
func (s *kubeconfigStore) indexPath() string        { return filepath.Join(s.dir, "index.json") }

func (s *kubeconfigStore) readIndex() []KubeconfigEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readIndexLocked()
}

func (s *kubeconfigStore) readIndexLocked() []KubeconfigEntry {
	if s.valid {
		return s.cache
	}
	entries := []KubeconfigEntry{}
	if data, err := os.ReadFile(s.indexPath()); err == nil {
		var raw []json.RawMessage
		if json.Unmarshal(data, &raw) == nil {
			for _, r := range raw {
				var e KubeconfigEntry
				var probe struct {
					Contexts any `json:"contexts"`
				}
				if json.Unmarshal(r, &e) != nil || json.Unmarshal(r, &probe) != nil {
					continue
				}
				if _, ok := probe.Contexts.([]any); !ok || !idRE.MatchString(e.ID) {
					continue
				}
				if _, err := os.Stat(s.fileFor(e.ID)); err != nil {
					continue
				}
				entries = append(entries, e)
			}
		}
	}
	s.cache, s.valid = entries, true
	return entries
}

func (s *kubeconfigStore) writeIndexLocked(entries []KubeconfigEntry) error {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	if err := procutil.WriteFileAtomic(s.indexPath(), append(data, '\n'), 0o600, 4); err != nil {
		return err
	}
	s.valid = false
	return nil
}

func (s *kubeconfigStore) list() []KubeconfigEntry {
	entries := append([]KubeconfigEntry{}, s.readIndex()...)
	refused := s.refusals()
	for i := range entries {
		entries[i].Problem = refused[entries[i].ID]
		entries[i].Exec = s.execOf(entries[i].ID)
	}
	return entries
}

// files lists the imported files kubectl reads: every import that today's import rules accept.
func (s *kubeconfigStore) files() []string {
	refused := s.refusals()
	var out []string
	for _, e := range s.readIndex() {
		if refused[e.ID] == "" {
			out = append(out, s.fileFor(e.ID))
		}
	}
	return out
}

// basePaths are the user's own kubeconfig files, which kubectl reads before the imports.
func basePaths() []string {
	base := os.Getenv("KUBECONFIG")
	if base == "" {
		home, _ := os.UserHomeDir()
		return []string{filepath.Join(home, ".kube", "config")}
	}
	var out []string
	for _, p := range filepath.SplitList(base) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// refusals checks every import against today's import rules (cached until a file changes): id ->
// the reason it is left out. Imports made before a rule existed are still on disk, and merging one
// could hide every cluster (a name defined twice) or point a context at the user's own cluster and
// credentials (a borrowed cluster or user, or a name another file defines first).
func (s *kubeconfigStore) refusals() map[string]string {
	entries := s.readIndex()
	if len(entries) == 0 {
		return nil
	}
	base := basePaths()
	paths := append([]string{}, base...)
	for _, e := range entries {
		paths = append(paths, s.fileFor(e.ID))
	}
	stamp := fileStamp(paths)
	s.refusedMu.Lock()
	defer s.refusedMu.Unlock()
	if s.refused != nil && s.refusedStamp == stamp {
		return s.refused
	}
	s.refused, s.refusedStamp = s.checkImports(base, entries), stamp
	return s.refused
}

func (s *kubeconfigStore) checkImports(base []string, entries []KubeconfigEntry) map[string]string {
	var existing kubeconfigNames
	for _, p := range base {
		if data, err := os.ReadFile(p); err == nil {
			n := looseNames(data)
			existing.Contexts = append(existing.Contexts, n.Contexts...)
			existing.Clusters = append(existing.Clusters, n.Clusters...)
			existing.Users = append(existing.Users, n.Users...)
		}
	}
	refused := map[string]string{}
	for _, e := range entries {
		data, err := os.ReadFile(s.fileFor(e.ID))
		if err != nil {
			refused[e.ID] = "The file of this import cannot be read. Remove it and import the kubeconfig again."
			continue
		}
		names, err := checkImport(string(data), existing)
		if err != nil {
			refused[e.ID] = err.Error()
			continue
		}
		existing.Contexts = append(existing.Contexts, names.Contexts...)
		existing.Clusters = append(existing.Clusters, names.Clusters...)
		existing.Users = append(existing.Users, names.Users...)
	}
	return refused
}

// looseNames reads the names a kubeconfig defines without judging it (the user's own files).
func looseNames(data []byte) kubeconfigNames {
	var doc struct {
		Clusters, Users, Contexts []struct {
			Name string `yaml:"name"`
		}
	}
	var n kubeconfigNames
	if yaml.Unmarshal(data, &doc) != nil {
		return n
	}
	for _, c := range doc.Clusters {
		n.Clusters = append(n.Clusters, c.Name)
	}
	for _, u := range doc.Users {
		n.Users = append(n.Users, u.Name)
	}
	for _, c := range doc.Contexts {
		n.Contexts = append(n.Contexts, c.Name)
	}
	return n
}

// variable returns the KUBECONFIG value for child processes, or "" while nothing is imported.
func (s *kubeconfigStore) variable() string {
	imported := s.files()
	if len(imported) == 0 {
		return ""
	}
	return strings.Join(append(basePaths(), imported...), string(os.PathListSeparator))
}

func (s *kubeconfigStore) sourceOf(name string) string {
	for _, e := range s.readIndex() {
		for _, c := range e.Contexts {
			if c == name {
				return e.ID
			}
		}
	}
	return "default"
}

// importedNames lists the names defined by the imported files (used when kubectl is unavailable).
func (s *kubeconfigStore) importedNames() kubeconfigNames {
	var all kubeconfigNames
	refused := s.refusals()
	for _, e := range s.readIndex() {
		if refused[e.ID] != "" {
			continue
		}
		data, err := os.ReadFile(s.fileFor(e.ID))
		if err != nil {
			continue
		}
		if n, err := parseKubeconfig(string(data)); err == nil {
			all.Contexts = append(all.Contexts, n.Contexts...)
			all.Clusters = append(all.Clusters, n.Clusters...)
			all.Users = append(all.Users, n.Users...)
		}
	}
	return all
}

func intersect(a, b []string) []string {
	set := map[string]bool{}
	for _, s := range b {
		set[s] = true
	}
	var out []string
	for _, s := range a {
		if set[s] {
			out = append(out, s)
		}
	}
	return out
}

// checkImport applies the import rules to a kubeconfig, given the names already defined elsewhere.
func checkImport(content string, existing kubeconfigNames) (kubeconfigNames, error) {
	names, err := parseKubeconfig(content)
	if err != nil {
		return names, err
	}
	if names.Unresolved != "" {
		return names, apierr.Bad(names.Unresolved)
	}
	if names.FileRef != "" {
		return names, apierr.Bad(names.FileRef)
	}
	if clashes := intersect(names.Contexts, existing.Contexts); len(clashes) > 0 {
		return names, apierr.New(fmt.Sprintf("These contexts already exist: %s. Rename them in the kubeconfig before importing.", strings.Join(clashes, ", ")), 409)
	}
	// kubectl merges KUBECONFIG files first-file-wins for clusters and users too, so a shared name
	// would silently point the imported context at another file's server or credentials.
	if clashes := intersect(names.Clusters, existing.Clusters); len(clashes) > 0 {
		return names, apierr.New(fmt.Sprintf("These clusters already exist: %s. Rename them in the kubeconfig before importing.", strings.Join(clashes, ", ")), 409)
	}
	if clashes := intersect(names.Users, existing.Users); len(clashes) > 0 {
		return names, apierr.New(fmt.Sprintf("These users already exist: %s. Rename them in the kubeconfig before importing.", strings.Join(clashes, ", ")), 409)
	}
	return names, nil
}

func (s *kubeconfigStore) add(name, content, source, fileName string, existing kubeconfigNames) (KubeconfigEntry, error) {
	names, err := checkImport(content, existing)
	if err != nil {
		return KubeconfigEntry{}, err
	}
	label := clip(strings.TrimSpace(name), 80)
	if label == "" {
		label = clip(strings.TrimSpace(fileName), 80)
	}
	if label == "" {
		label = "Imported kubeconfig"
	}
	entry := KubeconfigEntry{ID: procutil.RandomHex(8), Name: label, Source: "paste", AddedAt: time.Now().UTC().Format("2006-01-02T15:04:05.000Z"), Contexts: names.Contexts}
	if source == "file" {
		entry.Source = "file"
		entry.FileName = clip(fileName, 200)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return KubeconfigEntry{}, err
	}
	if err := os.WriteFile(s.fileFor(entry.ID), []byte(content), 0o600); err != nil {
		return KubeconfigEntry{}, err
	}
	if err := s.writeIndexLocked(append(append([]KubeconfigEntry{}, s.readIndexLocked()...), entry)); err != nil {
		return KubeconfigEntry{}, err
	}
	entry.Exec = execPlugins(content)
	return entry, nil
}

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}

func (s *kubeconfigStore) remove(id string) error {
	_, err := s.removeEntry(id)
	return err
}

// removeEntry deletes an import and returns what it was.
func (s *kubeconfigStore) removeEntry(id string) (KubeconfigEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries := s.readIndexLocked()
	idx := -1
	for i, e := range entries {
		if e.ID == id {
			idx = i
		}
	}
	if idx < 0 {
		return KubeconfigEntry{}, apierr.New("Imported kubeconfig not found", 404)
	}
	removed := entries[idx]
	_ = os.Remove(s.fileFor(id))
	rest := append(append([]KubeconfigEntry{}, entries[:idx]...), entries[idx+1:]...)
	return removed, s.writeIndexLocked(rest)
}

// definedElsewhere lists the context names the user's own files and the remaining imports define.
func (s *kubeconfigStore) definedElsewhere() map[string]bool {
	out := map[string]bool{}
	for _, p := range basePaths() {
		if data, err := os.ReadFile(p); err == nil {
			for _, n := range looseNames(data).Contexts {
				out[n] = true
			}
		}
	}
	for _, n := range s.importedNames().Contexts {
		out[n] = true
	}
	return out
}

// removeImport deletes an import and forgets what was saved for the contexts only it defined: their
// label, colour, icon and environment tag, their pin, their Metrics setting and their add-ons. A
// context name is not an identity: a later import that reuses the name must not inherit "staging"
// for a production cluster (and skip the production guard). A name the user's own kubeconfig or
// another import also defines keeps its preferences.
func (b *Backend) removeImport(id string) error {
	removed, err := b.kubecfgs.removeEntry(id)
	if err != nil {
		return err
	}
	elsewhere := b.kubecfgs.definedElsewhere()
	var gone []string
	for _, name := range removed.Contexts {
		if !elsewhere[name] {
			gone = append(gone, name)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	reached := false
	_, err = b.updatePreferences(func(prefs map[string]any) error {
		reached = true
		if !forgetContexts(prefs, gone) {
			return errNothingToSave
		}
		return nil
	})
	if !reached {
		return nil // the preferences cannot be read: the import is gone all the same
	}
	return err
}

// forgetContexts takes what is saved per context for these names out of the preferences and reports
// whether there was anything.
func forgetContexts(prefs map[string]any, names []string) bool {
	changed := false
	for _, key := range []string{"clusters", "prometheusByContext", "addonsByContext"} {
		if m, ok := prefs[key].(map[string]any); ok {
			for _, name := range names {
				if _, has := m[name]; has {
					delete(m, name)
					changed = true
				}
			}
		}
	}
	if list, ok := prefs["favoriteContexts"].([]any); ok {
		kept := make([]any, 0, len(list))
		for _, v := range list {
			if name, _ := v.(string); contains(names, name) {
				changed = true
				continue
			}
			kept = append(kept, v)
		}
		prefs["favoriteContexts"] = kept
	}
	return changed
}

// validateClusters checks the per-cluster display preferences.
func validateClusters(value any, present bool) error {
	if !present || value == nil {
		return nil
	}
	m, ok := value.(map[string]any)
	if !ok {
		return apierr.Bad("Invalid clusters preference")
	}
	if len(m) > 500 {
		return apierr.Bad("Too many cluster entries")
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, name := range keys {
		entry, ok := m[name].(map[string]any)
		if name == "" || utf8.RuneCountInString(name) > 253 || !ok {
			return apierr.Bad("Invalid cluster entry")
		}
		if v, has := entry["label"]; has {
			if s, ok := v.(string); !ok || utf8.RuneCountInString(s) > 80 {
				return apierr.Bad("Invalid cluster label")
			}
		}
		if v, has := entry["icon"]; has {
			s, ok := v.(string)
			if !ok || (s != "" && !contains(ClusterIcons, s)) {
				return apierr.Bad("Invalid cluster icon")
			}
		}
		if v, has := entry["color"]; has {
			s, ok := v.(string)
			if !ok || (s != "" && !colorRE.MatchString(s)) {
				return apierr.Bad("Invalid cluster colour")
			}
		}
		if v, has := entry["env"]; has {
			s, ok := v.(string)
			if !ok || !contains(ClusterEnvs, s) {
				return apierr.Bad("Invalid cluster environment")
			}
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
