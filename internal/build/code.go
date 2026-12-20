package build

import (
	"bytes"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/printer"
	"go/scanner"
	"go/token"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

var goFileName = regexp.MustCompile(`^[a-z][a-z0-9_]*\.go$`)

// forbiddenImports would let generated code start programs or get around Go's
// memory safety. Building runs this code on the user's computer.
var forbiddenImports = []string{"C", "os/exec", "plugin", "syscall", "unsafe"}

// checkFile checks one file written by the AI and returns it formatted.
func checkFile(p *spec.Project, f *spec.Feature, name, content string) (string, error) {
	switch {
	case !goFileName.MatchString(name):
		return "", fmt.Errorf("%q is not a valid file name; use lowercase letters, digits and underscores, ending in .go, without a folder", name)
	case name == depsName:
		return "", fmt.Errorf("%s is written by the compiler; put your code in another file", depsName)
	case strings.HasSuffix(name, "_test.go"):
		return "", fmt.Errorf("%s: do not write tests; the examples in the spec are the tests", name)
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, name, content, parser.ParseComments)
	if err != nil {
		var list scanner.ErrorList
		if errors.As(err, &list) {
			var lines []string
			for _, e := range list {
				lines = append(lines, e.Error())
			}
			return "", errors.New(strings.Join(lines, "\n"))
		}
		return "", err
	}
	if file.Name.Name != f.Package() {
		return "", fmt.Errorf("%s: the package must be %s, not %s", name, f.Package(), file.Name.Name)
	}
	for _, imp := range file.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if err := checkImport(p, f, path); err != nil {
			return "", fmt.Errorf("%s: %w", fset.Position(imp.Pos()), err)
		}
	}
	code, err := format.Source([]byte(content))
	if err != nil {
		return "", err
	}
	return string(code), nil
}

func checkImport(p *spec.Project, f *spec.Feature, path string) error {
	if slices.Contains(forbiddenImports, path) {
		return fmt.Errorf("the package %q is not allowed in generated code", path)
	}
	if p.Type == spec.CLI && path == "app/internal/command" {
		return nil
	}
	if dep, ok := strings.CutPrefix(path, "app/internal/features/"); ok {
		for _, name := range f.DependsOn {
			if p.Feature(name).Package() == dep {
				return nil
			}
		}
		return fmt.Errorf("%s.md does not list %q under \"Depends on\"", f.Name, dep)
	}
	first, _, _ := strings.Cut(path, "/")
	if first == "app" || strings.Contains(first, ".") {
		return fmt.Errorf("cannot import %q: only Go's standard library and the listed dependencies are available", path)
	}
	return nil
}

// publicInterface returns the exported declarations of a package, with their
// comments and without function bodies: what a dependent needs to know.
func publicInterface(files map[string]string) (string, error) {
	var out bytes.Buffer
	config := printer.Config{Mode: printer.UseSpaces | printer.TabIndent, Tabwidth: 8}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, files[name], parser.ParseComments)
		if err != nil {
			return "", err
		}
		ast.FileExports(file)
		for _, decl := range file.Decls {
			switch decl := decl.(type) {
			case *ast.FuncDecl:
				if decl.Recv != nil && !ast.IsExported(receiverName(decl.Recv)) {
					continue
				}
				decl.Body = nil
			case *ast.GenDecl:
				if decl.Tok == token.IMPORT {
					continue
				}
			}
			if err := config.Fprint(&out, fset, decl); err != nil {
				return "", err
			}
			out.WriteString("\n\n")
		}
	}
	return strings.TrimSpace(out.String()), nil
}

func receiverName(fields *ast.FieldList) string {
	expr := fields.List[0].Type
	for {
		switch t := expr.(type) {
		case *ast.StarExpr:
			expr = t.X
		case *ast.IndexExpr:
			expr = t.X
		case *ast.IndexListExpr:
			expr = t.X
		case *ast.Ident:
			return t.Name
		default:
			return ""
		}
	}
}

// diffLines shows how to get from a to b, one marked line per line of text.
func diffLines(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	common := make([][]int, len(x)+1) // length of the common part of x[i:] and y[j:]
	for i := range common {
		common[i] = make([]int, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				common[i][j] = common[i+1][j+1] + 1
			} else {
				common[i][j] = max(common[i+1][j], common[i][j+1])
			}
		}
	}
	var out strings.Builder
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			out.WriteString("  " + x[i] + "\n")
			i++
			j++
		case i < len(x) && (j == len(y) || common[i+1][j] >= common[i][j+1]):
			out.WriteString("- " + x[i] + "\n")
			i++
		default:
			out.WriteString("+ " + y[j] + "\n")
			j++
		}
	}
	return out.String()
}
