package build

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

// answer is what the AI returns for one feature.
type answer struct {
	Status       string       `json:"status"`
	Problems     []problem    `json:"problems"`
	Needs        []need       `json:"needs"`
	Assumptions  []string     `json:"assumptions"`
	Files        []answerFile `json:"files"`
	DeletedFiles []string     `json:"deleted_files"`
}

type problem struct {
	Message    string `json:"message"`
	Suggestion string `json:"suggestion"`
}

type need struct {
	Feature string `json:"feature"`
	Request string `json:"request"`
}

type answerFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

const (
	statusDone    = "done"
	statusUnclear = "unclear"
	statusNeeds   = "needs"
)

// answerSchema is written out because the order matters: the AI fills in the
// fields from top to bottom, so it settles the status before it writes code.
// Every field must be required and every object closed, or services reject it.
var answerSchema = json.RawMessage(`{
  "type": "object",
  "properties": {
    "status": {
      "type": "string",
      "enum": ["done", "unclear", "needs"],
      "description": "done: the code is complete. unclear: the spec must be changed first. needs: a dependency must offer something more first."
    },
    "problems": {
      "type": "array",
      "description": "For unclear: what the author of the spec has to decide. Otherwise empty.",
      "items": {
        "type": "object",
        "properties": {
          "message": {"type": "string", "description": "What is missing or contradictory, in one sentence, quoting the spec where that helps."},
          "suggestion": {"type": "string", "description": "A sentence the author could add to the spec to settle it."}
        },
        "required": ["message", "suggestion"],
        "additionalProperties": false
      }
    },
    "needs": {
      "type": "array",
      "description": "For needs: what is missing from the dependencies. Otherwise empty.",
      "items": {
        "type": "object",
        "properties": {
          "feature": {"type": "string", "description": "Name of the dependency, as listed."},
          "request": {"type": "string", "description": "The exported function, method or type to add, with its signature and what it does."}
        },
        "required": ["feature", "request"],
        "additionalProperties": false
      }
    },
    "assumptions": {
      "type": "array",
      "description": "Small choices you made that the spec leaves open and its author may want to know, one short sentence each. Often empty.",
      "items": {"type": "string"}
    },
    "files": {
      "type": "array",
      "description": "New and changed files only, each with its complete content. Files you leave out stay as they are.",
      "items": {
        "type": "object",
        "properties": {
          "name": {"type": "string", "description": "File name without a folder, such as store.go."},
          "content": {"type": "string", "description": "The complete Go source."}
        },
        "required": ["name", "content"],
        "additionalProperties": false
      }
    },
    "deleted_files": {
      "type": "array",
      "description": "Existing files to remove. Usually empty.",
      "items": {"type": "string"}
    }
  },
  "required": ["status", "problems", "needs", "assumptions", "files", "deleted_files"],
  "additionalProperties": false
}`)

const systemIntro = `You are the code generator inside ailang, a compiler that turns feature descriptions written in markdown into a Go program.

A project has one main.md and one spec per feature. You are given one feature at a time and write the Go package for it. The compiler writes everything else: main.go, go.mod, and deps.go in each feature package. It then compiles the program and runs the examples from the spec against it. If something fails, you are asked again with the errors.

# Rules for the code

- Use only Go 1.24's standard library, without os/exec, syscall, unsafe, plugin or cgo. A dependency is imported as "app/internal/features/<package>", and only if it is listed for this feature.
- Write clear, idiomatic, efficient code. Put a short doc comment on exported identifiers that other features may use. Export nothing else beyond what is required.
- Implement the whole Behavior section in general terms. The examples illustrate it; never special-case the values that appear in them.
- Return errors with a message that helps the person using the program. Do not panic and do not ignore errors.
- Do not write tests.
- Keep state in the Feature value, not in package variables.

# Changing existing code

When the feature already has code, change only what the request calls for. Keep everything else as it is, including exported identifiers, because other features may use them. If the existing code already does what is asked, return done with no files.

# When the spec is not enough

Return unclear only when the spec contradicts itself, or leaves out something that people using the program would notice and where sensible programmers would choose differently. Report every such problem at once. For details with an obvious or harmless answer, choose the simplest one and mention it under assumptions.

Return needs only when a dependency does not export something this feature cannot work without. Never copy a dependency's logic or data access into this feature to avoid asking.
`

