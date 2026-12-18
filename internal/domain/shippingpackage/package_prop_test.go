package shippingpackage

import (
	"errors"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/domain/shared"
)

var walkT0 = time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)

// walkSnap is everything observable about a package.
type walkSnap struct {
	state   State
	version int64
	loadID  shared.LoadID
	loc     string
	missed  bool
}

func walkSnapshot(p *ShippingPackage) walkSnap {
	return walkSnap{p.State(), p.Version(), p.LoadID(), p.StagingLocation(), p.MissedFlagged()}
}

// walkRun is one random walk over a package: the package, the events seen so far and how many of
// them were PackageMissedLoad.
type walkRun struct {
	p      *ShippingPackage
	events int
	missed int
}

func walkAt(t *rapid.T) time.Time {
	return rapid.SampledFrom([]time.Time{{}, walkT0, walkT0, walkT0}).Draw(t, "at")
}

func walkLoadID(t *rapid.T) shared.LoadID {
	return rapid.SampledFrom([]shared.LoadID{"", "L1", "L1", "L2"}).Draw(t, "loadId")
}

// cmdResult is what one drawn command reports: its name, whether its INPUT was legitimate on its
// own (independent of the package's state: ids present, instant given, door matching), and its error.
type cmdResult struct {
	name   string
	legit  bool
	err    error
	loadID shared.LoadID // the load a Load command named
}

// okFrom is the transitions table (package.go): the states each command may succeed from.
var okFrom = map[string][]State{
	"AssignToLoad":     {StateExpected, StateStaged, StateLoaded, StateShipped, StateShortShipped},
	"Stage":            {StateExpected, StateStaged},
	"Load":             {StateExpected, StateStaged},
	"Unload":           {StateLoaded},
	"MarkShipped":      {StateLoaded},
	"MarkShortShipped": {StateExpected, StateStaged},
	"FlagMissedLoad":   {StateExpected, StateStaged, StateShortShipped},
}

// okTo is where a successful command may leave a package from each state.
var okTo = map[State][]State{
	StateExpected:     {StateExpected, StateStaged, StateLoaded, StateShortShipped},
	StateStaged:       {StateStaged, StateLoaded, StateShortShipped},
	StateLoaded:       {StateLoaded, StateStaged, StateShipped},
	StateShipped:      {StateShipped},
	StateShortShipped: {StateShortShipped},
}

func (r *walkRun) assign(t *rapid.T) cmdResult {
	id := walkLoadID(t)
	return cmdResult{name: "AssignToLoad", legit: id != "", err: r.p.AssignToLoad(id)}
}

func (r *walkRun) stage(t *rapid.T) cmdResult {
	in := StageInput{
		Location:     rapid.SampledFrom([]string{"", "ST-1", "ST-1", "ST-2"}).Draw(t, "location"),
		IsStaging:    rapid.SampledFrom([]bool{false, true, true}).Draw(t, "isStaging"),
		LocationSite: rapid.SampledFrom([]shared.SiteID{"S1", "S1", "S2"}).Draw(t, "locSite"), At: walkAt(t),
	}
	legit := in.Location != "" && in.IsStaging && in.LocationSite == "S1" && !in.At.IsZero()
	return cmdResult{name: "Stage", legit: legit, err: r.p.Stage(in)}
}

func (r *walkRun) load(t *rapid.T) cmdResult {
	in := LoadInput{LoadID: walkLoadID(t), DoorCode: walkDoor(t), LoadDoor: walkDoor(t), At: walkAt(t)}
	legit := in.LoadID != "" && in.DoorCode != "" && in.DoorCode == in.LoadDoor && !in.At.IsZero()
	return cmdResult{name: "Load", legit: legit, err: r.p.Load(in), loadID: in.LoadID}
}

func (r *walkRun) unload(t *rapid.T) cmdResult {
	at := walkAt(t)
	return cmdResult{name: "Unload", legit: !at.IsZero(), err: r.p.Unload(rapid.SampledFrom([]string{"", "damaged"}).Draw(t, "reason"), at)}
}

func (r *walkRun) markShipped(t *rapid.T) cmdResult {
	at := walkAt(t)
	return cmdResult{name: "MarkShipped", legit: !at.IsZero(), err: r.p.MarkShipped(at)}
}

func (r *walkRun) markShortShipped(t *rapid.T) cmdResult {
	reason, at := rapid.SampledFrom([]string{"", "DIVERTED"}).Draw(t, "reason"), walkAt(t)
	return cmdResult{name: "MarkShortShipped", legit: reason != "" && !at.IsZero(), err: r.p.MarkShortShipped(reason, at)}
}

func (r *walkRun) flagMissed(t *rapid.T) cmdResult {
	at := walkAt(t)
	return cmdResult{name: "FlagMissedLoad", legit: !at.IsZero(), err: r.p.FlagMissedLoad(walkT0.Add(time.Hour), at)}
}

// command runs one randomly drawn command on the package.
func (r *walkRun) command(t *rapid.T) cmdResult {
	cmds := []func(*rapid.T) cmdResult{r.assign, r.stage, r.load, r.unload, r.markShipped, r.markShortShipped, r.flagMissed}
	return cmds[rapid.IntRange(0, len(cmds)-1).Draw(t, "command")](t)
}

