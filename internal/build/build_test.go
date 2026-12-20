package build

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/CatalinDabuleanu/ai-language/internal/ai"
	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

// These tests use the real Go toolchain and really run the examples. Only the
// AI is replaced: by a script that answers with code from testdata.

type fakeAI struct {
	t       *testing.T
	project string
	calls   []string            // features asked for, in order
	prompts []string            // what was sent
	replies map[string][]answer // by feature; used up before the code in testdata
}

func (f *fakeAI) Name() string { return "fake" }

var featureLine = regexp.MustCompile(`^Feature: (\S+)\n`)

func (f *fakeAI) Generate(ctx context.Context, req ai.Request) (ai.Response, error) {
	name := featureLine.FindStringSubmatch(req.Prompt)[1]
	f.calls = append(f.calls, name)
	f.prompts = append(f.prompts, req.Prompt)
	var reply answer
	if queue := f.replies[name]; len(queue) > 0 {
		reply, f.replies[name] = queue[0], queue[1:]
	} else {
		reply = done(name+".go", f.code(name))
	}
	text, err := json.Marshal(reply)
	return ai.Response{Text: string(text), Model: "fake-1"}, err
}

// code returns the working code of a feature.
func (f *fakeAI) code(name string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", f.project, name, name+".go"))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func done(name, content string) answer {
	return answer{Status: statusDone, Files: []answerFile{{Name: name, Content: content}}}
}

type fixture struct {
	t   *testing.T
	dir string
	ai  *fakeAI
	log bytes.Buffer
}

// setup copies one of the example projects to a temporary folder.
func setup(t *testing.T, project string) *fixture {
	t.Helper()
	t.Parallel()
	dir := t.TempDir()
	files, err := readTree(filepath.Join("..", "..", "examples", project))
	if err != nil {
		t.Fatal(err)
	}
	for path, text := range files {
		// Someone may have built the examples in place.
		if path == "main.md" || strings.HasPrefix(path, "features/") {
			write(t, filepath.Join(dir, path), text)
		}
	}
	return &fixture{t: t, dir: dir, ai: &fakeAI{t: t, project: project, replies: map[string][]answer{}}}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), 0o644)); err != nil {
		t.Fatal(err)
	}
}

func (x *fixture) edit(path, old, new string) {
	x.t.Helper()
	path = filepath.Join(x.dir, path)
	data, err := os.ReadFile(path)
	if err != nil {
		x.t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		x.t.Fatalf("%s does not contain %q", path, old)
	}
	write(x.t, path, strings.Replace(string(data), old, new, 1))
}

func (x *fixture) load() *spec.Project {
	x.t.Helper()
	p, problems, err := spec.Load(x.dir)
	if err != nil || spec.HasErrors(problems) {
		x.t.Fatal(err, problems)
	}
	return p
}

func (x *fixture) tryBuild(change ...func(*Options)) (Result, error) {
	x.t.Helper()
	x.ai.calls, x.ai.prompts = nil, nil
	x.log.Reset()
	opts := Options{
		Provider: func() (ai.Provider, error) { return x.ai, nil },
		Attempts: 3,
		Out:      &x.log,
	}
	for _, f := range change {
		f(&opts)
	}
	return Build(x.t.Context(), x.load(), opts)
}

// build builds and checks which features the AI was asked for.
func (x *fixture) build(wantCalls ...string) Result {
	x.t.Helper()
	res, err := x.tryBuild()
	if err != nil {
		x.t.Fatalf("build failed: %v\n%s", err, &x.log)
	}
	x.wantCalls(wantCalls...)
	return res
}

func (x *fixture) wantCalls(want ...string) {
	x.t.Helper()
	if !slices.Equal(x.ai.calls, want) {
		x.t.Fatalf("the AI was asked for %v, want %v\n%s", x.ai.calls, want, &x.log)
	}
}

func (x *fixture) generated() map[string]string {
	x.t.Helper()
	files, err := readTree(filepath.Join(x.dir, generatedDir))
	if err != nil {
		x.t.Fatal(err)
	}
	return files
}

