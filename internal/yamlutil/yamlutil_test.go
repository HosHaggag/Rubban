package yamlutil

import (
	"strings"
	"testing"
)

func TestObjectYAMLOrder(t *testing.T) {
	got, err := ObjectYAML([]byte(`{"spec":{"b":1,"a":[1,2]},"metadata":{"name":"x"},"kind":"Pod","apiVersion":"v1","status":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := "apiVersion: v1\nkind: Pod\nmetadata:\n  name: x\nspec:\n  b: 1\n  a:\n    - 1\n    - 2\nstatus: {}\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestObjectYAMLScalars(t *testing.T) {
	got, err := ObjectYAML([]byte(`{"kind":"X","data":{"n":9007199254740993,"f":1.5,"b":true,"z":null,"s":"1"}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"  n: 9007199254740993\n", "  f: 1.5\n", "  b: true\n", "  z: null\n", "  s: \"1\"\n"} {
		if !strings.Contains(got, line) {
			t.Fatalf("missing %q in:\n%s", line, got)
		}
	}
	if !strings.HasPrefix(got, "kind: X\n") {
		t.Fatalf("kind not first:\n%s", got)
	}
}

func TestObjectYAMLErrors(t *testing.T) {
	if _, err := ObjectYAML([]byte(`{"a":]`)); err == nil {
		t.Fatal("malformed JSON accepted")
	}
	if got, err := ObjectYAML([]byte(`[1,2]`)); err != nil || got != "- 1\n- 2\n" {
		t.Fatalf("list root: %q %v", got, err)
	}
}
