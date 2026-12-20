// Package spec reads a project's markdown files and checks them.
package spec

import (
	"errors"
	"fmt"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/CatalinDabuleanu/ai-language/internal/example"
)

// Type is what kind of program a project builds.
type Type string

const (
	CLI Type = "cli"
	API Type = "api"
)

// ExampleKind is how the examples of this type of project are written.
func (t Type) ExampleKind() example.Kind {
	if t == API {
		return example.HTTP
	}
	return example.CLI
}

// Project is main.md plus all features, dependencies first.
type Project struct {
	Dir      string
	Name     string
	Type     Type
	Purpose  string
	Rules    string
	Source   string // main.md as written
	Features []*Feature
}

// Feature is one features/<name>/<name>.md file.
type Feature struct {
	Name      string // folder name, such as user-login
	File      string // path relative to the project
	Title     string
	Purpose   string
	Behavior  string
	DependsOn []string // sorted folder names
	Examples  []example.Example
	// ExamplesText is the Examples section as written.
	ExamplesText string
	Source       string // the file as written
}

// Package is the feature's Go package name.
func (f *Feature) Package() string { return strings.ReplaceAll(f.Name, "-", "") }

// Field is the feature's name as an exported Go identifier.
func (f *Feature) Field() string {
	var b strings.Builder
	for _, part := range strings.Split(f.Name, "-") {
		b.WriteString(strings.ToUpper(part[:1]) + part[1:])
	}
	return b.String()
}

// Feature returns the feature with that name, or nil.
func (p *Project) Feature(name string) *Feature {
	for _, f := range p.Features {
		if f.Name == name {
			return f
		}
	}
	return nil
}

// Dependents returns the features that list name under "Depends on".
func (p *Project) Dependents(name string) []*Feature {
	var found []*Feature
	for _, f := range p.Features {
		if slices.Contains(f.DependsOn, name) {
			found = append(found, f)
		}
	}
	return found
}

// Closure returns the features that name needs, itself included, dependencies
// first.
func (p *Project) Closure(name string) []*Feature {
	needed := map[string]bool{name: true}
	var found []*Feature
	for _, f := range slices.Backward(p.Features) {
		if needed[f.Name] {
			for _, dep := range f.DependsOn {
				needed[dep] = true
			}
			found = append(found, f)
		}
	}
	slices.Reverse(found)
	return found
}

// Problem is something wrong in a spec file.
type Problem struct {
	File    string
	Line    int // 0 when it is about the whole file
	Message string
	Warning bool // worth saying, but does not stop a build
}

func (p Problem) String() string {
	where := p.File
	if p.Line > 0 {
		where = fmt.Sprintf("%s:%d", p.File, p.Line)
	}
	kind := "error"
	if p.Warning {
		kind = "warning"
	}
	return fmt.Sprintf("%s: %s: %s", where, kind, p.Message)
}

// HasErrors reports whether any problem stops a build.
func HasErrors(problems []Problem) bool {
	return slices.ContainsFunc(problems, func(p Problem) bool { return !p.Warning })
}

const mainFile = "main.md"

var (
	projectName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	featureName = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	listItem    = regexp.MustCompile("^[-*] +`?([A-Za-z0-9_-]+)`?(?:\\s*(?:[:(—–]|- ).*)?$")
)

