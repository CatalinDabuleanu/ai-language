// Package build turns a project's specs into a Go program, asking the AI only
// about the features whose code does not already do what their spec says.
package build

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/CatalinDabuleanu/ai-language/internal/ai"
	"github.com/CatalinDabuleanu/ai-language/internal/example"
	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

// Options for a build.
type Options struct {
	// Provider is asked for the first time when the AI is first needed, so a
	// build with nothing to generate works without an API key.
	Provider     func() (ai.Provider, error)
	Attempts     int  // tries per feature before giving up
	DiscardEdits bool // overwrite changes made by hand in generated/
	Out          io.Writer
}

// Result sums up a finished build.
type Result struct {
	Program string // path of the compiled program
	Calls   int    // requests sent to the AI
	Usage   ai.Usage
	Rebuilt []string // features that the AI wrote or changed
}

// state is what we know about one feature's code during a build.
type state struct {
	lockFeature
	files map[string]string
	// The specs that files were written for, to show the AI what changed.
	oldSpec, oldMain string
}

type builder struct {
	Options
	project  *spec.Project
	lock     *lock
	states   map[string]*state
	cache    cache
	work     string // folder to compile in
	provider ai.Provider
	asked    map[string]int // requests made by one feature to another
	result   Result
}

// Build brings generated/, build.lock and the compiled program up to date.
// Nothing in generated/ changes unless the whole build succeeds.
func Build(ctx context.Context, p *spec.Project, opts Options) (Result, error) {
	if _, err := exec.LookPath("go"); err != nil {
		return Result{}, errors.New("ailang needs the Go toolchain to compile the generated code; install it from https://go.dev/dl")
	}
	b, err := newBuilder(p, opts)
	if err != nil {
		return Result{}, err
	}
	err = b.run(ctx)
	return b.result, err
}

// EditedError reports generated files that a build would overwrite.
type EditedError struct{ Files []string }

func (e *EditedError) Error() string {
	return fmt.Sprintf("these generated files were changed by hand:\n  %s/%s\n"+
		"The next build would undo that. Describe the change in the feature's .md file instead,\n"+
		"then restore the files with git or build with --discard-edits.",
		generatedDir, strings.Join(e.Files, "\n  "+generatedDir+"/"))
}

func newBuilder(p *spec.Project, opts Options) (*builder, error) {
	private := filepath.Join(p.Dir, privateDir)
	b := &builder{
		Options: opts,
		project: p,
		states:  map[string]*state{},
		cache:   cache{dir: filepath.Join(private, "cache")},
		work:    filepath.Join(private, "work"),
		asked:   map[string]int{},
	}
	var err error
	if b.lock, err = readLock(p.Dir); err != nil {
		return nil, err
	}
	generated, err := readTree(filepath.Join(p.Dir, generatedDir))
	if err != nil {
		return nil, err
	}
	edited := b.lock.handEdits(generated)
	if len(edited) > 0 && !opts.DiscardEdits {
		return nil, &EditedError{Files: edited}
	}
	for _, f := range p.Features {
		st := &state{files: map[string]string{}}
		b.states[f.Name] = st
		old := b.lock.Features[f.Name]
		if old == nil || b.lock.Type != p.Type {
			continue
		}
		complete := true
		for path, sum := range b.lock.Files {
			name, ok := strings.CutPrefix(path, packageDir(f))
			if !ok || name == depsName {
				continue
			}
			if hash(generated[path]) != sum {
				complete = false
			}
			st.files[name] = generated[path]
		}
		if !complete || len(st.files) == 0 {
			// Missing or discarded: start over, from the cache if possible.
			st.files = map[string]string{}
			continue
		}
		st.lockFeature = *old
		st.oldSpec = generated[specCopy(f.Name)]
		st.oldMain = generated[specCopy("main")]
	}
	return b, nil
}

// specCopy is where generated/ keeps the spec that the code was written for.
func specCopy(name string) string { return "specs/" + name + ".md" }

func (b *builder) logf(format string, args ...any) { fmt.Fprintf(b.Out, format+"\n", args...) }

