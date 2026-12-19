package usecases

import (
	"context"
	"slices"

	"pgregory.net/rapid"

	"github.com/claudioed/outbound-shipping/internal/application/repository"
	"github.com/claudioed/outbound-shipping/internal/domain/outboundload"
	"github.com/claudioed/outbound-shipping/internal/domain/shared"
	"github.com/claudioed/outbound-shipping/internal/domain/shippingpackage"
)

// The close command, the generators and the advance step of the service model
// (service_model_prop_test.go).

// closePlan is the model's prediction of a close: the error, or the package states after the
// short-ships, the loaded count and the number of short-ship entries the load records.
type closePlan struct {
	err    error
	states map[shared.PackageID]shippingpackage.State
	count  int
	shorts int
}

// predictClose follows the documented close: the short-ship entries must be complete, the load
// must exist, every commanded package must be on it and still EXPECTED or STAGED (or already
// short-shipped), then the load must be LOADING with nothing outstanding. A package short-shipped
// without being commanded (diverted) is recorded with reason DIVERTED.
func (m *svcModel) predictClose(id shared.LoadID, shorts []shared.ShortShip) closePlan {
	for _, s := range shorts {
		switch {
		case s.PackageID == "":
			return closePlan{err: shared.ErrShortShipPackageRequired}
		case s.Reason == "":
			return closePlan{err: shared.ErrShortShipReasonRequired}
		}
	}
	l := m.loadByID(id)
	if l == nil {
		return closePlan{err: repository.ErrLoadNotFound}
	}
	states := map[shared.PackageID]shippingpackage.State{}
	for _, pid := range m.pkgsOn(id) {
		states[pid] = m.pkgs[pid].state
	}
	commanded := map[shared.PackageID]bool{}
	for _, s := range shorts {
		st, ok := states[s.PackageID]
		switch {
		case !ok:
			return closePlan{err: repository.ErrPackageNotFound}
		case st == shippingpackage.StateShortShipped:
		case !svcIn(st, shippingpackage.StateExpected, shippingpackage.StateStaged):
			return closePlan{err: shippingpackage.ErrInvalidTransition}
		default:
			states[s.PackageID] = shippingpackage.StateShortShipped
		}
		commanded[s.PackageID] = true
	}
	return m.predictCloseLoad(l, states, commanded, len(shorts))
}

func (m *svcModel) predictCloseLoad(l *svcLoad, states map[shared.PackageID]shippingpackage.State, commanded map[shared.PackageID]bool, entries int) closePlan {
	switch {
	case l.state == outboundload.StateShipConfirmed:
		return closePlan{err: outboundload.ErrLoadConfirmed}
	case l.state != outboundload.StateLoading:
		return closePlan{err: outboundload.ErrInvalidTransition}
	}
	plan := closePlan{states: states, shorts: entries}
	for pid, st := range states {
		switch {
		case svcIn(st, shippingpackage.StateExpected, shippingpackage.StateStaged):
			return closePlan{err: outboundload.ErrPackagesOutstanding}
		case svcIn(st, shippingpackage.StateLoaded, shippingpackage.StateShipped):
			plan.count++
		case !commanded[pid]:
			plan.shorts++
		}
	}
	return plan
}

// remembered is the departure a close confirms against: the trailer's latest departure, when it
// carried a seal and was not consumed yet.
func (m *svcModel) remembered(l *svcLoad) *svcDeparture {
	deps := m.departs[l.trailer]
	if l.trailer == "" || len(deps) == 0 {
		return nil
	}
	if last := deps[len(deps)-1]; !last.consumed && last.seal != "" {
		return last
	}
	return nil
}

