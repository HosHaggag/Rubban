package kobj

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/HosHaggag/rubban/internal/apierr"
)

func TestAccessorsNeverPanic(t *testing.T) {
	if StrOf(nil) != "" || StrOf(3) != "" || StrOf("x") != "x" {
		t.Fatal("StrOf")
	}
	if ObjOf(nil) != nil || ObjOf("x") != nil || ObjOf(Obj{"a": 1})["a"] != 1 {
		t.Fatal("ObjOf")
	}
	if ListOf(nil) != nil || ListOf(Obj{}) != nil || len(ListOf([]any{1, 2})) != 2 {
		t.Fatal("ListOf")
	}
	if ObjOf(nil)["missing"] != nil {
		t.Fatal("nil object lookup")
	}
}

func TestParseJSONKeepsNumbersExactAndTreatsEmptyAsObject(t *testing.T) {
	v, err := ParseJSON(`{"n": 12345678901234567890}`, "kubectl")
	if err != nil {
		t.Fatal(err)
	}
	if n, ok := ObjOf(v)["n"].(json.Number); !ok || n.String() != "12345678901234567890" {
		t.Fatalf("number = %#v", ObjOf(v)["n"])
	}
	o, err := ParseObject("  \n", "kubectl")
	if err != nil || len(o) != 0 {
		t.Fatalf("empty: %v %v", o, err)
	}
	if _, err := ParseJSON("{", "helm"); err == nil || apierr.StatusOf(err) != 502 || err.Error() != "helm returned invalid JSON" {
		t.Fatalf("invalid: %v", err)
	}
	if _, err := ParseObject("[1]", "helm"); err == nil || apierr.StatusOf(err) != 502 {
		t.Fatalf("list as object: %v", err)
	}
}

func TestRedactSecret(t *testing.T) {
	item := Obj{
		"metadata":   Obj{"name": "s", "annotations": Obj{LastApplied: "{...}", "keep": "yes"}},
		"data":       Obj{"b": "x", "a": "y"},
		"stringData": Obj{"a": "z", "c": "w"},
		"type":       "Opaque",
	}
	safe := RedactSecret(item)
	if _, ok := safe["data"]; ok {
		t.Fatal("data kept")
	}
	if _, ok := safe["stringData"]; ok {
		t.Fatal("stringData kept")
	}
	if !reflect.DeepEqual(safe["dataKeys"], []any{"a", "b", "c"}) {
		t.Fatalf("dataKeys = %v", safe["dataKeys"])
	}
	ann := ObjOf(ObjOf(safe["metadata"])["annotations"])
	if _, ok := ann[LastApplied]; ok || ann["keep"] != "yes" {
		t.Fatalf("annotations = %v", ann)
	}
	if ObjOf(item["metadata"])["annotations"].(Obj)[LastApplied] == nil {
		t.Fatal("input was modified")
	}
	if safe["type"] != "Opaque" {
		t.Fatal("other fields lost")
	}
	list := RedactSecretList(Obj{"kind": "SecretList", "items": []any{item, "junk"}})
	if list["kind"] != "SecretList" || len(ListOf(list["items"])) != 1 {
		t.Fatalf("list = %v", list)
	}
	if _, ok := RedactSecret(Obj{"metadata": Obj{"name": "s"}})["dataKeys"]; ok {
		t.Fatal("dataKeys present for a secret without data")
	}
}

func TestNamesAndDeepCopy(t *testing.T) {
	doc := Obj{"contexts": []any{Obj{"name": "a"}, Obj{"name": ""}, "x", Obj{"name": "b"}}}
	if got := Names(doc, "contexts"); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("Names = %v", got)
	}
	src := Obj{"list": []any{Obj{"k": "v"}}, "n": 1}
	cp := DeepCopy(src).(Obj)
	ListOf(cp["list"])[0].(Obj)["k"] = "changed"
	if ListOf(src["list"])[0].(Obj)["k"] != "v" {
		t.Fatal("DeepCopy shares nested maps")
	}
	if DeepCopy("s") != "s" || DeepCopy(nil) != nil {
		t.Fatal("scalars")
	}
}
