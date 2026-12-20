// Package example parses and runs the examples written in feature files.
//
// Examples are the part of a spec that the compiler checks by itself, without
// asking the AI: each one is run against the real compiled program.
package example

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Kind says how the examples of a project are written and run.
type Kind string

const (
	CLI  Kind = "cli"  // $ todo add "Buy milk"
	HTTP Kind = "http" // > GET /notes
)

// Example is one fenced block: a list of steps that share a fresh, empty
// working directory (and, for HTTP, a fresh server).
type Example struct {
	Title string
	Line  int // line of the opening fence in the feature file
	Steps []Step
}

// Step is one command or one request, with what is expected back.
type Step struct {
	Line int

	// CLI
	Args     []string // without the program name
	Output   string
	ExitCode int

	// HTTP
	Method, Path   string
	Header         http.Header
	Body           string
	Status         int
	ResponseHeader http.Header
	ResponseBody   string
}

// Error is a mistake in how an example is written.
type Error struct {
	Line    int
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("line %d: %s", e.Line, e.Message) }

func errorf(line int, format string, args ...any) *Error {
	return &Error{Line: line, Message: fmt.Sprintf(format, args...)}
}

// Parse reads the body of one fenced block. line is the line of its opening
// fence, and program is the name that CLI examples must start with.
func Parse(kind Kind, program, title, body string, line int) (Example, error) {
	ex := Example{Title: title, Line: line}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	var err error
	if kind == CLI {
		ex.Steps, err = parseCLI(program, lines, line+1)
	} else {
		ex.Steps, err = parseHTTP(lines, line+1)
	}
	if err != nil {
		return ex, err
	}
	if len(ex.Steps) == 0 {
		return ex, errorf(line, "the example is empty")
	}
	return ex, checkVariables(ex)
}

var exitLine = regexp.MustCompile(`^\[exit (\d+)\]$`)

func parseCLI(program string, lines []string, first int) ([]Step, error) {
	var steps []Step
	var output []string
	finish := func() {
		if len(steps) == 0 {
			return
		}
		step := &steps[len(steps)-1]
		for len(output) > 0 && strings.TrimSpace(output[len(output)-1]) == "" {
			output = output[:len(output)-1]
		}
		if n := len(output); n > 0 {
			if m := exitLine.FindStringSubmatch(output[n-1]); m != nil {
				step.ExitCode, _ = strconv.Atoi(m[1])
				output = output[:n-1]
			}
		}
		step.Output = strings.Join(output, "\n")
		output = nil
	}
	for i, text := range lines {
		line := first + i
		command, isCommand := strings.CutPrefix(text, "$ ")
		if !isCommand {
			if len(steps) == 0 {
				if strings.TrimSpace(text) == "" {
					continue
				}
				return nil, errorf(line, "an example must start with a command, such as `$ %s ...`", program)
			}
			output = append(output, text)
			continue
		}
		finish()
		words, err := splitWords(command)
		if err != nil {
			return nil, errorf(line, "%v", err)
		}
		if len(words) == 0 || words[0] != program {
			return nil, errorf(line, "commands must start with `%s`, the project name in main.md", program)
		}
		steps = append(steps, Step{Line: line, Args: words[1:]})
	}
	finish()
	return steps, nil
}