func (x *fixture) actions() string {
	x.t.Helper()
	steps, err := Plan(x.load(), false)
	if err != nil {
		x.t.Fatal(err)
	}
	var out []string
	for _, s := range steps {
		out = append(out, s.Feature+"="+string(s.Action))
	}
	return strings.Join(out, " ")
}

func TestOnlyChangedFeaturesAreRebuilt(t *testing.T) {
	x := setup(t, "todo")

	res := x.build("tasks", "done")
	if _, err := os.Stat(res.Program); err != nil {
		t.Fatal(err)
	}
	if got := x.actions(); got != "tasks=keep done=keep" {
		t.Error("plan after a build:", got)
	}

	// Nothing changed. The provider is not even created, so no key is needed.
	noAI := func(o *Options) { o.Provider = func() (ai.Provider, error) { return nil, errors.New("no key") } }
	if _, err := x.tryBuild(noAI); err != nil {
		t.Fatal(err)
	}

	// Formatting and the project's description do not change the code.
	x.edit("features/done/done.md", "## Depends on", "\n\n## Depends on")
	x.edit("main.md", "A small to-do list", "A tiny to-do list")
	x.build()

	// One feature changes: only that one is written again.
	before := x.generated()
	x.edit("features/done/done.md", "prints `Done: ` and its text", "prints `Well done: ` and its text")
	x.edit("features/done/done.md", "Done: Buy milk", "Well done: Buy milk")
	if got := x.actions(); got != "tasks=keep done=generate" {
		t.Error("plan after changing done.md:", got)
	}
	x.ai.replies["done"] = []answer{done("done.go", strings.Replace(x.ai.code("done"), `"Done:"`, `"Well done:"`, 1))}
	x.build("done")
	after := x.generated()
	for path, text := range before {
		changed := after[path] != text
		allowed := path == "internal/features/done/done.go" || path == "specs/done.md"
		if changed != allowed {
			t.Errorf("%s: changed = %v", path, changed)
		}
	}
	if prompt := x.ai.prompts[0]; !strings.Contains(prompt, "- - `todo done <number>` ticks the task and prints `Done: `") ||
		!strings.Contains(prompt, "func (f *Feature) done(io command.IO") {
		t.Errorf("the prompt lacks the spec's diff or the existing code:\n%s", prompt)
	}

	// Undoing the change brings back the old code for free.
	x.edit("features/done/done.md", "prints `Well done: ` and its text", "prints `Done: ` and its text")
	x.edit("features/done/done.md", "Well done: Buy milk", "Done: Buy milk")
	if got := x.actions(); got != "tasks=keep done=restore" {
		t.Error("plan after undoing the change:", got)
	}
	x.build()
	if got := x.generated()["internal/features/done/done.go"]; got != before["internal/features/done/done.go"] {
		t.Error("the old code did not come back")
	}
}

func TestDependentsAreRebuiltOnlyIfTheyBreak(t *testing.T) {
	x := setup(t, "todo")
	x.build("tasks", "done")

	// tasks changes and gains a function, but done still works.
	x.edit("features/tasks/tasks.md", "Nothing to do.", "All done!")
	x.edit("features/tasks/tasks.md", "Nothing to do.", "All done!")
	if got := x.actions(); got != "tasks=generate done=check" {
		t.Error("plan:", got)
	}
	code := strings.Replace(x.ai.code("tasks"), "Nothing to do.", "All done!", 1)
	x.ai.replies["tasks"] = []answer{done("tasks.go", code+"\n// Count is new.\nfunc (f *Feature) Count() int { return 0 }\n")}
	x.build("tasks")
	if !strings.Contains(x.log.String(), "done: checked again, 2 examples pass") {
		t.Errorf("done was not checked:\n%s", &x.log)
	}

	// Now a function that done uses gets another signature.
	x.edit("features/tasks/tasks.md", "All done!", "Nothing left!")
	x.edit("features/tasks/tasks.md", "All done!", "Nothing left!")
	code = strings.Replace(x.ai.code("tasks"), "Nothing to do.", "Nothing left!", 1)
	code = strings.ReplaceAll(code, "Load()", "ReadAll()")
	x.ai.replies["tasks"] = []answer{done("tasks.go", code)}
	x.ai.replies["done"] = []answer{done("done.go", strings.Replace(x.ai.code("done"), "Load()", "ReadAll()", 1))}
	x.build("tasks", "done")
	if prompt := x.ai.prompts[1]; !strings.Contains(prompt, "f.deps.Tasks.Load undefined") || !strings.Contains(prompt, "func (f *Feature) ReadAll() ([]Task, error)") {
		t.Errorf("the prompt lacks the compiler's error or the new interface:\n%s", prompt)
	}
}

