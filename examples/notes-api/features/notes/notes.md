# Notes

Creates notes and reads them back.

## Behavior

- A note has an `id`, a number that counts up from 1, and a `text`.
- `POST /notes` takes `{"text": ...}`, creates a note and answers 201 with it.
- The text must have at least one character that is not a space, and at most
  1000 characters. Otherwise the answer is 400.
- `GET /notes/{id}` answers with the note, or 404 if there is none.
- `GET /notes` answers with a list of all notes, oldest first.

## Examples

Creating a note and reading it:

```http
> POST /notes
> {"text": "Buy milk"}
< 201
< {"id": "{{id}}", "text": "Buy milk"}
> GET /notes/{{id}}
< 200
< Content-Type: application/json
< {"id": 1, "text": "Buy milk"}
```

An empty list:

```http
> GET /notes
< 200
< []
```

A text is required:

```http
> POST /notes
> {"text": "  "}
< 400
< {"error": "..."}
```

A note that does not exist:

```http
> GET /notes/7
< 404
< {"error": "..."}
```
