package cli

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var newFiles = map[string]map[string]string{
	"cli": {
		"main.md": `# NAME

Say here what the program is for and who uses it.

## Type

cli

## Rules

- Keep messages short and friendly.
`,
		"features/hello/hello.md": `# Hello

Greets somebody by name.

## Behavior

- ` + "`NAME hello <name>`" + ` prints a greeting for that name.
- Without a name it fails and explains how to use the command.

## Examples

A greeting:

` + "```cli" + `
$ NAME hello Ana
Hello, Ana!
` + "```" + `

The name is missing:

` + "```cli" + `
$ NAME hello
error: ...
[exit 1]
` + "```" + `
`,
	},
	"api": {
		"main.md": `# NAME

Say here what the API is for and who uses it.

## Type

api

## Rules

- Errors are JSON objects with one field, ` + "`error`" + `, that explains the problem.
`,
		"features/hello/hello.md": `# Hello

Greets somebody by name.

## Behavior

- ` + "`GET /hello/{name}`" + ` answers with a greeting for that name, as JSON with one field, ` + "`message`" + `.

## Examples

A greeting:

` + "```http" + `
> GET /hello/Ana
< 200
< {"message": "Hello, Ana!"}
` + "```" + `
`,
	},
}

func (c *cli) new(args []string) error {
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	kind := flags.String("type", "cli", "")
	args, err := parse(flags, args, 1)
	if err != nil {
		return err
	}
	if len(args) == 0 {
		return fmt.Errorf("say what the project is called; %w", errUsage)
	}
	files, ok := newFiles[*kind]
	if !ok {
		return fmt.Errorf("the type must be cli or api (got %q); %w", *kind, errUsage)
	}
	dir := args[0]
	name := filepath.Base(dir)
	if !regexp.MustCompile(`^[a-z][a-z0-9-]*$`).MatchString(name) {
		return fmt.Errorf("the name can only have lowercase letters, digits and dashes, and starts with a letter (got %q)", name)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) > 0 {
		return fmt.Errorf("the folder %s already exists and is not empty", dir)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	write := func(path, text string) error {
		path = filepath.Join(dir, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		return os.WriteFile(path, []byte(strings.ReplaceAll(text, "NAME", name)), 0o644)
	}
	for path, text := range files {
		if err := write(path, text); err != nil {
			return err
		}
	}
	if err := write(".gitignore", "/bin/\n/.ailang/\n"); err != nil {
		return err
	}
	fmt.Fprintf(c.out, "Created %s. Describe the project in main.md and its features in features/, then run:\n  ailang build %s\n", dir, dir)
	return nil
}