func TestExamplesAreCheckedBeforeAskingTheAI(t *testing.T) {
	x := setup(t, "todo")
	x.build("tasks", "done")

	const more = "\n\nAnother one:\n\n```cli\n$ todo add a\nAdded 1: a\n```\n"
	x.edit("features/tasks/tasks.md", "[exit 1]\n```\n", "[exit 1]\n```\n"+more)
	if got := x.actions(); got != "tasks=check done=keep" {
		t.Error("plan:", got)
	}
	x.build() // already true: no AI needed

	x.edit("features/tasks/tasks.md", "Added 1: a\n", "Added 1: a!\n")
	x.ai.replies["tasks"] = []answer{{Status: statusUnclear, Problems: []problem{{Message: "Where does the ! come from?", Suggestion: "Say so."}}}}
	before := x.generated()
	_, err := x.tryBuild()
	var unclear *UnclearError
	if !errors.As(err, &unclear) || !strings.Contains(err.Error(), "features/tasks/tasks.md: error: Where does the ! come from?") {
		t.Fatalf("got error %v", err)
	}
	if !strings.Contains(x.ai.prompts[0], "expected output:\nAdded 1: a!\ngot:\nAdded 1: a") {
		t.Errorf("the prompt lacks the failed example:\n%s", x.ai.prompts[0])
	}
	if !maps.Equal(before, x.generated()) {
		t.Error("a failed build changed generated/")
	}
}

func TestErrorsGoBackToTheAI(t *testing.T) {
	x := setup(t, "todo")
	good := x.ai.code("tasks")
	x.ai.replies["tasks"] = []answer{
		done("tasks.go", strings.Replace(good, "number := 1", "number := one", 1)), // does not compile
		done("tasks.go", strings.Replace(good, "Added %d", "Saved %d", 1)),         // wrong output
		done("tasks.go", good),
	}
	x.build("tasks", "tasks", "tasks", "done")
	if !strings.Contains(x.ai.prompts[1], "undefined: one") {
		t.Errorf("the second prompt lacks the compiler's error:\n%s", x.ai.prompts[1])
	}
	if !strings.Contains(x.ai.prompts[2], "Saved 1: Buy milk") {
		t.Errorf("the third prompt lacks the failed example:\n%s", x.ai.prompts[2])
	}
}

func TestFailedBuildKeepsWhatWorked(t *testing.T) {
	x := setup(t, "todo")
	bad := done("done.go", "package done\n\nfunc broken( {}\n")
	x.ai.replies["done"] = []answer{bad, bad, bad}
	_, err := x.tryBuild()
	if err == nil || !strings.Contains(err.Error(), "no working code after 3 attempts") {
		t.Fatalf("got error %v", err)
	}
	x.wantCalls("tasks", "done", "done", "done")
	if files := x.generated(); len(files) > 0 {
		t.Errorf("a failed build wrote %v", slices.Sorted(maps.Keys(files)))
	}
	x.build("done") // tasks is not paid for again
}