func (b *builder) run(ctx context.Context) error {
	if err := writeFile(filepath.Join(b.project.Dir, privateDir, ".gitignore"), []byte("*\n")); err != nil {
		return err
	}
	// Adding something to a dependency can affect features checked earlier, so
	// go around until every feature has been checked against the final code.
	for round := 0; ; round++ {
		settled := true
		for _, f := range b.project.Features {
			if b.states[f.Name].Verified == b.fingerprint(f) && b.states[f.Name].Key == key(b.project, f) {
				if round == 0 {
					b.logf("  %s: up to date", f.Name)
				}
				continue
			}
			settled = false
			if err := b.update(ctx, f); err != nil {
				return err
			}
		}
		if settled {
			break
		}
		if round > 2*len(b.project.Features)+2 {
			return errors.New("the features keep breaking each other; make their descriptions more precise about what each one is responsible for")
		}
	}
	return b.finish(ctx)
}

// fingerprint covers everything that decides whether a feature's examples pass.
func (b *builder) fingerprint(f *spec.Feature) string {
	closure := b.project.Closure(f.Name)
	parts := []string{f.ExamplesText, hashFiles(sharedFiles(b.project, closure))}
	for _, dep := range closure {
		parts = append(parts, hashFiles(b.states[dep.Name].files))
	}
	return hash(parts...)
}

// update makes one feature's code match its spec, with as little AI as possible.
func (b *builder) update(ctx context.Context, f *spec.Feature) error {
	st := b.states[f.Name]
	wanted := key(b.project, f)
	t := task{feature: f}
	reason := "its spec changed"
	if len(st.files) == 0 {
		reason = "new"
	}

	// Code that was written for this exact spec: what we have, or else what an
	// earlier build had.
	try := func(how string) (bool, error) {
		report, err := b.verify(ctx, f, st.files)
		if err != nil {
			return false, err
		}
		if report != "" {
			reason, t.failure = "its code no longer passes", report
			return false, nil
		}
		st.Verified = b.fingerprint(f)
		b.logf("  %s: %s, %s", f.Name, how, passed(f))
		return true, nil
	}
	if st.Key == wanted {
		if ok, err := try("checked again"); ok || err != nil {
			return err
		}
	}
	if entry, ok := b.cache.get(wanted); ok && (st.Key != wanted || !maps.Equal(entry.Files, st.files)) {
		st.files = entry.Files
		st.lockFeature = lockFeature{Key: wanted, Model: entry.Model, Assumptions: entry.Assumptions}
		st.oldSpec, st.oldMain = "", "" // this code was written for the current spec
		if ok, err := try("restored from an earlier build"); ok || err != nil {
			return err
		}
	}
	return b.generate(ctx, t, reason)
}

func passed(f *spec.Feature) string {
	switch n := len(f.Examples); n {
	case 0:
		return "compiles (it has no examples to check)"
	case 1:
		return "1 example passes"
	default:
		return fmt.Sprintf("%d examples pass", n)
	}
}

// UnclearError means that the spec has to be changed before code can be written.
type UnclearError struct{ Problems []spec.Problem }

func (e *UnclearError) Error() string {
	var lines []string
	for _, p := range e.Problems {
		lines = append(lines, p.String())
	}
	return strings.Join(lines, "\n")
}

