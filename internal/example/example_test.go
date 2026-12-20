package example

import (
	"slices"
	"strings"
	"testing"
)

func TestParseCLI(t *testing.T) {
	ex, err := Parse(CLI, "todo", "", "$ todo add \"Buy \\\"good\\\" milk\" 'a  b' c\\ d \"\"\nAdded\n\n  indented\n\n$ todo fail\nerror: no\n[exit 3]\n", 10)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"add", `Buy "good" milk`, "a  b", "c d", ""}; !slices.Equal(ex.Steps[0].Args, want) {
		t.Errorf("args: %q", ex.Steps[0].Args)
	}
	if got := ex.Steps[0].Output; got != "Added\n\n  indented" {
		t.Errorf("output: %q", got)
	}
	if s := ex.Steps[1]; s.ExitCode != 3 || s.Output != "error: no" || s.Line != 16 {
		t.Errorf("second step: %+v", s)
	}
}

func TestParseHTTP(t *testing.T) {
	ex, err := Parse(HTTP, "", "", "> POST /login?x=1\n> X-Key: abc\n> {\n>   \"a\": 1\n> }\n\n< 201 Created\n< Location: /me\n< {\"token\": \"{{t}}\"}\n> GET /me/{{t}}\n< 204\n", 1)
	if err != nil {
		t.Fatal(err)
	}
	s := ex.Steps[0]
	if s.Method != "POST" || s.Path != "/login?x=1" || s.Header.Get("X-Key") != "abc" || s.Body != "{\n  \"a\": 1\n}" ||
		s.Status != 201 || s.ResponseHeader.Get("Location") != "/me" || s.ResponseBody != `{"token": "{{t}}"}` {
		t.Errorf("first step: %+v", s)
	}
	if len(ex.Steps) != 2 || ex.Steps[1].Status != 204 {
		t.Errorf("steps: %+v", ex.Steps)
	}
}

func TestParseErrors(t *testing.T) {
	for _, test := range []struct {
		kind       Kind
		body, want string
	}{
		{CLI, "", "the example is empty"},
		{CLI, "todo add", "line 2: an example must start with a command"},
		{CLI, "$ other add", "commands must start with `todo`"},
		{CLI, "$ todo \"add", "never closed"},
		{CLI, "$ todo list | wc", "not run in a shell"},
		{CLI, "$ todo done {{n}}", "{{n}} is used before"},
		{HTTP, "GET /", "lines must start with"},
		{HTTP, "< 200", "a response needs a request"},
		{HTTP, "> get /", "must start with a method and a path"},
		{HTTP, "> GET /", "has no response"},
		{HTTP, "> GET /a\n> GET /b\n< 200", "line 3: the previous request has no response"},
		{HTTP, "> GET /\n< OK", "must start with a status code"},
		{HTTP, "> GET /{{id}}\n< 200", "{{id}} is used before"},
	} {
		if _, err := Parse(test.kind, "todo", "", test.body, 1); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%q: got %v, want %q", test.body, err, test.want)
		}
	}
}

func TestMatchText(t *testing.T) {
	for _, test := range []struct {
		expected, actual string
		want             bool
	}{
		{"a.b", "a.b", true},
		{"a.b", "axb", false},
		{"took ...ms", "took 12ms", true},
		{"took ...", "took 1\n2", false},
		{"first\n...\nlast", "first\na\nb\nlast", true},
		{"{{x}}-{{x}}", "1-1", true},
		{"{{x}}-{{x}}", "1-2", false},
		{"", "", true},
		{"", "a", false},
	} {
		if got := (vars{}).matchText(test.expected, test.actual); got != test.want {
			t.Errorf("%q with %q: got %v", test.expected, test.actual, got)
		}
	}
	v := vars{}
	if !v.matchText("id {{id}}", "id 7") || v["id"] != "7" || v.matchText("{{id}}", "8") || v.fill("/a/{{id}}") != "/a/7" {
		t.Errorf("variables: %v", v)
	}
}

func TestMatchBody(t *testing.T) {
	for _, test := range []struct{ expected, actual, want string }{
		{`{"a": 1, "b": [true, null]}`, `{"b":[true,null],"a":1.0}`, ""},
		{`{"a": "..."}`, `{"a": {"deep": 1}}`, ""},
		{`{"a": "x...z"}`, `{"a": "xyz"}`, ""},
		{`{"a": "{{n}}", "b": "{{n}}"}`, `{"a": 5, "b": 5}`, ""},
		{`{"a": "{{n}}", "b": "{{n}}"}`, `{"a": 5, "b": 6}`, `body.b: expected "{{n}}", got 6`},
		{`{"a": 1}`, `{"a": 2}`, "body.a: expected 1, got 2"},
		{`{"a": 1}`, `{"a": "1"}`, `body.a: expected 1, got "1"`},
		{`{"a": 1}`, `{}`, "body.a is missing"},
		{`{}`, `{"a": 1}`, "body.a is not in the example"},
		{`[1, 2]`, `[1]`, "expected 2 items, got 1"},
		{`{"a": 1}`, `oops`, "not JSON"},
		{`plain ...`, "plain text\n", ""},
		{`plain`, "other", "expected body"},
	} {
		got := (vars{}).matchBody(test.expected, test.actual)
		if (got == "") != (test.want == "") || !strings.Contains(got, test.want) {
			t.Errorf("%s with %s: got %q, want %q", test.expected, test.actual, got, test.want)
		}
	}
}