func TestFeatureCanAskForMoreFromADependency(t *testing.T) {
	x := setup(t, "todo")
	full := x.ai.code("tasks")
	// The first version of tasks keeps Save to itself.
	x.ai.replies["tasks"] = []answer{
		done("tasks.go", strings.NewReplacer("Save(", "save(", "// Save ", "// save ").Replace(full)),
		done("tasks.go", full),
	}
	x.ai.replies["done"] = []answer{{Status: statusNeeds, Needs: []need{{Feature: "tasks", Request: "Save(tasks []Task) error"}}}}
	x.build("tasks", "done", "tasks", "done")
	if !strings.Contains(x.ai.prompts[2], "From done: Save(tasks []Task) error") {
		t.Errorf("the request did not reach tasks:\n%s", x.ai.prompts[2])
	}
	x.build()
}

func TestHandEditsAreNotOverwritten(t *testing.T) {
	x := setup(t, "todo")
	x.build("tasks", "done")
	x.edit("generated/internal/features/done/done.go", "Done:", "Yay:")
	x.edit("features/tasks/tasks.md", "Adds tasks", "Adds new tasks")

	_, err := x.tryBuild()
	var edited *EditedError
	if !errors.As(err, &edited) || !slices.Equal(edited.Files, []string{"internal/features/done/done.go"}) {
		t.Fatalf("got error %v", err)
	}
	x.wantCalls()

	if _, err := x.tryBuild(func(o *Options) { o.DiscardEdits = true }); err != nil {
		t.Fatal(err)
	}
	x.wantCalls("tasks") // done comes from the cache
	if strings.Contains(x.generated()["internal/features/done/done.go"], "Yay:") {
		t.Error("the edit is still there")
	}
}

func TestFreshCloneNeedsNoAI(t *testing.T) {
	x := setup(t, "todo")
	x.build("tasks", "done")
	// What git does not keep:
	if err := errors.Join(os.RemoveAll(filepath.Join(x.dir, privateDir)), os.RemoveAll(filepath.Join(x.dir, "bin"))); err != nil {
		t.Fatal(err)
	}
	res := x.build()
	if _, err := os.Stat(res.Program); err != nil {
		t.Error(err)
	}
}

func TestRemovedFeatureDisappears(t *testing.T) {
	x := setup(t, "todo")
	x.build("tasks", "done")
	if err := os.RemoveAll(filepath.Join(x.dir, "features", "done")); err != nil {
		t.Fatal(err)
	}
	x.build()
	for path := range x.generated() {
		if strings.Contains(path, "done") {
			t.Errorf("%s is still there", path)
		}
	}
}

func TestChangedRulesReachEveryFeature(t *testing.T) {
	x := setup(t, "todo")
	x.build("tasks", "done")
	before := x.generated()
	x.edit("main.md", "- Messages are one short line.", "- Messages are one short line in English.")
	same := answer{Status: statusDone} // the code already follows the new rule
	x.ai.replies["tasks"], x.ai.replies["done"] = []answer{same}, []answer{same}
	if res := x.build("tasks", "done"); len(res.Rebuilt) > 0 {
		t.Errorf("rebuilt %v", res.Rebuilt)
	}
	if path := "internal/features/tasks/tasks.go"; before[path] != x.generated()[path] {
		t.Error("the code changed")
	}
	// Both versions now have the same code, and going back must still be free.
	x.edit("main.md", " in English", "")
	x.build()
}

func TestAPI(t *testing.T) {
	x := setup(t, "notes-api")
	x.build("notes", "search")
	x.build()
}