func (m *svcModel) closeCmd(t *rapid.T, id shared.LoadID, shorts []shared.ShortShip) {
	_, err := m.r.close.Handle(context.Background(), id, shorts)
	plan := m.predictClose(id, shorts)
	if plan.err != nil {
		svcErr(t, "close", err, plan.err)
		m.expectPublished(t, "refused close")
		return
	}
	l := m.loadByID(id)
	dep := m.remembered(l)
	if dep != nil && plan.count == 0 { // O3: the remembered departure cannot confirm, the close rolls back
		m.confirm(t, "close", l, err)
		return
	}
	for pid, st := range plan.states {
		m.pkgs[pid].state = st
	}
	l.state, l.count, l.shorts = outboundload.StateClosed, plan.count, plan.shorts
	m.cov.ran("ok:close")
	if dep == nil {
		svcErr(t, "close", err, nil)
		m.expectPublished(t, "close", loadEv("LoadClosed", id))
		return
	}
	m.confirm(t, "close", l, err, loadEv("LoadClosed", id))
	dep.consumed = true
	m.cov.ran("ok:close:remembered")
}

// ---- generators ---------------------------------------------------------------------------

func (m *svcModel) drawPkg(t *rapid.T) shared.PackageID {
	return rapid.SampledFrom(append(svcPkgPool, svcUnknownPkg)).Draw(t, "package")
}

func (m *svcModel) drawLoad(t *rapid.T) shared.LoadID {
	ids := []shared.LoadID{svcUnknownLoad}
	for _, l := range m.loads {
		ids = append(ids, l.id, l.id)
	}
	return rapid.SampledFrom(ids).Draw(t, "load")
}

func (m *svcModel) drawShorts(t *rapid.T, load shared.LoadID) []shared.ShortShip {
	pool := append(m.pkgsOn(load), m.pkgsOn(load)...)
	pool = append(pool, svcUnknownPkg, "")
	n := rapid.SampledFrom([]int{0, 0, 1, 1, 2}).Draw(t, "shorts")
	out := make([]shared.ShortShip, n)
	for i := range out {
		out[i] = shared.ShortShip{
			PackageID: rapid.SampledFrom(pool).Draw(t, "shortPkg"),
			Reason:    rapid.SampledFrom([]string{"DAMAGED", "DAMAGED", ""}).Draw(t, "shortReason"),
		}
	}
	return out
}

func (m *svcModel) freshPkg() shared.PackageID {
	for _, id := range svcPkgPool {
		if m.pkgs[id] == nil {
			return id
		}
	}
	return ""
}

// svcMenu is the weighted step menu: advance (the next happy-path command) is drawn about one
// step in three.
var svcMenu = []string{
	"advance", "advance", "advance", "advance", "advance", "advance", "advance", "advance",
	"manifest", "manifestInvalid", "divert", "book", "dock", "depart", "stage", "load", "unload",
	"close", "reopen", "cancel", "void", "sweep", "replay",
}

