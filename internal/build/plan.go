package build

import (
	"github.com/CatalinDabuleanu/ai-language/internal/spec"
)

// Step says what a build would do with one feature.
type Step struct {
	Feature string
	Action  Action
	Reason  string
}

// Action is how much work a feature needs.
type Action string

const (
	Keep     Action = "keep"     // nothing to do
	Check    Action = "check"    // run its examples again; the AI only if they fail
	Restore  Action = "restore"  // take the code from an earlier build
	Generate Action = "generate" // ask the AI
)

// Plan tells what Build would do, without calling the AI or changing a file.
func Plan(p *spec.Project, discardEdits bool) ([]Step, error) {
	b, err := newBuilder(p, Options{DiscardEdits: discardEdits})
	if err != nil {
		return nil, err
	}
	var steps []Step
	changed := map[string]bool{} // features whose code will be different
	for _, f := range p.Features {
		st := b.states[f.Name]
		step := Step{Feature: f.Name, Action: Keep, Reason: "up to date"}
		wanted := key(p, f)
		_, cached := b.cache.get(wanted)
		switch {
		case st.Key != wanted && cached:
			step.Action, step.Reason = Restore, "an earlier build had this same spec"
		case st.Key != wanted && len(st.files) == 0:
			step.Action, step.Reason = Generate, "new, or its generated code is missing"
		case st.Key != wanted:
			step.Action, step.Reason = Generate, "its spec or the rules in main.md changed"
		default:
			for _, dep := range p.Closure(f.Name) {
				if changed[dep.Name] {
					step.Action, step.Reason = Check, "it uses "+dep.Name+", which changes"
				}
			}
			if step.Action == Keep && st.Verified != b.fingerprint(f) {
				step.Action, step.Reason = Check, "its examples changed"
			}
		}
		changed[f.Name] = step.Action == Generate || step.Action == Restore
		steps = append(steps, step)
	}
	return steps, nil
}
