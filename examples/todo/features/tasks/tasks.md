# Tasks

Adds tasks and shows them.

## Behavior

- `todo add <text>` saves a task and prints its number and text. Several words
  are joined with spaces. Numbers start at 1 and are never reused.
- `todo add` without any text fails.
- `todo list` prints all tasks in the order they were added, one per line, with
  a box that is ticked when the task is done.
- With no tasks, `todo list` prints `Nothing to do.`

## Examples

Adding and listing:

```cli
$ todo add "Buy milk"
Added 1: Buy milk
$ todo add Call Ana
Added 2: Call Ana
$ todo list
1. [ ] Buy milk
2. [ ] Call Ana
```

An empty list:

```cli
$ todo list
Nothing to do.
```

A task needs a text:

```cli
$ todo add
error: ...
[exit 1]
```
