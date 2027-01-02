package code_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The coding layer and the harness should be usable without an operating
// system. Native capabilities belong in the filesystem and process adapters.
func TestAgentUsesHostInterfaces(t *testing.T) {
	for _, root := range []string{".", "../harness", "../acp/server"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				// The embedded skills are user-facing files. Shell and LSP
				// are the adapters that start native programs.
				switch filepath.ToSlash(path) {
				case "skills", "../harness/tool/shell", "../harness/tool/lsp":
					return fs.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			for _, dependency := range file.Imports {
				name, err := strconv.Unquote(dependency.Path.Value)
				if err != nil {
					return err
				}
				switch {
				case name == "path/filepath":
					checkPathOperations(t, fset, file, dependency)
				case name == "os", name == "os/exec", name == "syscall", name == "io/ioutil", strings.HasPrefix(name, "golang.org/x/sys/"):
					t.Errorf("%s imports %s directly; use the host interfaces", path, name)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

// Joining and cleaning paths is safe. Some filepath functions also read
// the native filesystem or the process's current working directory.
func checkPathOperations(t *testing.T, fset *token.FileSet, file *ast.File, dependency *ast.ImportSpec) {
	name := "filepath"
	if dependency.Name != nil {
		name = dependency.Name.Name
		if name == "." {
			t.Errorf("%s uses a dot import of path/filepath", fset.Position(dependency.Pos()))
		}
	}
	for selector := range ast.Preorder(file) {
		expr, ok := selector.(*ast.SelectorExpr)
		if !ok {
			continue
		}
		if pkg, ok := expr.X.(*ast.Ident); ok && pkg.Name == name {
			switch expr.Sel.Name {
			case "Abs", "EvalSymlinks", "Glob", "Walk", "WalkDir":
				t.Errorf("%s uses filepath.%s directly; use the supplied filesystem", fset.Position(expr.Pos()), expr.Sel.Name)
			}
		}
	}
}