func svcMenuNames() []string {
	seen := map[string]bool{}
	var out []string
	for _, n := range svcMenu {
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	return out
}

func (m *svcModel) actions() map[string]func(*rapid.T) {
	return map[string]func(*rapid.T){
		"advance": m.advance,
		"manifest": func(t *rapid.T) {
			m.manifest(t, m.drawPkg(t), rapid.SampledFrom([]string{"", "order-1", "order-2"}).Draw(t, "order"))
		},
		"manifestInvalid": m.manifestInvalid,
		"divert":          func(t *rapid.T) { m.divert(t, m.drawPkg(t)) },
		"book":            m.book,
		"dock": func(t *rapid.T) {
			m.dock(t, rapid.SampledFrom([]shared.DoorCode{svcDoor, svcDoor, svcOtherDoor}).Draw(t, "dockDoor"))
		},
		"depart": func(t *rapid.T) {
			trailers := []shared.TrailerID{"trl-none"}
			for _, l := range m.loads {
				trailers = append(trailers, trailerOf(l))
			}
			m.depart(t, rapid.SampledFrom(trailers).Draw(t, "trailer"), rapid.SampledFrom([]string{"", "SEAL-9", "SEAL-9"}).Draw(t, "seal"))
		},
		"stage": func(t *rapid.T) {
			m.stage(t, m.drawPkg(t), rapid.SampledFrom([]string{svcStaging, svcStaging, "STG-NOPE"}).Draw(t, "location"))
		},
		"load": func(t *rapid.T) {
			m.loadScan(t, m.drawPkg(t), m.drawLoad(t), rapid.SampledFrom([]shared.DoorCode{svcDoor, svcDoor, svcOtherDoor, ""}).Draw(t, "scanDoor"))
		},
		"unload": func(t *rapid.T) { m.unload(t, m.drawPkg(t)) },
		"close": func(t *rapid.T) {
			id := m.drawLoad(t)
			m.closeCmd(t, id, m.drawShorts(t, id))
		},
		"reopen": func(t *rapid.T) { m.reopen(t, m.drawLoad(t)) },
		"cancel": func(t *rapid.T) { m.cancel(t, m.drawLoad(t)) },
		"void":   m.drawVoid,
		"sweep":  func(t *rapid.T) { m.sweep(t, rapid.Bool().Draw(t, "atCutoff")) },
		"replay": func(t *rapid.T) {
			if len(m.replays) > 0 {
				m.replays[rapid.IntRange(0, len(m.replays)-1).Draw(t, "replay")](t)
			}
		},
	}
}

func (m *svcModel) drawVoid(t *rapid.T) {
	ns := []shared.BolNumber{"BOL-zz"}
	for n := range m.bols {
		ns = append(ns, n, n)
	}
	slices.Sort(ns)
	m.void(t, rapid.SampledFrom(ns).Draw(t, "bol"), rapid.SampledFrom([]string{"", "typo", "typo"}).Draw(t, "voidReason"))
}

// advance runs the next happy-path command of the newest load (or plans a new one once it is
// done), through the same checked action functions as the random steps.
func (m *svcModel) advance(t *rapid.T) {
	l := m.newest()
	switch {
	case l == nil || !l.live():
		m.advanceDone(t)
	case l.state == outboundload.StatePlanned && !m.booked:
		m.book(t)
	case l.state == outboundload.StatePlanned:
		m.dock(t, svcDoor)
	case l.state == outboundload.StateLoading:
		m.advanceLoading(t, l)
	case rapid.IntRange(0, 3).Draw(t, "advanceReopen") == 0:
		m.reopen(t, l.id)
	default:
		m.depart(t, l.trailer, "SEAL-9")
	}
}

func (m *svcModel) advanceDone(t *rapid.T) {
	ns := make([]shared.BolNumber, 0, len(m.bols))
	for n := range m.bols {
		ns = append(ns, n)
	}
	slices.Sort(ns)
	for _, n := range ns {
		if !m.bols[n].voided && rapid.IntRange(0, 2).Draw(t, "advanceVoid") == 0 {
			m.void(t, n, "typo")
			return
		}
	}
	if id := m.freshPkg(); id != "" {
		m.manifest(t, id, "order-"+string(id))
		return
	}
	m.sweep(t, true)
}

func (m *svcModel) advanceLoading(t *rapid.T, l *svcLoad) {
	step := rapid.IntRange(0, 9).Draw(t, "advanceStep")
	outstanding := m.pkgsOn(l.id, shippingpackage.StateExpected, shippingpackage.StateStaged)
	loaded := m.pkgsOn(l.id, shippingpackage.StateLoaded)
	switch {
	case step == 0:
		m.depart(t, l.trailer, "SEAL-9") // the trailer leaves before the close: remembered
	case step == 1 && m.freshPkg() != "":
		m.manifest(t, m.freshPkg(), "order-late")
	case len(outstanding) > 0 && step == 2:
		m.divert(t, outstanding[0])
	case len(outstanding) > 0 && step == 3:
		m.stage(t, outstanding[0], svcStaging)
	case len(outstanding) > 0 && step == 4:
		m.sweep(t, true)
	case len(outstanding) > 0:
		m.loadScan(t, outstanding[0], l.id, svcDoor)
	case len(loaded) > 0 && step == 2:
		m.unload(t, loaded[0])
	default:
		m.closeCmd(t, l.id, nil)
	}
}
