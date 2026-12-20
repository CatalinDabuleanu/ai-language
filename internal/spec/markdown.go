package spec

import (
	"regexp"
	"strings"
)

// document is a markdown file cut into its title and `## ` sections.
type document struct {
	title     string
	titleLine int
	extra     []int // lines of further `# ` titles
	intro     string
	sections  []section
}

type section struct {
	name  string
	line  int // line of the heading
	first int // line of the first line of body
	body  string
}

var fenceLine = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})(.*)$")

// fenceTracker knows, line by line, whether we are inside a code block.
type fenceTracker struct{ open string }

// next reports whether the line belongs to a code block (fences included), and
// the info string when the line opens one.
func (f *fenceTracker) next(line string) (inside, opens, closes bool, info string) {
	m := fenceLine.FindStringSubmatch(line)
	if f.open == "" {
		if m == nil {
			return false, false, false, ""
		}
		f.open = m[1]
		return true, true, false, strings.TrimSpace(m[2])
	}
	if m != nil && m[1][0] == f.open[0] && len(m[1]) >= len(f.open) && strings.TrimSpace(m[2]) == "" {
		f.open = ""
		return true, false, true, ""
	}
	return true, false, false, ""
}

func parseDocument(text string) document {
	var doc document
	var fence fenceTracker
	var body []string
	finish := func() {
		joined := strings.Join(body, "\n")
		if len(doc.sections) == 0 {
			doc.intro = strings.TrimSpace(joined)
		} else {
			doc.sections[len(doc.sections)-1].body = joined
		}
		body = nil
	}
	for i, line := range strings.Split(text, "\n") {
		if inside, _, _, _ := fence.next(line); !inside {
			if title, ok := strings.CutPrefix(line, "# "); ok {
				if doc.titleLine == 0 {
					doc.title, doc.titleLine = strings.TrimSpace(title), i+1
				} else {
					doc.extra = append(doc.extra, i+1)
				}
				continue
			}
			if name, ok := strings.CutPrefix(line, "## "); ok {
				finish()
				doc.sections = append(doc.sections, section{name: strings.TrimSpace(name), line: i + 1, first: i + 2})
				continue
			}
		}
		body = append(body, line)
	}
	finish()
	return doc
}

// codeBlock is a fenced block, with the text line that introduces it.
type codeBlock struct {
	info  string
	title string
	line  int
	body  string
}

func codeBlocks(s section) (blocks []codeBlock, unclosed int) {
	var fence fenceTracker
	var current *codeBlock
	var body []string
	title := ""
	for i, line := range strings.Split(s.body, "\n") {
		inside, opens, closes, info := fence.next(line)
		switch {
		case opens:
			current = &codeBlock{info: info, title: title, line: s.first + i}
			body = nil
		case closes:
			current.body = strings.Join(body, "\n")
			blocks = append(blocks, *current)
			current, title = nil, ""
		case inside:
			body = append(body, line)
		case strings.TrimSpace(line) != "":
			title = strings.TrimRight(strings.TrimLeft(strings.TrimSpace(line), "#-* "), ":*")
		}
	}
	if current != nil {
		unclosed = current.line
	}
	return blocks, unclosed
}