func TestConflictBetweenFeatures(t *testing.T) {
	x := setup(t, "todo")
	x.ai.replies["done"] = []answer{done("done.go", strings.Replace(x.ai.code("done"),
		`return []command.Command{`, `return []command.Command{{Name: "version", Run: f.done}, `, 1))}
	write(t, filepath.Join(x.dir, "features/version/version.md"), "# Version\n\nShows the version.\n\n## Behavior\n\n`todo version` prints 1.\n")
	x.ai.replies["version"] = []answer{done("version.go", `package version

import "app/internal/command"

// Feature shows the version.
type Feature struct{}

func New(deps Deps) (*Feature, error) { return &Feature{}, nil }

func (f *Feature) Commands() []command.Command { return []command.Command{{Name: "version"}} }
`)}
	_, err := x.tryBuild()
	if err == nil || !strings.Contains(err.Error(), "not all of them together") || !strings.Contains(err.Error(), `the command "version" is defined twice`) {
		t.Fatalf("got error %v", err)
	}
}

func TestUnsafeAnswersAreRejected(t *testing.T) {
	t.Parallel()
	p := &spec.Project{Type: spec.CLI, Features: []*spec.Feature{{Name: "a"}, {Name: "b", DependsOn: []string{"a"}}, {Name: "c"}}}
	for _, test := range []struct{ name, content, want string }{
		{"../b.go", "package b", "not a valid file name"},
		{"/tmp/b.go", "package b", "not a valid file name"},
		{"b.sh", "", "not a valid file name"},
		{"deps.go", "package b", "written by the compiler"},
		{"b_test.go", "package b", "do not write tests"},
		{"b.go", "package main", "the package must be b"},
		{"b.go", "package b\nimport \"os/exec\"", "not allowed"},
		{"b.go", "package b\nimport \"C\"", "not allowed"},
		{"b.go", "package b\nimport \"github.com/x/y\"", "only Go's standard library"},
		{"b.go", "package b\nimport \"app/internal/features/c\"", "does not list \"c\""},
		{"b.go", "package b\nimport _ \"app/internal/features/a\"", ""},
		{"b.go", "package b\nimport _ \"app/internal/command\"", ""},
	} {
		_, err := checkFile(p, p.Feature("b"), test.name, test.content)
		if (err == nil) != (test.want == "") || err != nil && !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s %q: got %v, want %q", test.name, test.content, err, test.want)
		}
	}
}

// The services only accept schemas where objects are closed and list all their
// fields as required, and the fields must be the ones that parseAnswer reads.
func TestAnswerSchema(t *testing.T) {
	t.Parallel()
	var check func(path string, node map[string]any)
	check = func(path string, node map[string]any) {
		if items, ok := node["items"].(map[string]any); ok {
			check(path+"[]", items)
		}
		properties, ok := node["properties"].(map[string]any)
		if !ok {
			return
		}
		var required []string
		for _, name := range node["required"].([]any) {
			required = append(required, name.(string))
		}
		slices.Sort(required)
		if !slices.Equal(required, slices.Sorted(maps.Keys(properties))) || node["additionalProperties"] != false {
			t.Errorf("%s: required %v, additionalProperties %v", path, required, node["additionalProperties"])
		}
		for name, property := range properties {
			check(path+"."+name, property.(map[string]any))
		}
	}
	var schema, fields map[string]any
	if err := json.Unmarshal(answerSchema, &schema); err != nil {
		t.Fatal(err)
	}
	check("answer", schema)
	data, _ := json.Marshal(answer{})
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slices.Sorted(maps.Keys(fields)), slices.Sorted(maps.Keys(schema["properties"].(map[string]any)))) {
		t.Errorf("the schema and the answer type have different fields")
	}
}

func TestPublicInterface(t *testing.T) {
	t.Parallel()
	got, err := publicInterface(map[string]string{"a.go": `package a

import "fmt"

// Store keeps things.
type Store struct {
	Name string // shown to people
	secret int
}

// Get finds one.
func (s *Store) Get(id int) (string, error) { return fmt.Sprint(id), nil }

func (s *Store) hidden() {}

type private struct{}

func (p private) Exported() {}

const Max = 3
`})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"// Store keeps things.", "Name string", "// Get finds one.\nfunc (s *Store) Get(id int) (string, error)", "const Max = 3"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"secret", "Sprint", "hidden", "private", "Exported", "import"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unwanted %q in:\n%s", unwanted, got)
		}
	}
}
