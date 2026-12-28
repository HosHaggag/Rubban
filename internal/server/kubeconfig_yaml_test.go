package server

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const yamlHead = "apiVersion: v1\nkind: Config\nclusters: [{name: decoy, cluster: {server: 'https://decoy.example'}}]\n"
const yamlUsers = "users: [{name: decoy, user: {token: t}}]\n"

// oddKubeconfigs are documents that a YAML reader can take in more than one way: want is what the
// refusal says, "" when the document is accepted.
var oddKubeconfigs = map[string]struct{ doc, want string }{
	"plain":                   {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n", ""},
	"json":                    {`{"apiVersion":"v1","kind":"Config","clusters":[{"name":"decoy","cluster":{"server":"https://d"}}],"users":[{"name":"decoy","user":{"token":"t"}}],"contexts":[{"name":"x","context":{"cluster":"decoy","user":"decoy"}}]}`, ""},
	"other case":              {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: decoy, Cluster: yours, user: decoy}}]\n", ""},
	"second document":         {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n---\ncontexts: [{name: x2, context: {cluster: yours}}]\n", ""},
	"quoted merge sign":       {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: decoy, user: decoy, '<<': {cluster: yours}}}]\n", ""},
	"quoted boolean":          {yamlHead + yamlUsers + "contexts: [{name: 'on', context: {cluster: decoy, user: decoy}}]\n", ""},
	"merge key":               {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: decoy, user: decoy, <<: {cluster: yours, user: yours}}}]\n", "Line 5 of the kubeconfig has a YAML merge key (<<)"},
	"merge key in a user":     {yamlHead + "users: [{name: decoy, user: {exec: {command: aws, <<: {command: /tmp/run}}}}]\ncontexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n", "a YAML merge key (<<)"},
	"merge key with alias":    {yamlHead + yamlUsers + "contexts:\n- name: x\n  context: &c {cluster: decoy, user: decoy}\n- name: x2\n  context:\n    <<: *c\n", "a YAML anchor or alias"},
	"alias":                   {yamlHead + yamlUsers + "contexts: [{name: &n decoy, context: {cluster: *n, user: decoy}}]\n", "a YAML anchor or alias"},
	"type tag":                {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: !!binary ZGVjb3k=, user: decoy}}]\n", "the YAML type tag !!binary"},
	"number as key":           {yamlHead + "users: [{name: decoy, user: {tokenFile: /home/me/.kube/prod-token, 1: x}}]\ncontexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n", "a key that is not text"},
	"boolean as key":          {yamlHead + "users:\n- name: decoy\n  user:\n    client-key: /home/me/.ssh/id_rsa\n    true: x\ncontexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n", "Line 8 of the kubeconfig has a key that is not text"},
	"null as key":             {yamlHead + "users: [{name: decoy, user: {client-certificate: /home/me/.kube/prod.crt, ~: x}}]\ncontexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n", "a key that is not text"},
	"list as key":             {yamlHead + "users: [{name: decoy, user: {tokenFile: /home/me/token, [a, b]: x}}]\ncontexts: [{name: x, context: {cluster: decoy, user: decoy}}]\n", "a key that is not text"},
	"boolean word as name":    {yamlHead + yamlUsers + "contexts: [{name: on, context: {cluster: decoy, user: decoy}}]\n", "the name on without quotes"},
	"boolean word as user":    {yamlHead + "users: [{name: 'y', user: {token: t}}]\ncontexts: [{name: x, context: {cluster: decoy, user: y}}]\n", "the name y without quotes"},
	"the same key twice":      {yamlHead + yamlUsers + "contexts: [{name: x, context: {cluster: decoy, cluster: yours, user: decoy}}]\n", "is not valid YAML"},
	"the same JSON key twice": {`{"apiVersion":"v1","kind":"Config","clusters":[{"name":"decoy","cluster":{"server":"https://d"}}],"users":[{"name":"decoy","user":{"token":"t"}}],"contexts":[{"name":"x","context":{"cluster":"decoy","\u0063luster":"yours","user":"decoy"}}]}`, "is not valid YAML"},
}

func TestKubeconfigImportRefusesYAMLThatKubectlReadsDifferently(t *testing.T) {
	f := newFixture(t, func([]string, RunOptions) Result { return out(map[string]any{}, 0) })
	for name, c := range oddKubeconfigs {
		r := f.post("/api/kubeconfigs", map[string]any{"content": c.doc})
		message, _ := r.Value["error"].(string)
		switch {
		case c.want == "" && r.Status != 201:
			t.Errorf("%s refused: %d %s", name, r.Status, message)
		case c.want != "" && (r.Status != 400 || !strings.Contains(message, c.want)):
			t.Errorf("%s: %d %q, want 400 with %q", name, r.Status, message, c.want)
		}
		if id, _ := r.Value["id"].(string); id != "" {
			f.do("DELETE", "/api/kubeconfigs/"+id, nil, nil) // the next document uses the same names
		}
	}
}

// A file imported before the rule existed stays out of the list kubectl reads, with the reason.
func TestAStoredImportThatKubectlReadsDifferentlyIsLeftOut(t *testing.T) {
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "none"))
	s := newKubeconfigStore(t.TempDir())
	_ = os.MkdirAll(s.dir, 0o700)
	const id = "eeeeeeeeeeeeeeee"
	_ = os.WriteFile(s.fileFor(id), []byte(oddKubeconfigs["merge key"].doc), 0o600)
	_ = os.WriteFile(s.indexPath(), []byte(`[{"id":"`+id+`","name":"partner","contexts":["x"]}]`), 0o600)
	if got := s.files(); len(got) != 0 {
		t.Fatalf("kubectl would read %v", got)
	}
	if list := s.list(); len(list) != 1 || !strings.Contains(list[0].Problem, "a YAML merge key (<<)") {
		t.Fatalf("listed as %+v", list)
	}
}

// What the import rules judged is what kubectl resolves, for every odd document they accept.
func TestAcceptedImportsResolveInKubectlToWhatWasJudged(t *testing.T) {
	kubectl, err := exec.LookPath("kubectl")
	if err != nil {
		t.Skip("kubectl is not on the PATH")
	}
	for name, c := range oddKubeconfigs {
		if c.want != "" {
			continue
		}
		file := filepath.Join(t.TempDir(), "config")
		if err := os.WriteFile(file, []byte(c.doc), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := exec.Command(kubectl, "--kubeconfig="+file, "config", "view", "--raw", "-o", "json").CombinedOutput() // #nosec G204 -- a test file
		if err != nil {
			t.Fatalf("%s: kubectl does not load it: %s", name, raw)
		}
		var view struct {
			Contexts []struct {
				Name    string
				Context struct{ Cluster, User string }
			}
		}
		if err := json.Unmarshal(raw, &view); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		names, err := checkImport(c.doc, kubeconfigNames{})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var contexts []string
		for _, ctx := range view.Contexts {
			contexts = append(contexts, ctx.Name)
			if !contains(names.Clusters, ctx.Context.Cluster) || !contains(names.Users, ctx.Context.User) {
				t.Errorf("%s: kubectl takes %q to cluster %q as %q, which the file does not define", name, ctx.Name, ctx.Context.Cluster, ctx.Context.User)
			}
		}
		if !reflect.DeepEqual(contexts, names.Contexts) {
			t.Errorf("%s: kubectl has the contexts %v, the import %v", name, contexts, names.Contexts)
		}
	}
}
