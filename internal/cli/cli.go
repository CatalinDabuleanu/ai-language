// Package cli is the ailang command line.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/CatalinDabuleanu/ai-language/internal/ai"
	"github.com/CatalinDabuleanu/ai-language/internal/build"
	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

const usage = `ailang compiles a project described in markdown into a Go program.

Usage:
  ailang new <name> [--type cli|api]   start a project in a new folder
  ailang check [folder]                check the .md files, without the AI
  ailang plan [folder]                 show what a build would do, without the AI
  ailang build [folder]                build bin/<name>, rebuilding only what changed

Build options:
  --provider <name>   AI service (AILANG_PROVIDER), see below
  --model <model>     model to use (AILANG_MODEL)
  --attempts <n>      tries per feature before giving up (default 3)
  --discard-edits     overwrite changes made by hand in generated/

AI services:
  anthropic     the Claude API, the default: ANTHROPIC_API_KEY, or a sign-in with "ant auth login"
  claude-code   your Claude subscription, through Claude Code: run "claude" once to sign in
  openai        OPENAI_API_KEY; set OPENAI_BASE_URL as well for compatible services
`

var errUsage = errors.New("run `ailang help` to see how to use it")

// Run runs one command and returns the exit code.
func Run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer) int {
	c := &cli{getenv: getenv, out: stdout, err: stderr}
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	var err error
	switch args[0] {
	case "new":
		err = c.new(args[1:])
	case "check":
		err = c.check(args[1:])
	case "plan":
		err = c.plan(args[1:])
	case "build":
		err = c.build(ctx, args[1:])
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
	default:
		err = fmt.Errorf("unknown command %q; %w", args[0], errUsage)
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		fmt.Fprintln(stderr, "stopped; generated/ was not changed")
		return 130
	case errors.Is(err, errReported):
		return 1
	}
	fmt.Fprintln(stderr, "error:", err)
	if errors.Is(err, errUsage) {
		return 2
	}
	return 1
}

// errReported ends a command whose problems were already printed.
var errReported = errors.New("reported")

type cli struct {
	getenv   func(string) string
	out, err io.Writer
}

// parse reads flags before and after the arguments and returns the arguments.
func parse(flags *flag.FlagSet, args []string, most int) ([]string, error) {
	flags.SetOutput(io.Discard)
	var rest []string
	for {
		if err := flags.Parse(args); err != nil {
			return nil, fmt.Errorf("%w; %w", err, errUsage)
		}
		if flags.NArg() == 0 {
			break
		}
		rest = append(rest, flags.Arg(0))
		args = flags.Args()[1:]
	}
	if len(rest) > most {
		return nil, fmt.Errorf("unexpected argument %q; %w", rest[most], errUsage)
	}
	return rest, nil
}

// load reads the project and prints what is wrong with it.
func (c *cli) load(args []string) (*spec.Project, error) {
	dir := "."
	if len(args) > 0 {
		dir = args[0]
	}
	p, problems, err := spec.Load(dir)
	if err != nil {
		return nil, err
	}
	for _, problem := range problems {
		fmt.Fprintln(c.err, problem)
	}
	if spec.HasErrors(problems) {
		return nil, errReported
	}
	return p, nil
}

func (c *cli) check(args []string) error {
	args, err := parse(flag.NewFlagSet("check", flag.ContinueOnError), args, 1)
	if err != nil {
		return err
	}
	p, err := c.load(args)
	if err != nil {
		return err
	}
	examples := 0
	for _, f := range p.Features {
		examples += len(f.Examples)
	}
	fmt.Fprintf(c.out, "%s (%s): %s, %s, no errors\n", p.Name, p.Type, count(len(p.Features), "feature"), count(examples, "example"))
	return nil
}

func (c *cli) plan(args []string) error {
	flags := flag.NewFlagSet("plan", flag.ContinueOnError)
	discard := flags.Bool("discard-edits", false, "")
	args, err := parse(flags, args, 1)
	if err != nil {
		return err
	}
	p, err := c.load(args)
	if err != nil {
		return err
	}
	steps, err := build.Plan(p, *discard)
	if err != nil {
		return err
	}
	for _, step := range steps {
		fmt.Fprintf(c.out, "  %-9s %s: %s\n", step.Action, step.Feature, step.Reason)
	}
	return nil
}

func (c *cli) build(ctx context.Context, args []string) error {
	attempts := 3
	flags := flag.NewFlagSet("build", flag.ContinueOnError)
	provider := flags.String("provider", c.getenv("AILANG_PROVIDER"), "")
	model := flags.String("model", c.getenv("AILANG_MODEL"), "")
	flags.Func("attempts", "", func(s string) (err error) {
		if attempts, err = strconv.Atoi(s); err != nil || attempts < 1 {
			return errors.New("must be a number from 1")
		}
		return nil
	})
	discard := flags.Bool("discard-edits", false, "")
	args, err := parse(flags, args, 1)
	if err != nil {
		return err
	}
	p, err := c.load(args)
	if err != nil {
		return err
	}
	fmt.Fprintf(c.out, "%s (%s), %s\n", p.Name, p.Type, count(len(p.Features), "feature"))
	result, err := build.Build(ctx, p, build.Options{
		Provider: func() (ai.Provider, error) {
			return ai.New(ai.Config{Provider: *provider, Model: *model, Getenv: c.getenv})
		},
		Attempts:     attempts,
		DiscardEdits: *discard,
		Out:          c.out,
	})
	if result.Calls > 0 {
		fmt.Fprintf(c.out, "AI: %s, %d tokens in (%d cached), %d tokens out\n",
			count(result.Calls, "call"), result.Usage.Input, result.Usage.Cached, result.Usage.Output)
	}
	var unclear *build.UnclearError
	if errors.As(err, &unclear) {
		fmt.Fprintln(c.err, unclear)
		return errReported
	}
	if err != nil {
		return err
	}
	switch {
	case len(result.Rebuilt) > 0:
		fmt.Fprintf(c.out, "Rebuilt %s. ", strings.Join(result.Rebuilt, ", "))
	case result.Calls == 0:
		fmt.Fprint(c.out, "No AI calls needed. ")
	}
	program, err := filepath.Rel(".", result.Program)
	if err != nil {
		program = result.Program
	}
	fmt.Fprintf(c.out, "Program: %s\n", program)
	return nil
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}