// generate asks the AI for a feature's code until it passes or the attempts run out.
func (b *builder) generate(ctx context.Context, t task, reason string) error {
	f := t.feature
	st := b.states[f.Name]
	t.files, t.oldSpec, t.oldMain, t.assumptions = st.files, st.oldSpec, st.oldMain, st.Assumptions
	if err := b.connect(); err != nil {
		return err
	}
	b.logf("  %s: %s, asking %s...", f.Name, reason, b.provider.Name())

	for attempt := 1; attempt <= b.Attempts; attempt++ {
		t.interfaces = map[string]string{}
		for _, name := range f.DependsOn {
			code, err := publicInterface(b.states[name].files)
			if err != nil {
				return err
			}
			t.interfaces[name] = code
		}
		res, err := b.provider.Generate(ctx, ai.Request{
			System: systemPrompt(b.project), Prompt: t.prompt(b.project), Schema: answerSchema,
		})
		b.result.Calls++
		b.result.Usage.Input += res.Usage.Input
		b.result.Usage.Cached += res.Usage.Cached
		b.result.Usage.Output += res.Usage.Output
		if err != nil {
			return fmt.Errorf("%s: %w", f.Name, err)
		}
		t.note = ""
		a, err := parseAnswer(res.Text)
		if err != nil {
			t.note = "Your last answer could not be used: " + err.Error()
			b.logf("    attempt %d: %v", attempt, err)
			continue
		}

		switch a.Status {
		case statusUnclear:
			unclear := &UnclearError{}
			for _, p := range a.Problems {
				message := p.Message
				if p.Suggestion != "" {
					message += "\n    you could write: " + p.Suggestion
				}
				unclear.Problems = append(unclear.Problems, spec.Problem{File: f.File, Message: message})
			}
			return unclear
		case statusNeeds:
			if t.note, err = b.extend(ctx, f, a.Needs); err != nil {
				return err
			}
			if t.note == "" {
				attempt-- // nothing was tried yet; extend limits how often this happens
			}
			continue
		}

		t.assumptions = a.Assumptions
		files, report := b.apply(f, t.files, a)
		if report == "" {
			if report, err = b.verify(ctx, f, files); err != nil {
				return err
			}
		}
		if report != "" {
			b.logf("    attempt %d: %s", attempt, firstLine(report))
			t.files, t.failure = files, report
			continue
		}

		if maps.Equal(files, st.files) {
			b.logf("    no code change needed, %s", passed(f))
		} else {
			b.logf("    done, %s", passed(f))
			if !slices.Contains(b.result.Rebuilt, f.Name) {
				b.result.Rebuilt = append(b.result.Rebuilt, f.Name)
			}
		}
		for _, assumption := range a.Assumptions {
			if !slices.Contains(st.Assumptions, assumption) {
				b.logf("    assumed: %s", assumption)
			}
		}
		st.files = files
		st.lockFeature = lockFeature{Key: key(b.project, f), Model: res.Model, Assumptions: a.Assumptions}
		st.Verified = b.fingerprint(f)
		st.oldSpec, st.oldMain = f.Source, b.project.Source
		return b.cache.put(st.Key, cacheEntry{Files: files, Model: st.Model, Assumptions: st.Assumptions})
	}
	if t.failure == "" {
		t.failure = t.note
	}
	return fmt.Errorf("%s: no working code after %d attempts. The last problem was:\n%s", f.File, b.Attempts, indent(t.failure))
}

func (b *builder) connect() error {
	if b.provider != nil {
		return nil
	}
	provider, err := b.Provider()
	b.provider = provider
	return err
}

// extend has dependencies add what f needs from them. It returns a note for f
// about requests that cannot be met.
func (b *builder) extend(ctx context.Context, f *spec.Feature, needs []need) (string, error) {
	var notes []string
	for _, n := range needs {
		if !slices.Contains(f.DependsOn, n.Feature) {
			notes = append(notes, fmt.Sprintf("You asked for something from %q, which is not listed under \"Depends on\". If the feature cannot work without it, return unclear.", n.Feature))
			continue
		}
		pair := f.Name + " -> " + n.Feature
		if b.asked[pair]++; b.asked[pair] > 2 {
			notes = append(notes, fmt.Sprintf("%q was already extended for this feature. Work with what it exports now.", n.Feature))
			continue
		}
		request := fmt.Sprintf("From %s: %s", f.Name, n.Request)
		if err := b.generate(ctx, task{feature: b.project.Feature(n.Feature), request: request}, f.Name+" needs more from it"); err != nil {
			return "", err
		}
	}
	return strings.Join(notes, "\n"), nil
}

// apply puts the AI's changes on top of the current files. The report lists
// what is wrong with them; the files are then returned as they came, so that
// the AI can see and correct them.
func (b *builder) apply(f *spec.Feature, current map[string]string, a answer) (map[string]string, string) {
	files := maps.Clone(current)
	if files == nil {
		files = map[string]string{}
	}
	for _, name := range a.DeletedFiles {
		delete(files, name)
	}
	var problems []string
	for _, file := range a.Files {
		code, err := checkFile(b.project, f, file.Name, file.Content)
		if err != nil {
			problems = append(problems, err.Error())
			code = file.Content
		}
		files[file.Name] = code
	}
	if len(files) == 0 {
		problems = append(problems, "there is no code yet; return the complete files")
	}
	// A file with a forbidden name must not stay around for the next attempt.
	maps.DeleteFunc(files, func(name, _ string) bool {
		return !goFileName.MatchString(name) || name == depsName || strings.HasSuffix(name, "_test.go")
	})
	return files, strings.Join(problems, "\n")
}

// verify compiles a feature with only its dependencies and runs its examples.
// The report describes what is wrong with the code; "" means all is well.
func (b *builder) verify(ctx context.Context, f *spec.Feature, files map[string]string) (report string, err error) {
	closure := b.project.Closure(f.Name)
	tree := b.tree(closure)
	for name := range b.states[f.Name].files {
		delete(tree, packageDir(f)+name)
	}
	for name, code := range files {
		tree[packageDir(f)+name] = code
	}
	program, report, err := b.compile(ctx, tree, "./"+packageDir(f))
	if report != "" || err != nil {
		return report, err
	}
	failures, err := example.Run(ctx, b.project.Type.ExampleKind(), program, f.Examples)
	return describe(f, failures), err
}