const placeholders = `
In expected results, "..." stands for any text, and {{name}} for any text that must be the same wherever {{name}} appears again in the block. Neither is part of the real output.
`

const cliContract = `
# The package of a feature (command line program)

deps.go already defines ` + "`type Deps struct`" + `, with one field per listed dependency, such as ` + "`Store *storefeature.Feature`" + `. Your code must define:

    // Feature is <what it is>.
    type Feature struct { ... }

    func New(deps Deps) (*Feature, error)

    func (f *Feature) Commands() []command.Command

New runs at the start of every command, so it must not print, and should leave slow work for when it is needed. Commands may return nil if the feature only serves other features.

The package "app/internal/command" offers:

    type Command struct {
        Name    string // the first argument, such as "add"; "" runs when no other command matches
        Usage   string // arguments after the name, such as "<text>"
        Summary string // one line for the help
        Run     func(io IO, args []string) error // args come after the name
    }
    type IO struct { In io.Reader; Out, Err io.Writer }
    func Fail(code int, format string, args ...any) error // an error with its own exit code

Write results to io.Out. A returned error is printed as "error: <message>" and ends the program with exit code 1, or the code given to Fail. Do not call os.Exit. The help command and unknown commands are handled for you.

# How to read the examples

A line that starts with "$ " is a command. The lines after it are everything the command prints, Out and Err together, and must match exactly. "[exit 1]" is the exit code and is not printed; without it the code must be 0. Each block starts in an empty folder, which its commands share.
` + placeholders

const apiContract = `
# The package of a feature (HTTP API)

deps.go already defines ` + "`type Deps struct`" + `, with one field per listed dependency, such as ` + "`Users *usersfeature.Feature`" + `. Your code must define:

    // Feature is <what it is>.
    type Feature struct { ... }

    func New(deps Deps) (*Feature, error)

    func (f *Feature) Routes(mux *http.ServeMux)

New runs once when the server starts. Routes registers handlers with method patterns such as "GET /notes/{id}", and may do nothing if the feature only serves other features. The compiler starts the server and shuts it down.

Handlers run at the same time, so protect shared state. Send JSON with Content-Type application/json unless the spec says otherwise, limit the size of request bodies, and answer invalid input with a 4xx status.

# How to read the examples

Lines that start with ">" are a request: method and path, then headers, then the body. Lines that start with "<" are the response: status, then headers, then the body. JSON bodies are compared by meaning and must not have other fields. A response without a body in the example may have any. Each block starts with a new server in an empty folder.
` + placeholders

// systemPrompt is the same for all features, so providers can cache it.
func systemPrompt(p *spec.Project) string {
	contract := cliContract
	if p.Type == spec.API {
		contract = apiContract
	}
	var b strings.Builder
	b.WriteString(systemIntro + contract)
	fmt.Fprintf(&b, "\n# This project\n\nName: %s\n\n", p.Name)
	tag(&b, "purpose", p.Purpose)
	if p.Rules != "" {
		b.WriteString("These rules apply to every feature:\n\n")
		tag(&b, "rules", p.Rules)
	}
	return b.String()
}

func tag(b *strings.Builder, name, body string) {
	fmt.Fprintf(b, "<%s>\n%s\n</%s>\n\n", name, strings.Trim(body, "\n"), name)
}

// task is everything the AI needs to know to write one feature.
type task struct {
	feature    *spec.Feature
	files      map[string]string // the existing code, or the last attempt
	oldSpec    string            // the spec that the existing code was written for
	oldMain    string            // main.md at that time
	interfaces map[string]string // of the dependencies
	failure    string            // what is wrong with the code in files
	request    string            // something another feature needs from this one
	note       string            // why an earlier answer could not be used
	// assumptions were made when files was written.
	assumptions []string
}