// Load reads the project in dir. Problems with the specs are returned as a list;
// the error is for when the files cannot be read at all.
func Load(dir string) (*Project, []Problem, error) {
	source, err := readText(filepath.Join(dir, mainFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("%s has no main.md; every project starts with one (try `ailang new`)", dir)
	}
	if err != nil {
		return nil, nil, err
	}
	l := &loader{project: &Project{Dir: dir, Source: source}}
	l.main()
	if err := l.features(); err != nil {
		return nil, nil, err
	}
	l.order()
	return l.project, l.problems, nil
}

type loader struct {
	project  *Project
	problems []Problem
}

func (l *loader) errorf(file string, line int, format string, args ...any) {
	l.problems = append(l.problems, Problem{File: file, Line: line, Message: fmt.Sprintf(format, args...)})
}

func (l *loader) warnf(file string, line int, format string, args ...any) {
	l.problems = append(l.problems, Problem{File: file, Line: line, Message: fmt.Sprintf(format, args...), Warning: true})
}

// sections returns the file's sections by name. Unknown ones are errors: text
// that the compiler quietly ignored would be worse than a complaint.
func (l *loader) sections(file string, doc document, known ...string) map[string]section {
	if doc.titleLine == 0 {
		l.errorf(file, 0, "the file needs a title, such as `# name`")
	}
	for _, line := range doc.extra {
		l.errorf(file, line, "only one `# ` title is allowed; use `## ` or `### ` here")
	}
	found := map[string]section{}
	for _, s := range doc.sections {
		name := strings.ToLower(s.name)
		if name == "behaviour" {
			name = "behavior"
		}
		if !slices.ContainsFunc(known, func(k string) bool { return strings.ToLower(k) == name }) {
			l.errorf(file, s.line, "unknown section %q; the sections here are %s", s.name, strings.Join(known, ", "))
			continue
		}
		if _, ok := found[name]; ok {
			l.errorf(file, s.line, "section %q appears twice", s.name)
			continue
		}
		found[name] = s
	}
	return found
}

func purpose(doc document, sections map[string]section) string {
	return strings.TrimSpace(doc.intro + "\n\n" + strings.TrimSpace(sections["purpose"].body))
}

func (l *loader) main() {
	p := l.project
	doc := parseDocument(p.Source)
	sections := l.sections(mainFile, doc, "Purpose", "Type", "Rules")
	p.Name = doc.title
	if doc.titleLine > 0 && !projectName.MatchString(p.Name) {
		l.errorf(mainFile, doc.titleLine, "the title is the program's name, so it can only have lowercase letters, digits and dashes (got %q)", p.Name)
	}
	p.Purpose = purpose(doc, sections)
	if p.Purpose == "" {
		l.errorf(mainFile, 0, "say what the project is for, under the title or in a `## Purpose` section")
	}
	p.Rules = strings.TrimSpace(sections["rules"].body)
	kind, ok := sections["type"]
	p.Type = Type(strings.ToLower(strings.Trim(strings.TrimSpace(kind.body), "`")))
	switch {
	case !ok:
		l.errorf(mainFile, 0, "add a `## Type` section that says `cli` or `api`")
	case p.Type != CLI && p.Type != API:
		l.errorf(mainFile, kind.line, "the type must be `cli` or `api` (got %q)", strings.TrimSpace(kind.body))
	}
}

func (l *loader) features() error {
	root := filepath.Join(l.project.Dir, "features")
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	packages := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		path := "features/" + name
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !entry.IsDir() {
			l.warnf(path, 0, "ignored: each feature needs its own folder, such as features/login/login.md")
			continue
		}
		if !featureName.MatchString(name) {
			l.errorf(path, 0, "a feature's folder name can only have lowercase letters, digits and single dashes, and starts with a letter")
			continue
		}
		f := &Feature{Name: name, File: path + "/" + name + ".md"}
		if pkg := f.Package(); token.IsKeyword(pkg) || slices.Contains([]string{"main", "init", "internal", "vendor", "testdata"}, pkg) {
			l.errorf(path, 0, "%q is a reserved word in the generated code; choose another folder name", name)
			continue
		} else if other, ok := packages[pkg]; ok {
			l.errorf(path, 0, "too similar to features/%s: both become %q in the generated code", other, pkg)
			continue
		} else {
			packages[pkg] = name
		}
		f.Source, err = readText(filepath.Join(root, name, name+".md"))
		if errors.Is(err, fs.ErrNotExist) {
			l.errorf(path, 0, "this feature has no %s.md file", name)
			continue
		}
		if err != nil {
			return err
		}
		others, err := os.ReadDir(filepath.Join(root, name))
		if err != nil {
			return err
		}
		for _, other := range others {
			if n := other.Name(); n != name+".md" && !strings.HasPrefix(n, ".") {
				l.warnf(path+"/"+n, 0, "ignored: only %s.md is read", name)
			}
		}
		l.feature(f)
		l.project.Features = append(l.project.Features, f)
	}
	if len(l.project.Features) == 0 && !HasErrors(l.problems) {
		l.errorf("features", 0, "there are no features yet; add one, such as features/login/login.md")
	}
	return nil
}