// splitWords splits a command the way a shell would for plain words and quotes.
// No shell is involved, so its operators are rejected instead of being passed on
// as if they were arguments.
func splitWords(s string) ([]string, error) {
	var words []string
	var word strings.Builder
	inWord := false
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		switch r := runes[i]; {
		case r == ' ' || r == '\t':
			if inWord {
				words = append(words, word.String())
				word.Reset()
				inWord = false
			}
		case r == '\'' || r == '"':
			inWord = true
			closed := false
			for i++; i < len(runes); i++ {
				if runes[i] == r {
					closed = true
					break
				}
				if r == '"' && runes[i] == '\\' && i+1 < len(runes) && strings.ContainsRune(`"\`, runes[i+1]) {
					i++
				}
				word.WriteRune(runes[i])
			}
			if !closed {
				return nil, fmt.Errorf("a %c quote is never closed", r)
			}
		case strings.ContainsRune("|&;<>", r):
			return nil, fmt.Errorf("%q is a shell operator, and examples are not run in a shell; put it in quotes if it is part of the text", r)
		case r == '\\' && i+1 < len(runes):
			inWord = true
			i++
			word.WriteRune(runes[i])
		default:
			inWord = true
			word.WriteRune(r)
		}
	}
	if inWord {
		words = append(words, word.String())
	}
	return words, nil
}

var (
	requestLine = regexp.MustCompile(`^([A-Z]+) (/\S*)$`)
	statusLine  = regexp.MustCompile(`^(\d{3})(?: .*)?$`)
	headerLine  = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9-]*): (.*)$`)
)

func parseHTTP(lines []string, first int) ([]Step, error) {
	var steps []Step
	var body []string // of the part being read
	inBody := false
	part := byte(0) // '>' or '<'
	finish := func() {
		if part == 0 {
			return
		}
		step := &steps[len(steps)-1]
		text := strings.TrimSpace(strings.Join(body, "\n"))
		if part == '>' {
			step.Body = text
		} else {
			step.ResponseBody = text
		}
		body, inBody = nil, false
	}
	for i, raw := range lines {
		line := first + i
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if raw[0] != '>' && raw[0] != '<' {
			return nil, errorf(line, "lines must start with `>` (request) or `<` (response)")
		}
		text := strings.TrimPrefix(raw[1:], " ")
		if raw[0] != part {
			if raw[0] == '<' && part == 0 {
				return nil, errorf(line, "a response needs a request before it, such as `> GET /path`")
			}
			finish()
			part = raw[0]
			if part == '>' {
				if n := len(steps); n > 0 && steps[n-1].Status == 0 {
					return nil, errorf(line, "the previous request has no response")
				}
				m := requestLine.FindStringSubmatch(text)
				if m == nil {
					return nil, errorf(line, "a request must start with a method and a path, such as `> GET /path`")
				}
				steps = append(steps, Step{Line: line, Method: m[1], Path: m[2], Header: http.Header{}, ResponseHeader: http.Header{}})
			} else {
				m := statusLine.FindStringSubmatch(text)
				if m == nil {
					return nil, errorf(line, "a response must start with a status code, such as `< 200`")
				}
				steps[len(steps)-1].Status, _ = strconv.Atoi(m[1])
			}
			continue
		}
		if !inBody {
			if m := headerLine.FindStringSubmatch(text); m != nil {
				header := steps[len(steps)-1].Header
				if part == '<' {
					header = steps[len(steps)-1].ResponseHeader
				}
				header.Add(m[1], m[2])
				continue
			}
		}
		// Two requests in a row would otherwise be read as a request and its body.
		if part == '>' && requestLine.MatchString(text) {
			return nil, errorf(line, "the previous request has no response")
		}
		inBody = true
		body = append(body, text)
	}
	if part != 0 {
		finish()
		if steps[len(steps)-1].Status == 0 {
			return nil, errorf(steps[len(steps)-1].Line, "this request has no response, such as `< 200`")
		}
	}
	return steps, nil
}

// checkVariables makes sure every {{name}} that is sent was captured before.
func checkVariables(ex Example) error {
	var known []string
	for _, step := range ex.Steps {
		sent := slices.Clone(step.Args)
		sent = append(sent, step.Path, step.Body)
		received := []string{step.Output, step.ResponseBody}
		for _, values := range step.Header {
			sent = append(sent, values...)
		}
		for _, values := range step.ResponseHeader {
			received = append(received, values...)
		}
		for _, s := range sent {
			for _, m := range variable.FindAllStringSubmatch(s, -1) {
				if !slices.Contains(known, m[1]) {
					return errorf(step.Line, "{{%s}} is used before any expected output captures it", m[1])
				}
			}
		}
		for _, s := range received {
			for _, m := range variable.FindAllStringSubmatch(s, -1) {
				known = append(known, m[1])
			}
		}
	}
	return nil
}
