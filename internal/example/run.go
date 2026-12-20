package example

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

const (
	stepTimeout  = 10 * time.Second
	startTimeout = 10 * time.Second
	maxOutput    = 1 << 20
)

// Failure is an example whose result differs from what the spec says.
type Failure struct {
	Example Example
	Step    Step
	Detail  string
}

func (f Failure) String() string {
	title := f.Example.Title
	if title == "" {
		title = "example"
	}
	return fmt.Sprintf("%s (line %d)\n%s", title, f.Step.Line, f.Detail)
}

// Run runs the examples against a compiled program and returns the ones that
// fail. The error is for problems that are not the program's fault.
func Run(ctx context.Context, kind Kind, program string, examples []Example) ([]Failure, error) {
	var failures []Failure
	for _, ex := range examples {
		failure, err := runOne(ctx, kind, program, ex)
		if err != nil {
			return nil, err
		}
		if failure != nil {
			failures = append(failures, *failure)
		}
	}
	return failures, ctx.Err()
}

func runOne(ctx context.Context, kind Kind, program string, ex Example) (*Failure, error) {
	dir, err := os.MkdirTemp("", "ailang-example-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if kind == CLI {
		return runCLI(ctx, program, dir, ex)
	}
	return runHTTP(ctx, program, dir, ex)
}

// command prepares the program with a minimal environment: it must not see the
// user's API keys or home folder, and its output must not depend on the machine.
func command(ctx context.Context, program, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "TMPDIR=" + dir, "TZ=UTC", "LANG=C", "ADDR=127.0.0.1:0"}
	cmd.WaitDelay = time.Second
	return cmd
}

func runCLI(ctx context.Context, program, dir string, ex Example) (*Failure, error) {
	known := vars{}
	for _, step := range ex.Steps {
		args := make([]string, len(step.Args))
		for i, arg := range step.Args {
			args[i] = known.fill(arg)
		}
		stepCtx, cancel := context.WithTimeout(ctx, stepTimeout)
		cmd := command(stepCtx, program, dir, args...)
		output := &limitedBuffer{}
		cmd.Stdout, cmd.Stderr = output, output
		err := cmd.Run()
		timedOut := stepCtx.Err() != nil && ctx.Err() == nil
		cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fail := func(format string, a ...any) (*Failure, error) {
			detail := fmt.Sprintf("command: %s\n", strings.Join(quoteAll(args), " ")) + fmt.Sprintf(format, a...)
			return &Failure{Example: ex, Step: step, Detail: detail}, nil
		}
		actual := normalize(output.String())
		if timedOut {
			return fail("still running after %s. Output so far:\n%s", stepTimeout, actual)
		}
		var exit *exec.ExitError
		if err != nil && !errors.As(err, &exit) {
			return nil, fmt.Errorf("run %s: %w", program, err)
		}
		if !known.matchText(normalize(step.Output), actual) {
			return fail("expected output:\n%s\ngot:\n%s", orNothing(normalize(step.Output)), orNothing(actual))
		}
		if code := cmd.ProcessState.ExitCode(); code != step.ExitCode {
			return fail("expected exit code %d, got %d. Output:\n%s", step.ExitCode, code, orNothing(actual))
		}
	}
	return nil, nil
}

func runHTTP(ctx context.Context, program, dir string, ex Example) (*Failure, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := command(ctx, program, dir)
	logs := &limitedBuffer{}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	cmd.Stdout = logs
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, fmt.Errorf("run %s: %w", program, err)
	}
	address := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		reader := bufio.NewReader(stderr)
		for {
			line, err := reader.ReadString('\n')
			logs.Write([]byte(line))
			if _, url, ok := strings.Cut(line, "listening on "); ok {
				select {
				case address <- strings.TrimSpace(url):
				default:
				}
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		cancel()
		<-done
		cmd.Wait()
	}()

	fail := func(step Step, format string, a ...any) (*Failure, error) {
		detail := fmt.Sprintf(format, a...)
		if text := normalize(logs.String()); strings.Contains(text, "panic") {
			detail += "\nserver log:\n" + text
		}
		return &Failure{Example: ex, Step: step, Detail: detail}, nil
	}

	var base string
	select {
	case base = <-address:
	case <-done:
		return fail(ex.Steps[0], "the server stopped while starting:\n%s", logs.String())
	case <-time.After(startTimeout):
		return fail(ex.Steps[0], "the server did not start within %s:\n%s", startTimeout, logs.String())
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	client := &http.Client{
		Timeout:       stepTimeout,
		Transport:     &http.Transport{DisableKeepAlives: true, Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	known := vars{}
	for _, step := range ex.Steps {
		path, body := known.fill(step.Path), known.fill(step.Body)
		what := fmt.Sprintf("request: %s %s", step.Method, path)
		if body != "" {
			what += "\n" + body
		}
		req, err := http.NewRequestWithContext(ctx, step.Method, base+path, strings.NewReader(body))
		if err != nil {
			return fail(step, "%s\nthis request cannot be sent: %v", what, err)
		}
		if json.Valid([]byte(body)) {
			req.Header.Set("Content-Type", "application/json")
		}
		for name, values := range step.Header {
			req.Header.Del(name)
			for _, value := range values {
				req.Header.Add(name, known.fill(value))
			}
		}
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return fail(step, "%s\nno response: %v", what, err)
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, maxOutput))
		res.Body.Close()
		if err != nil {
			return fail(step, "%s\nthe response was cut off: %v", what, err)
		}
		if res.StatusCode != step.Status {
			return fail(step, "%s\nexpected status %d, got %d with body:\n%s", what, step.Status, res.StatusCode, orNothing(normalize(string(data))))
		}
		for name, values := range step.ResponseHeader {
			if actual := res.Header.Get(name); !known.matchText(values[0], actual) {
				return fail(step, "%s\nexpected header %s: %s, got %q", what, name, values[0], actual)
			}
		}
		if step.ResponseBody != "" {
			if diff := known.matchBody(step.ResponseBody, string(data)); diff != "" {
				return fail(step, "%s\n%s", what, diff)
			}
		}
	}
	return nil, nil
}

// normalize ignores the differences people do not see: line endings, spaces at
// the end of a line and blank lines at the end.
func normalize(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], " \t")
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

func orNothing(s string) string {
	if s == "" {
		return "(nothing)"
	}
	return s
}

func quoteAll(args []string) []string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = fmt.Sprintf("%q", arg)
	}
	return quoted
}

// limitedBuffer keeps the first part of what is written to it, so a program
// that prints forever cannot fill the memory.
type limitedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := maxOutput - b.buf.Len(); room > 0 {
		b.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