func describe(f *spec.Feature, failures []example.Failure) string {
	var lines []string
	for _, failure := range failures {
		lines = append(lines, fmt.Sprintf("%s: example failed: %s", f.File, failure))
	}
	return strings.Join(lines, "\n\n")
}

// tree returns all code files of a program made of these features.
func (b *builder) tree(features []*spec.Feature) map[string]string {
	tree := sharedFiles(b.project, features)
	for _, f := range features {
		for name, code := range b.states[f.Name].files {
			tree[packageDir(f)+name] = code
		}
	}
	return tree
}

// compile builds the program and, if vet is not empty, checks that package for
// common mistakes.
func (b *builder) compile(ctx context.Context, tree map[string]string, vet string) (program, report string, err error) {
	source := filepath.Join(b.work, "source")
	if err := writeTree(source, tree); err != nil {
		return "", "", err
	}
	program, err = filepath.Abs(filepath.Join(b.work, "program"+exeSuffix()))
	if err != nil {
		return "", "", err
	}
	report, err = goTool(ctx, source, "build", "-trimpath", "-buildvcs=false", "-o", program, ".")
	if report == "" && err == nil && vet != "" {
		report, err = goTool(ctx, source, "vet", vet)
	}
	return program, report, err
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// goTool runs the go command, offline and apart from any module around it.
func goTool(ctx context.Context, dir string, args ...string) (report string, err error) {
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", ctx.Err()
	case errors.As(err, &exit):
		report = strings.TrimSpace(output.String())
		if report == "" {
			report = fmt.Sprintf("go %s failed: %v", args[0], err)
		}
		return report, nil
	default:
		return "", err
	}
}

// finish checks the features together and then publishes the result.
func (b *builder) finish(ctx context.Context) error {
	p := b.project
	tree := b.tree(p.Features)
	var examples []string
	for _, f := range p.Features {
		examples = append(examples, f.ExamplesText)
	}
	app := hash(hashFiles(tree), hash(examples...), p.Name)
	target := filepath.Join(p.Dir, "bin", p.Name+exeSuffix())
	b.result.Program = target
	_, statErr := os.Stat(target)
	if app != b.lock.App || statErr != nil {
		program, report, err := b.compile(ctx, tree, "")
		if err != nil {
			return err
		}
		if report == "" && app != b.lock.App {
			for _, f := range p.Features {
				failures, err := example.Run(ctx, p.Type.ExampleKind(), program, f.Examples)
				if err != nil {
					return err
				}
				if len(failures) > 0 {
					// The rest tends to fail for the same reason, and a stack trace
					// says nothing about the specs.
					report, _, _ = strings.Cut(describe(f, failures[:1]), "\n\ngoroutine ")
					break
				}
			}
		}
		if report != "" {
			return fmt.Errorf("every feature works by itself, but not all of them together. Check that they do not claim the same command or path:\n%s", indent(report))
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.Rename(program, target); err != nil {
			return err
		}
	}

	tree[specCopy("main")] = p.Source
	next := &lock{Version: lockVersion, Type: p.Type, App: app, Features: map[string]*lockFeature{}, Files: map[string]string{}}
	for _, f := range p.Features {
		tree[specCopy(f.Name)] = f.Source
		next.Features[f.Name] = &b.states[f.Name].lockFeature
	}
	for path, text := range tree {
		next.Files[path] = hash(text)
	}
	return b.publish(tree, next)
}

// publish swaps the new generated/ in as a whole.
func (b *builder) publish(tree map[string]string, next *lock) error {
	target := filepath.Join(b.project.Dir, generatedDir)
	current, err := readTree(target)
	if err != nil {
		return err
	}
	if !maps.Equal(current, tree) {
		fresh, old := filepath.Join(b.work, "new"), filepath.Join(b.work, "old")
		if err := errors.Join(os.RemoveAll(old), writeTree(fresh, tree)); err != nil {
			return err
		}
		if err := os.Rename(target, old); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Rename(fresh, target); err != nil {
			return errors.Join(err, os.Rename(old, target))
		}
		if err := os.RemoveAll(old); err != nil {
			return err
		}
	}
	return next.write(b.project.Dir)
}

func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			return line
		}
	}
	return s
}

func indent(s string) string { return "  " + strings.ReplaceAll(s, "\n", "\n  ") }