// maxFailure limits how much error output is sent; the first errors matter most.
const maxFailure = 20_000

func (t task) prompt(p *spec.Project) string {
	f := t.feature
	var b strings.Builder
	fmt.Fprintf(&b, "Feature: %s\nGo package: %s\n\n", f.Name, f.Package())
	tag(&b, "spec", f.Source)

	for _, name := range f.DependsOn {
		dep := p.Feature(name)
		fmt.Fprintf(&b, "Dependency %q, available as deps.%s. What its package exports:\n\n", name, dep.Field())
		tag(&b, "interface", t.interfaces[name])
	}
	if dependents := p.Dependents(f.Name); len(dependents) > 0 {
		b.WriteString("These features depend on this one. Export what they will need from it, but do not do their work here:\n\n")
		for _, d := range dependents {
			tag(&b, "dependent", d.Name+"\n\n"+d.Purpose+"\n\n"+d.Behavior)
		}
	}

	if len(t.files) > 0 {
		b.WriteString("The code of this feature so far:\n\n")
		for _, name := range slices.Sorted(maps.Keys(t.files)) {
			fmt.Fprintf(&b, "<file name=%q>\n%s</file>\n\n", name, t.files[name])
		}
		if len(t.assumptions) > 0 {
			b.WriteString("Assumptions made for that code. Follow them where the spec is still silent, and list the ones that still apply again:\n\n")
			tag(&b, "assumptions", "- "+strings.Join(t.assumptions, "\n- "))
		}
		if t.oldMain != "" && plain(t.oldMain) != plain(p.Source) {
			b.WriteString("main.md changed since that code was written:\n\n")
			tag(&b, "diff", diffLines(plain(t.oldMain), plain(p.Source)))
		}
		if t.oldSpec != "" && plain(t.oldSpec) != plain(f.Source) {
			b.WriteString("The spec changed since that code was written:\n\n")
			tag(&b, "diff", diffLines(plain(t.oldSpec), plain(f.Source)))
		}
	}

	switch {
	case t.request != "":
		b.WriteString("Another feature needs more from this one. Add it without changing what exists:\n\n")
		tag(&b, "request", t.request)
	case len(t.files) == 0:
		b.WriteString("Write this feature.\n\n")
	default:
		b.WriteString("Bring the code in line with the spec.\n\n")
	}
	if t.failure != "" {
		b.WriteString("The code above does not work yet. Find the cause and fix it. If an example contradicts the rest of the spec, return unclear.\n\n")
		failure := t.failure
		if len(failure) > maxFailure {
			failure = strings.ToValidUTF8(failure[:maxFailure], "") + "\n(the rest is left out)"
		}
		tag(&b, "errors", failure)
	}
	if t.note != "" {
		b.WriteString(t.note + "\n")
	}
	return strings.TrimSpace(b.String())
}

// parseAnswer reads the AI's JSON. Services without strict schemas may wrap it
// in a code block or use a status that does not fit the rest.
func parseAnswer(raw string) (answer, error) {
	var a answer
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		_, raw, _ = strings.Cut(raw, "\n")
		raw = strings.TrimSuffix(strings.TrimSpace(raw), "```")
	}
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return a, fmt.Errorf("the answer is not the expected JSON: %w", err)
	}
	switch {
	case a.Status != statusDone && a.Status != statusUnclear && a.Status != statusNeeds:
		return a, fmt.Errorf("the answer has an unknown status %q", a.Status)
	case a.Status == statusUnclear && len(a.Problems) == 0:
		return a, errors.New("the answer says the spec is unclear but not why")
	case a.Status == statusNeeds && len(a.Needs) == 0:
		return a, errors.New("the answer says a dependency lacks something but not what")
	}
	return a, nil
}
