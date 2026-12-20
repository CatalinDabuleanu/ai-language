# Done

Marks tasks as done.

## Behavior

- `todo done <number>` ticks the task and prints `Done: ` and its text.
- If there is no task with that number, or it is not a number, the command fails
  with a message that repeats what was typed.
- Ticking a task twice is fine.

## Depends on

- tasks

## Examples

Ticking a task:

```cli
$ todo add "Buy milk"
Added {{number}}: Buy milk
$ todo done {{number}}
Done: Buy milk
$ todo list
1. [x] Buy milk
```

A number that does not exist:

```cli
$ todo done 99
error: ...99...
[exit 1]
```
