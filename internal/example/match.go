package example

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Expected text can hold two kinds of placeholder:
//
//	...       matches anything
//	{{name}}  matches anything and remembers it; later uses must be the same
var (
	placeholder = regexp.MustCompile(`\.\.\.|\{\{([A-Za-z_][A-Za-z0-9_]*)\}\}`)
	variable    = regexp.MustCompile(`\{\{([A-Za-z_][A-Za-z0-9_]*)\}\}`)
)

type vars map[string]string

// fill replaces the {{name}} placeholders in text that is about to be sent.
func (v vars) fill(s string) string {
	return variable.ReplaceAllStringFunc(s, func(m string) string {
		return v[m[2:len(m)-2]]
	})
}

// matchText compares whole texts, capturing new variables when they match.
func (v vars) matchText(expected, actual string) bool {
	var pattern strings.Builder
	var names []string
	pattern.WriteString(`^`)
	for i, line := range strings.Split(expected, "\n") {
		if i > 0 {
			pattern.WriteString(`\n`)
		}
		if strings.TrimSpace(line) == "..." {
			pattern.WriteString(`(?s:.*?)`) // a line of its own stands for any number of lines
			continue
		}
		last := 0
		for _, m := range placeholder.FindAllStringSubmatchIndex(line, -1) {
			pattern.WriteString(regexp.QuoteMeta(line[last:m[0]]))
			last = m[1]
			if m[2] < 0 {
				pattern.WriteString(`.*?`)
				continue
			}
			name := line[m[2]:m[3]]
			if known, ok := v[name]; ok {
				pattern.WriteString(regexp.QuoteMeta(known))
				continue
			}
			names = append(names, name)
			pattern.WriteString(`(.+?)`)
		}
		pattern.WriteString(regexp.QuoteMeta(line[last:]))
	}
	pattern.WriteString(`$`)
	re, err := regexp.Compile(pattern.String())
	if err != nil {
		return expected == actual
	}
	m := re.FindStringSubmatch(actual)
	if m == nil {
		return false
	}
	found := vars{}
	for i, name := range names {
		if old, ok := found[name]; ok && old != m[i+1] {
			return false
		}
		found[name] = m[i+1]
	}
	maps.Copy(v, found)
	return true
}

// matchBody compares JSON by meaning and anything else as text. It returns a
// description of the first difference, or "".
func (v vars) matchBody(expected, actual string) string {
	want, err := decodeJSON(expected)
	if err != nil {
		if v.matchText(strings.TrimSpace(expected), strings.TrimSpace(actual)) {
			return ""
		}
		return fmt.Sprintf("expected body:\n%s\ngot:\n%s", expected, actual)
	}
	got, err := decodeJSON(actual)
	if err != nil {
		return fmt.Sprintf("expected a JSON body:\n%s\ngot something that is not JSON:\n%s", expected, actual)
	}
	if diff := v.matchJSON("body", want, got); diff != "" {
		return fmt.Sprintf("%s\nfull body: %s", diff, actual)
	}
	return ""
}

func decodeJSON(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("more than one JSON value")
	}
	return value, nil
}

func (v vars) matchJSON(path string, want, got any) string {
	different := func() string {
		return fmt.Sprintf("%s: expected %s, got %s", path, encodeJSON(want), encodeJSON(got))
	}
	switch want := want.(type) {
	case string:
		if want == "..." {
			return ""
		}
		actual, isString := got.(string)
		if !isString {
			// A lone {{name}} may also stand for a number or a boolean.
			if m := variable.FindString(want); m != want || m == "" {
				return different()
			}
			switch got.(type) {
			case json.Number, bool:
				actual = fmt.Sprint(got)
			default:
				return different()
			}
		}
		if !v.matchText(want, actual) {
			return different()
		}
	case map[string]any:
		actual, ok := got.(map[string]any)
		if !ok {
			return different()
		}
		for _, key := range slices.Sorted(maps.Keys(want)) {
			value, ok := actual[key]
			if !ok {
				return fmt.Sprintf("%s.%s is missing", path, key)
			}
			if diff := v.matchJSON(path+"."+key, want[key], value); diff != "" {
				return diff
			}
		}
		for _, key := range slices.Sorted(maps.Keys(actual)) {
			if _, ok := want[key]; !ok {
				return fmt.Sprintf("%s.%s is not in the example", path, key)
			}
		}
	case []any:
		actual, ok := got.([]any)
		if !ok {
			return different()
		}
		if len(actual) != len(want) {
			return fmt.Sprintf("%s: expected %d items, got %d", path, len(want), len(actual))
		}
		for i := range want {
			if diff := v.matchJSON(path+"["+strconv.Itoa(i)+"]", want[i], actual[i]); diff != "" {
				return diff
			}
		}
	case json.Number:
		actual, ok := got.(json.Number)
		if !ok {
			return different()
		}
		a, errA := want.Float64()
		b, errB := actual.Float64()
		if want != actual && (errA != nil || errB != nil || a != b) {
			return different()
		}
	default: // bool, nil
		if want != got {
			return different()
		}
	}
	return ""
}

func encodeJSON(v any) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return fmt.Sprint(v)
	}
	return strings.TrimSpace(buf.String())
}