func (l *loader) feature(f *Feature) {
	doc := parseDocument(f.Source)
	sections := l.sections(f.File, doc, "Purpose", "Behavior", "Depends on", "Examples")
	f.Title = doc.title
	f.Purpose = purpose(doc, sections)
	f.Behavior = strings.TrimSpace(sections["behavior"].body)
	if f.Behavior == "" {
		l.errorf(f.File, sections["behavior"].line, "describe what the feature does in a `## Behavior` section")
	}

	deps := sections["depends on"]
	for i, line := range strings.Split(deps.body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		m := listItem.FindStringSubmatch(line)
		if m == nil {
			l.errorf(f.File, deps.first+i, "list one feature per line, such as `- login`")
			continue
		}
		if slices.Contains(f.DependsOn, m[1]) {
			continue
		}
		f.DependsOn = append(f.DependsOn, m[1])
	}
	slices.Sort(f.DependsOn)

	examples, hasExamples := sections["examples"]
	f.ExamplesText = strings.TrimSpace(examples.body)
	kind := l.project.Type.ExampleKind()
	blocks, unclosed := codeBlocks(examples)
	if unclosed > 0 {
		l.errorf(f.File, unclosed, "this code block is never closed")
	}
	for _, block := range blocks {
		if block.info != string(kind) {
			l.errorf(f.File, block.line, "examples in this type of project are ```%s blocks (got %q)", kind, block.info)
			continue
		}
		ex, err := example.Parse(kind, l.project.Name, block.title, block.body, block.line)
		if err != nil {
			line, message := block.line, err.Error()
			var bad *example.Error
			if errors.As(err, &bad) {
				line, message = bad.Line, bad.Message
			}
			l.errorf(f.File, line, "%s", message)
			continue
		}
		f.Examples = append(f.Examples, ex)
	}
	if len(blocks) == 0 && unclosed == 0 {
		line := 0
		if hasExamples {
			line = examples.line
		}
		l.warnf(f.File, line, "no examples, so nothing checks that the generated code does what this file says")
	}
}

// order sorts the features so that dependencies come first.
func (l *loader) order() {
	p := l.project
	for _, f := range p.Features {
		for _, dep := range f.DependsOn {
			if dep == f.Name {
				l.errorf(f.File, 0, "a feature cannot depend on itself")
			} else if p.Feature(dep) == nil {
				l.errorf(f.File, 0, "depends on %q, but there is no features/%s folder", dep, dep)
			}
		}
	}
	var sorted []*Feature
	const visiting, visited = 1, 2
	state := map[string]int{}
	var path []string
	var visit func(f *Feature) bool
	visit = func(f *Feature) bool {
		switch state[f.Name] {
		case visited:
			return true
		case visiting:
			cycle := append(slices.Clone(path[slices.Index(path, f.Name):]), f.Name)
			l.errorf(f.File, 0, "features depend on each other in a circle: %s", strings.Join(cycle, " -> "))
			return false
		}
		state[f.Name] = visiting
		path = append(path, f.Name)
		for _, name := range f.DependsOn {
			if dep := p.Feature(name); dep != nil && name != f.Name && !visit(dep) {
				return false
			}
		}
		path = path[:len(path)-1]
		state[f.Name] = visited
		sorted = append(sorted, f)
		return true
	}
	for _, f := range p.Features {
		if !visit(f) {
			return
		}
	}
	p.Features = sorted
}

func readText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	return strings.ReplaceAll(text, "\r\n", "\n"), nil
}