func walkDoor(t *rapid.T) shared.DoorCode {
	return rapid.SampledFrom([]shared.DoorCode{"", "D1", "D1", "D2"}).Draw(t, "door")
}

// step runs one command and checks what every command must satisfy: a refusal changes nothing and
// raises nothing; a success is legitimate input, follows the transitions table, and moves the
// version by exactly the events it raised (see checkSuccess).
func (r *walkRun) step(t *rapid.T) {
	before := walkSnapshot(r.p)
	res := r.command(t)
	evs := r.p.PullEvents()
	after := walkSnapshot(r.p)
	if res.err != nil {
		if after != before || len(evs) != 0 {
			t.Fatalf("refused %s (%v) changed %+v -> %+v or raised %d events", res.name, res.err, before, after, len(evs))
		}
		return
	}
	if !res.legit {
		t.Fatalf("%s succeeded on an illegitimate input (state %s -> %s)", res.name, before.state, after.state)
	}
	r.checkSuccess(t, res, before, after, evs)
}

// checkSuccess: the version moves by the events raised and an event carries it; MissedFlagged only
// ever turns on, with exactly one PackageMissedLoad in the whole walk; the state change is in the
// transitions table (SHIPPED and SHORT_SHIPPED are terminal); Load only ever succeeds on the
// package's own, non-empty load.
func (r *walkRun) checkSuccess(t *rapid.T, res cmdResult, before, after walkSnap, evs []Event) {
	t.Helper()
	name := res.name
	if after.version != before.version+int64(len(evs)) {
		t.Fatalf("%s moved the version %d -> %d with %d events", name, before.version, after.version, len(evs))
	}
	for _, ev := range evs {
		if ev.EventName() == "PackageMissedLoad" {
			r.missed++
		}
		if ev.PackageVersion() != after.version && len(evs) == 1 {
			t.Fatalf("%s event carries version %d, aggregate is at %d", ev.EventName(), ev.PackageVersion(), after.version)
		}
	}
	r.events += len(evs)
	if (before.missed && !after.missed) || r.missed > 1 {
		t.Fatalf("%s: missed flag %v -> %v, %d PackageMissedLoad events in total", name, before.missed, after.missed, r.missed)
	}
	if !slices.Contains(okFrom[name], before.state) || !slices.Contains(okTo[before.state], after.state) {
		t.Fatalf("%s succeeded %s -> %s, outside the transitions table", name, before.state, after.state)
	}
	if name == "Load" && (after.state != StateLoaded || res.loadID != before.loadID || after.loadID == "") {
		t.Fatalf("Load of %q succeeded into %s on load %q", res.loadID, after.state, before.loadID)
	}
}

// TestShippingPackageWalkProp: random command walks over a fresh package keep the invariants every
// command shares (see step) and the version equals 1 plus the events raised.
func TestShippingPackageWalkProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p, err := Expect(ExpectInput{PackageID: "p-1", Site: "S1", SourceOrderID: "o-1", WeightG: 120, At: walkT0})
		if err != nil {
			t.Fatalf("Expect: %v", err)
		}
		r := &walkRun{p: p}
		for range rapid.IntRange(1, 40).Draw(t, "steps") {
			r.step(t)
		}
		if p.Version() != 1+int64(r.events) {
			t.Fatalf("version %d after %d events, want %d", p.Version(), r.events, 1+r.events)
		}
	})
}

// TestLoadUnloadRoundTripProp: a package that loaded can unload before it ships and goes back to
// STAGED on the same load, and may then load again; once SHIPPED it refuses to unload with
// ErrAlreadyShipped.
func TestLoadUnloadRoundTripProp(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		p, _ := Expect(ExpectInput{PackageID: "p-1", Site: "S1", At: walkT0})
		if err := p.AssignToLoad("L1"); err != nil {
			t.Fatalf("AssignToLoad: %v", err)
		}
		if rapid.Bool().Draw(t, "staged") {
			if err := p.Stage(StageInput{Location: "ST-1", IsStaging: true, LocationSite: "S1", At: walkT0}); err != nil {
				t.Fatalf("Stage: %v", err)
			}
		}
		loadIn := LoadInput{LoadID: "L1", DoorCode: "D1", LoadDoor: "D1", At: walkT0}
		for range rapid.IntRange(1, 4).Draw(t, "rounds") {
			loadThenUnload(t, p, loadIn)
		}
		if err := p.Load(loadIn); err != nil {
			t.Fatalf("final Load: %v", err)
		}
		if err := p.MarkShipped(walkT0); err != nil {
			t.Fatalf("MarkShipped: %v", err)
		}
		if err := p.Unload("late", walkT0); !errors.Is(err, ErrAlreadyShipped) || p.State() != StateShipped {
			t.Fatalf("a shipped package unloaded: err=%v state=%s", err, p.State())
		}
	})
}

func loadThenUnload(t *rapid.T, p *ShippingPackage, in LoadInput) {
	t.Helper()
	if err := p.Load(in); err != nil {
		t.Fatalf("Load: %v", err)
	}
	if err := p.Unload("again", walkT0); err != nil || p.State() != StateStaged || p.LoadID() != "L1" {
		t.Fatalf("Unload: err=%v state=%s load=%q", err, p.State(), p.LoadID())
	}
}
