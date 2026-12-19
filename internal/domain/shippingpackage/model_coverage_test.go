package shippingpackage

import (
	"sort"
	"testing"

	"pgregory.net/rapid"
)

// modelCoverage counts, across one rapid.Check run, which actions of a model-based test ran,
// which of them were accepted at least once, and which model states were reached ("test your
// generators", Hughes section 4): a model test that never reaches the interesting states passes
// without testing anything. A nil *modelCoverage counts nothing, so the plain property and its
// coverage twin share one harness.
type modelCoverage struct {
	declared map[string]bool
	actions  map[string]int
	states   map[string]int
}

func newModelCoverage() *modelCoverage {
	return &modelCoverage{declared: map[string]bool{}, actions: map[string]int{}, states: map[string]int{}}
}

// ran records one run of the named action (or outcome label such as "ok:closeLoad").
func (c *modelCoverage) ran(name string) {
	if c != nil {
		c.actions[name]++
	}
}

// reached records one state label the model is in.
func (c *modelCoverage) reached(s string) {
	if c != nil {
		c.states[s]++
	}
}

// wrap counts every action of a t.Repeat map (the "" invariant excepted) under its own name and
// declares it as one that must run.
func (c *modelCoverage) wrap(actions map[string]func(*rapid.T)) map[string]func(*rapid.T) {
	if c == nil {
		return actions
	}
	out := make(map[string]func(*rapid.T), len(actions))
	for name, fn := range actions {
		if name == "" {
			out[name] = fn
			continue
		}
		c.declared[name] = true
		out[name] = func(t *rapid.T) {
			c.ran(name)
			fn(t)
		}
	}
	return out
}

// require fails unless every declared action ran, every label in also ran and every state in
// states was reached.
func (c *modelCoverage) require(t *testing.T, also, states []string) {
	t.Helper()
	var missing []string
	for name := range c.declared {
		if c.actions[name] == 0 {
			missing = append(missing, "action "+name)
		}
	}
	for _, name := range also {
		if c.actions[name] == 0 {
			missing = append(missing, "outcome "+name)
		}
	}
	for _, s := range states {
		if c.states[s] == 0 {
			missing = append(missing, "state "+s)
		}
	}
	sort.Strings(missing)
	if len(missing) > 0 {
		t.Fatalf("generator never reached %v (actions %v, states %v)", missing, c.actions, c.states)
	}
}
