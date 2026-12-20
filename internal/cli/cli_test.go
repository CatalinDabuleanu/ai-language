package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type result struct {
	code     int
	out, err string
}

func run(t *testing.T, env map[string]string, args ...string) result {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(t.Context(), args, func(name string) string { return env[name] }, &out, &errOut)
	return result{code, out.String(), errOut.String()}
}

// A new project goes all the way to a running program, through the real HTTP
// client of the openai provider.
func TestNewProjectBuilds(t *testing.T) {
	code := `package hello

import (
	"errors"
	"fmt"

	"app/internal/command"
)

// Feature greets people.
type Feature struct{}

func New(deps Deps) (*Feature, error) { return &Feature{}, nil }

func (f *Feature) Commands() []command.Command {
	return []command.Command{{Name: "hello", Usage: "<name>", Summary: "Greet somebody", Run: f.hello}}
}

func (f *Feature) hello(io command.IO, args []string) error {
	if len(args) == 0 {
		return errors.New("say whom to greet")
	}
	fmt.Fprintf(io.Out, "Hello, %s!\n", args[0])
	return nil
}
`
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		answer, _ := json.Marshal(map[string]any{
			"status": "done", "problems": []any{}, "needs": []any{}, "assumptions": []string{"Only the first name is greeted."},
			"files": []any{map[string]string{"name": "hello.go", "content": code}}, "deleted_files": []any{},
		})
		json.NewEncoder(w).Encode(map[string]any{
			"model":   "m",
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]string{"content": string(answer)}}},
			"usage":   map[string]int{"prompt_tokens": 100, "completion_tokens": 50},
		})
	}))
	defer server.Close()
	env := map[string]string{"OPENAI_API_KEY": "k", "OPENAI_BASE_URL": server.URL}
	dir := filepath.Join(t.TempDir(), "greeter")

	if r := run(t, nil, "new", dir); r.code != 0 {
		t.Fatal(r)
	}
	r := run(t, env, "build", dir, "--model", "m")
	for _, want := range []string{"hello: new, asking m", "2 examples pass", "assumed: Only the first", "AI: 1 call, 100 tokens in", "Rebuilt hello."} {
		if r.code != 0 || !strings.Contains(r.out, want) {
			t.Fatalf("want %q, got %+v", want, r)
		}
	}
	// Again, without a key.
	if r := run(t, nil, "build", dir); r.code != 0 || calls != 1 || !strings.Contains(r.out, "No AI calls needed.") {
		t.Errorf("second build, %d calls: %+v", calls, r)
	}
	if r := run(t, nil, "plan", dir); r.code != 0 || !strings.Contains(r.out, "keep      hello: up to date") {
		t.Errorf("plan: %+v", r)
	}
}

func TestNewAPIProjectIsValid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "greeter")
	if r := run(t, nil, "new", "--type", "api", dir); r.code != 0 {
		t.Fatal(r)
	}
	if r := run(t, nil, "check", dir); r.code != 0 || r.out != "greeter (api): 1 feature, 1 example, no errors\n" || r.err != "" {
		t.Errorf("got %+v", r)
	}
	if r := run(t, nil, "new", dir); r.code != 1 || !strings.Contains(r.err, "already exists") {
		t.Errorf("got %+v", r)
	}
}

func TestMistakes(t *testing.T) {
	for _, test := range []struct {
		args []string
		code int
		want string
	}{
		{nil, 2, "Usage:"},
		{[]string{"nope"}, 2, "unknown command"},
		{[]string{"build", "--nope"}, 2, "nope"},
		{[]string{"build", "--attempts", "0"}, 2, "must be a number from 1"},
		{[]string{"check", "a", "b"}, 2, `unexpected argument "b"`},
		{[]string{"check", t.TempDir()}, 1, "has no main.md"},
		{[]string{"new"}, 2, "what the project is called"},
		{[]string{"new", "Bad Name"}, 1, "the name can only have"},
		{[]string{"new", "x", "--type", "web"}, 2, "must be cli or api"},
	} {
		if r := run(t, nil, test.args...); r.code != test.code || !strings.Contains(r.err, test.want) {
			t.Errorf("%q: got %+v", test.args, r)
		}
	}
}
