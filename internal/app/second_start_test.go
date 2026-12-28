package app

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

// Starting Rubban while it is open ends inside application.New, which hands over to the open one.
// Everything before that call runs in the second process while the first one is using the data
// folder, so it has to be the first thing run() does. The shell is only built for Windows and macOS:
// this reads its source.
func TestASecondStartHandsOverBeforeItTouchesTheDataFolder(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "run_desktop.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "run" {
			continue
		}
		var calls []string
		ast.Inspect(fn.Body.List[0], func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok {
						calls = append(calls, pkg.Name+"."+sel.Sel.Name)
					}
				}
			}
			return true
		})
		if len(calls) == 0 || calls[0] != "application.New" {
			t.Fatalf("run() starts with %v, not with application.New", calls)
		}
		var single bool
		ast.Inspect(fn.Body.List[0], func(n ast.Node) bool {
			if kv, ok := n.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "SingleInstance" {
					single = true
				}
			}
			return true
		})
		if !single {
			t.Fatal("application.New no longer asks for a single instance")
		}
		return
	}
	t.Fatal("run_desktop.go has no run()")
}
