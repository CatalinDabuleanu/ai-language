# notes-api

An HTTP API that keeps short text notes for a small internal tool.

## Type

api

## Rules

- Notes are kept in memory, so they are gone when the server stops.
- Errors are JSON objects with one field, `error`, that explains the problem.
