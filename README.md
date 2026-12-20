# ailang

Programs written as markdown. You describe a project and its features in `.md`
files; an AI of your choice writes the Go code; the compiler checks that code
against the examples in your files and builds a fast, self-contained program.

When you change something, only the features that need it are rebuilt.

This is a first version. It builds command line programs (`cli`) and HTTP APIs
(`api`).

## Try it

You need [Go](https://go.dev/dl) 1.27 or later, and either a Claude API key or a
Claude subscription.

```bash
go build -o ailang ./cmd/ailang
export ANTHROPIC_API_KEY=...        # or: ant auth login
./ailang build examples/todo
examples/todo/bin/todo add "Buy milk"
```

With a Claude subscription (Pro, Max and so on) instead, sign in to
[Claude Code](https://code.claude.com) by running `claude` once, then:

```bash
./ailang build --provider claude-code examples/todo
```

Start your own project with `./ailang new my-app` (or `--type api`). To run `ailang`
from any folder, move the file to one that is on your `PATH`.

| Command | What it does | Uses the AI |
|---|---|---|
| `ailang new <name>` | creates a project to start from | no |
| `ailang check` | finds mistakes in the `.md` files | no |
| `ailang plan` | shows what a build would do | no |
| `ailang build` | builds `bin/<name>` | only for what changed |

## A project

```
my-app/
  main.md                  what the project is, its type, rules for all features
  features/
    tasks/tasks.md         one folder and one file per feature
    done/done.md
  generated/               the Go code; do not edit, do commit
  build.lock               what the code was built from; do commit
  bin/  .ailang/           the program, and the cache; do not commit
```

### main.md

| Part | |
|---|---|
| `# name` | the program's name, in lowercase |
| text under the title, or `## Purpose` | what the project is for |
| `## Type` | `cli` or `api` |
| `## Rules` (optional) | what every feature must respect |

### features/name/name.md

| Part | |
|---|---|
| `# Title` | |
| text under the title, or `## Purpose` (optional) | why the feature exists |
| `## Behavior` | what it does; be precise about what people will notice |
| `## Depends on` (optional) | a list of features it uses, such as `- tasks` |
| `## Examples` | how to check it; see below |

Any other `## ` section is an error, so nothing you write is silently ignored.
Use `### ` headings to structure long sections.

### Examples

Examples are not just documentation. The compiler runs every one of them against
the real program, and a build fails if one does not hold. Each block starts with
an empty folder and, for APIs, a new server.

In a `cli` project, write what you would see in a terminal. Anything that fails
also needs its exit code:

    ```cli
    $ todo add "Buy milk"
    Added 1: Buy milk
    $ todo done 99
    error: ...
    [exit 1]
    ```

In an `api` project, `>` is what is sent and `<` is what comes back: a status,
then optional headers, then an optional body. JSON is compared by meaning, and
extra fields count as a difference:

    ```http
    > POST /notes
    > {"text": "Buy milk"}
    < 201
    < {"id": "{{id}}", "text": "Buy milk"}
    > GET /notes/{{id}}
    < 200
    ```

`...` matches anything. `{{name}}` matches anything too, and remembers it for the
following lines.

## What gets rebuilt

| You change | What happens |
|---|---|
| nothing, or only formatting | no AI call |
| a feature's purpose, behavior or dependencies | the AI edits that feature's code; it sees the old code and what changed |
| only a feature's examples | they are run; the AI is asked only if one fails |
| a feature that others depend on | the others are compiled and checked again; the AI is asked only if one broke |
| the rules or the type in `main.md` | the AI looks at every feature |
| back to an earlier version | the old code comes from the cache, without the AI |

A build that fails leaves `generated/` as it was, and features that did work are
not paid for again in the next one.

If a spec is too vague, the build stops and says what to decide, like any other
compile error. Small choices that the AI made are printed as `assumed:` and kept
in `build.lock`.

## Choosing the AI

| `--provider` | Service | Settings |
|---|---|---|
| `anthropic` (default) | Claude API, model `claude-opus-5-5` | `ANTHROPIC_API_KEY`, or sign in with `ant auth login` |
| `claude-code` | your Claude subscription, through Claude Code | Claude Code installed and signed in |
| `openai` | OpenAI | `OPENAI_API_KEY` and `--model` |
| `openai` | services with an OpenAI-compatible API | also `OPENAI_BASE_URL` |

`--provider` and `--model`, or `AILANG_PROVIDER` and `AILANG_MODEL`, pick one
explicitly. Changing the model does not rebuild anything.

With `claude-code`, `ailang` runs the `claude` program that you are signed in
to, without its tools, `CLAUDE.md` files, plugins or MCP servers. It never reads
your sign-in itself. It hides `ANTHROPIC_API_KEY` from Claude Code, which would
otherwise use the key instead of your plan. The model is the one Claude Code
picks for your plan, unless you choose one with `--model` (`opus`, `sonnet`, or
a full name). Builds count against your plan's usage limits, which assume
ordinary, individual use. Anthropic's
[terms](https://code.claude.com/docs/en/legal-and-compliance) let you sign in to
Claude Code with your own subscription, but not route other people's requests
through Claude plan sign-ins: if you offer `ailang` to others, they should use
the API.

Your `.md` files and the generated code are sent to that service. For Claude, if
a safety filter declines a request, the API may answer with another Claude model;
`build.lock` records which model wrote each feature.

## Safety

A build runs AI-written code on your computer to check the examples. That code
may only use Go's standard library, without the packages that start other
programs or bypass memory safety. It runs in a temporary folder and does not get
your environment variables, so it cannot read API keys from there. This is not a
real sandbox, though: the code could still read files or use the network. Build
projects you do not trust in a container or virtual machine.

## Limits of this version

- Only Go's standard library, so no database drivers yet. Store data in files or
  in memory.
- Features are generated one after the other.
- No web pages or frontends yet.

## Working on ailang

```bash
go test ./...
```

The tests need the Go toolchain but no API key: they replace the AI with a script
and run everything else for real.

| Package | |
|---|---|
| `internal/spec` | reads and checks the `.md` files |
| `internal/example` | parses, runs and compares examples |
| `internal/build` | decides what to rebuild, asks the AI, checks, publishes |
| `internal/ai` | Claude API, Claude Code and OpenAI-compatible services |
| `internal/cli` | the commands |
