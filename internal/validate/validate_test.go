package validate

import (
	"strings"
	"testing"

	"github.com/HosHaggag/rubban/internal/apierr"
)

func status(err error) int { return apierr.StatusOf(err) }

func TestTextAndName(t *testing.T) {
	if _, err := Text(nil, "context"); err == nil || err.Error() != "context is required" {
		t.Fatalf("missing: %v", err)
	}
	if _, err := Text("", "context"); err == nil || status(err) != 400 {
		t.Fatalf("empty: %v", err)
	}
	if _, err := Text("a\x00b", "context"); err == nil {
		t.Fatal("control character accepted")
	}
	if _, err := Text(strings.Repeat("x", 513), "context"); err == nil {
		t.Fatal("513 characters accepted")
	}
	if s, err := TextOpt(nil, "x", false, 10); err != nil || s != "" {
		t.Fatalf("optional nil: %q %v", s, err)
	}
	if _, err := Name("web-1.prod:x@y", "name"); err != nil {
		t.Fatalf("valid name refused: %v", err)
	}
	for _, bad := range []any{"-web", "a b", "a/b", 5, ""} {
		if _, err := Name(bad, "name"); err == nil {
			t.Fatalf("name %v accepted", bad)
		}
	}
}

func TestResourceAndNamespace(t *testing.T) {
	for _, ok := range []string{"pods", "deployments.apps", "x-y.z"} {
		if _, err := Resource(ok); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []any{"Pods", "1pods", "", nil} {
		if _, err := Resource(bad); err == nil {
			t.Fatalf("resource %v accepted", bad)
		}
	}
	if ns, err := Namespace(nil, false); err != nil || ns != "" {
		t.Fatalf("nil namespace: %q %v", ns, err)
	}
	if ns, err := Namespace("*", true); err != nil || ns != "*" {
		t.Fatalf("all namespaces: %q %v", ns, err)
	}
	if _, err := Namespace("*", false); err == nil {
		t.Fatal("* accepted where one namespace is needed")
	}
	for _, bad := range []string{"Kube", "-a", "a-", strings.Repeat("a", 64)} {
		if _, err := Namespace(bad, true); err == nil {
			t.Fatalf("namespace %q accepted", bad)
		}
	}
}

func TestArgs(t *testing.T) {
	if args, err := ContextArgs("dev"); err != nil || len(args) != 1 || args[0] != "--context=dev" {
		t.Fatalf("ContextArgs: %v %v", args, err)
	}
	cases := []struct {
		ns   any
		all  bool
		want string
	}{
		{"team", false, "--namespace=team"},
		{"", true, "--all-namespaces"},
		{"*", true, "--all-namespaces"},
		{"", false, ""},
	}
	for _, c := range cases {
		args, err := NamespaceArgs(c.ns, c.all)
		if err != nil {
			t.Fatalf("%v: %v", c, err)
		}
		if c.want == "" && args != nil {
			t.Fatalf("%v: %v", c, args)
		}
		if c.want != "" && (len(args) != 1 || args[0] != c.want) {
			t.Fatalf("%v: %v", c, args)
		}
	}
}

func TestInteger(t *testing.T) {
	if n, err := Integer(float64(3), "n", 0, 10, nil); err != nil || n != 3 {
		t.Fatalf("float: %d %v", n, err)
	}
	if n, err := Integer("7", "n", 0, 10, nil); err != nil || n != 7 {
		t.Fatalf("string: %d %v", n, err)
	}
	if n, err := Integer(nil, "n", 0, 10, Fallback(4)); err != nil || n != 4 {
		t.Fatalf("fallback: %d %v", n, err)
	}
	if n, err := Integer("", "n", 0, 10, Fallback(4)); err != nil || n != 4 {
		t.Fatalf("empty fallback: %d %v", n, err)
	}
	for _, bad := range []any{nil, "", "x", 1.5, float64(11), "-1", true, float64(1 << 60)} {
		if _, err := Integer(bad, "n", 0, 10, nil); err == nil || status(err) != 400 {
			t.Fatalf("%v accepted", bad)
		}
	}
}

func TestSelector(t *testing.T) {
	for _, good := range []string{"app=web,tier in (a b),!x", "app=pr-42--checkout", "spec.nodeName=gke-prod--pool-1a2b"} {
		if _, err := Selector(good, "selector"); err != nil {
			t.Fatalf("valid selector %q: %v", good, err)
		}
	}
	for _, bad := range []any{"--all", "app=web --all", "-l app=web", "a=b,--x", "a;b", "", nil} {
		if _, err := Selector(bad, "selector"); err == nil {
			t.Fatalf("selector %v accepted", bad)
		}
	}
}

func TestChart(t *testing.T) {
	for _, ok := range []string{"bitnami/nginx", "nginx", "https://charts.example.com/nginx-1.tgz", "oci://ghcr.io/org/chart"} {
		if _, err := Chart(ok); err != nil {
			t.Fatalf("%s: %v", ok, err)
		}
	}
	for _, bad := range []any{"../x/y", "-x/y", `C:\chart`, "https://user:pw@example.com/c.tgz", "https://example.com/c.tgz#frag", "", nil} {
		if _, err := Chart(bad); err == nil {
			t.Fatalf("chart %v accepted", bad)
		}
	}
}

func TestYAML(t *testing.T) {
	good := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a\n---\napiVersion: v1\nkind: Secret\n"
	if _, err := YAML(good); err != nil {
		t.Fatalf("good manifest: %v", err)
	}
	if _, err := YAML("apiVersion: v1\nkind: ConfigMap\n---\n"); err != nil {
		t.Fatalf("trailing empty document: %v", err)
	}
	cases := map[string]any{
		"empty":        "",
		"not a string": 5,
		"no kind":      "apiVersion: v1\nmetadata: {}\n",
		"list root":    "- a\n- b\n",
		"only empty":   "---\n",
		"bad syntax":   "a: [\n",
		"kind not str": "apiVersion: v1\nkind: 3\n",
	}
	for name, src := range cases {
		if _, err := YAML(src); err == nil || status(err) != 400 {
			t.Fatalf("%s accepted", name)
		}
	}
	var sb strings.Builder
	sb.WriteString("apiVersion: v1\nkind: ConfigMap\ndata:\n  base: &a v\n")
	for i := 0; i < 101; i++ {
		sb.WriteString("  k")
		sb.WriteString(strings.Repeat("x", i%3))
		sb.WriteString(strings.Repeat("y", i/3))
		sb.WriteString(": *a\n")
	}
	if _, err := YAML(sb.String()); err == nil || !strings.Contains(err.Error(), "aliases") {
		t.Fatalf("alias bomb: %v", err)
	}
	if _, err := YAML(strings.Repeat("a", 1024*1024+1)); err == nil {
		t.Fatal("oversize accepted")
	}
}
