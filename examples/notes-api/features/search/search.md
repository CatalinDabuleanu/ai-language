# Search

Finds notes by the words in them.

## Behavior

- `GET /search?q=<text>` answers with the notes that contain the text, oldest
  first. Upper and lower case do not matter.
- Without `q`, or with an empty one, the answer is 400.

## Depends on

- notes

## Examples

Finding a note:

```http
> POST /notes
> {"text": "Buy milk"}
< 201
> POST /notes
> {"text": "Call Ana"}
< 201
> GET /search?q=MILK
< 200
< [{"id": 1, "text": "Buy milk"}]
```

Nothing to search for:

```http
> GET /search
< 400
< {"error": "..."}
```
