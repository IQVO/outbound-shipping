package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	archgo "github.com/arch-go/arch-go/api"
	"github.com/arch-go/arch-go/api/configuration"
)

// The A2A agent of outbound-shipping is READ-ONLY (docs/adr/0013-agent-surfaces.md):
// the MCP charter is read-only, so the agent is. Two sensors enforce it, plus
// the dependency rule of every additive inbound adapter.

const (
	a2aAdapterPkgDir = "../adapters/inbound/a2a"
	a2aCmdDir        = "../../cmd/a2a"
)

// TestA2AAdapterDependencyRule encodes ADR 0013 (like ADR 0008 for MCP): the A2A
// inbound adapter is additive, never load-bearing for the OLTP composition
// root. It may depend only on the application and domain layers (never on an
// outbound adapter, never on cmd), and nothing else in this codebase may depend
// on it: cmd/a2a wires it up and nothing else touches it.
func TestA2AAdapterDependencyRule(t *testing.T) {
	moduleInfo := configuration.Load(modulePath)

	t.Run("a2a adapter depends only on application and domain", func(t *testing.T) {
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{
			DependenciesRules: []*configuration.DependenciesRule{
				{
					Package: "**.internal.adapters.inbound.a2a.**",
					ShouldOnlyDependsOn: &configuration.Dependencies{
						Internal: []string{
							"**.internal.adapters.inbound.a2a.**",
							"**.internal.application.**",
							"**.internal.domain.**",
						},
					},
				},
			},
		})

		assertArchGoPasses(t, result)
	})

	t.Run("nothing else depends on the a2a adapter", func(t *testing.T) {
		result := archgo.CheckArchitecture(moduleInfo, configuration.Config{
			DependenciesRules: []*configuration.DependenciesRule{
				{
					Package: "**.internal.**",
					ShouldNotDependsOn: &configuration.Dependencies{
						Internal: []string{"**.internal.adapters.inbound.a2a.**"},
					},
				},
			},
		})

		assertArchGoPasses(t, result)
	})
}

// a2aForbiddenImports are the packages that would give the read-only agent a
// way to write or publish: the Kafka writer and relay, the transactional
// outbox, the event sink and the Kafka client itself.
var a2aForbiddenImports = []string{
	"/internal/adapters/outbound/kafka",
	"/internal/adapters/outbound/outbox",
	"/internal/adapters/outbound/events",
	"github.com/segmentio/kafka-go",
}

// a2aAllowedPostgres is the postgres adapter surface cmd/a2a may touch: the
// boot migrations, the pool and the repositories the read use cases read
// (loads, packages, bills of lading, the load board and, since ADR 0014, the
// appointment copy that names the carrier). Every other constructor
// (UnitOfWork, OutboxRepo, IdempotencyStore, the other copies, the
// processed-event repo) is a write seam. NewAppointments returns the bundle
// that also saves appointments; cmd/a2a hands it to usecases.Queries, whose
// field is the Get-only ports.AppointmentReader, so no write is reachable.
var a2aAllowedPostgres = map[string]bool{
	"RunMigrations": true, "MigrationsURL": true, "NewPool": true,
	"NewLoadRepo": true, "NewPackageRepo": true, "NewBolRepo": true, "NewBoardStore": true,
	"NewAppointments": true,
}

// a2aForbiddenLiterals are env names a read-only binary never reads.
var a2aForbiddenLiterals = []string{"KAFKA_BROKERS", "_CONSUMER_GROUP", "EVENT_PUBLISHER", "OUTBOX_"}

// a2aReadOnlyViolations scans the parsed non-test files of the agent (keyed by
// file name) for the write seams above; the result is sorted.
func a2aReadOnlyViolations(sources map[string]string) []string {
	var out []string
	fset := token.NewFileSet()
	for name, src := range sources {
		f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
		if err != nil {
			out = append(out, name+": does not parse: "+err.Error())
			continue
		}
		imports, pgAlias := a2aImportViolations(name, f)
		out = append(out, imports...)
		out = append(out, a2aUseViolations(name, f, pgAlias)...)
	}
	sort.Strings(out)
	return out
}

// a2aImportViolations reports the forbidden imports of one file and returns
// the local name the postgres adapter is imported under ("" when it is not).
func a2aImportViolations(name string, f *ast.File) (violations []string, pgAlias string) {
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		for _, bad := range a2aForbiddenImports {
			if strings.HasSuffix(path, bad) || strings.Contains(path, bad+"/") {
				violations = append(violations, name+": imports "+path+" (a write or publish seam)")
			}
		}
		if strings.HasSuffix(path, "/internal/adapters/outbound/postgres") {
			pgAlias = "postgres"
			if imp.Name != nil {
				pgAlias = imp.Name.Name
			}
		}
	}
	return violations, pgAlias
}

// a2aUseViolations reports, in one file, a postgres constructor outside the
// read set and a string literal naming a Kafka or outbox variable.
func a2aUseViolations(name string, f *ast.File, pgAlias string) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			if v := a2aPostgresViolation(name, x, pgAlias); v != "" {
				out = append(out, v)
			}
		case *ast.BasicLit:
			out = append(out, a2aLiteralViolations(name, x)...)
		}
		return true
	})
	return out
}

func a2aPostgresViolation(name string, x *ast.SelectorExpr, pgAlias string) string {
	id, ok := x.X.(*ast.Ident)
	if !ok || pgAlias == "" || id.Name != pgAlias || a2aAllowedPostgres[x.Sel.Name] {
		return ""
	}
	return name + ": uses postgres." + x.Sel.Name + " (not one of the read repositories)"
}

func a2aLiteralViolations(name string, x *ast.BasicLit) []string {
	if x.Kind != token.STRING {
		return nil
	}
	lit, _ := strconv.Unquote(x.Value)
	var out []string
	for _, bad := range a2aForbiddenLiterals {
		if strings.Contains(lit, bad) {
			out = append(out, name+": reads "+bad+" (a read-only agent never touches Kafka or the outbox)")
		}
	}
	return out
}

// readNonTestGoFiles returns the non-test .go sources of dir keyed by file name.
func readNonTestGoFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	out := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		out[filepath.Join(dir, e.Name())] = string(b)
	}
	if len(out) == 0 {
		t.Fatalf("no Go source in %s: the sensor is looking at nothing", dir)
	}
	return out
}

// TestA2AAgentIsReadOnly: neither the A2A adapter nor cmd/a2a imports the Kafka
// client, the relay, the outbox or the event sink, reads a Kafka variable, or
// constructs a postgres write adapter.
func TestA2AAgentIsReadOnly(t *testing.T) {
	sources := readNonTestGoFiles(t, a2aAdapterPkgDir)
	for name, src := range readNonTestGoFiles(t, a2aCmdDir) {
		sources[name] = src
	}
	if v := a2aReadOnlyViolations(sources); len(v) != 0 {
		t.Errorf("the A2A agent must stay read-only (ADR 0013; no write use case, no publisher, no Kafka env):\n  %s", strings.Join(v, "\n  "))
	}
}

// TestA2AReadOnlySensorBites proves the sensor above fails on each kind of
// write seam and passes the legal wiring, so it cannot go vacuous.
func TestA2AReadOnlySensorBites(t *testing.T) {
	const legal = `package main
import "github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"
func f() { _ = postgres.NewLoadRepo; _ = postgres.NewBoardStore; _ = postgres.NewAppointments; _ = postgres.RunMigrations }`
	if v := a2aReadOnlyViolations(map[string]string{"legal.go": legal}); len(v) != 0 {
		t.Fatalf("legal wiring flagged: %v", v)
	}
	for name, src := range map[string]string{
		"kafka import":   `package main; import _ "github.com/segmentio/kafka-go"`,
		"relay import":   `package main; import _ "github.com/claudioed/outbound-shipping/internal/adapters/outbound/kafka"`,
		"outbox import":  `package main; import _ "github.com/claudioed/outbound-shipping/internal/adapters/outbound/outbox"`,
		"sink import":    `package main; import _ "github.com/claudioed/outbound-shipping/internal/adapters/outbound/events"`,
		"unit of work":   `package main; import "github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"; func f() { _ = postgres.NewUnitOfWork }`,
		"outbox repo":    `package main; import pg "github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"; func f() { _ = pg.NewOutboxRepo }`,
		"other copies":   `package main; import "github.com/claudioed/outbound-shipping/internal/adapters/outbound/postgres"; func f() { _ = postgres.NewCopies }`,
		"kafka brokers":  `package main; import "os"; func f() { _ = os.Getenv("KAFKA_BROKERS") }`,
		"consumer group": `package main; import "os"; func f() { _ = os.Getenv("DOCK_CONSUMER_GROUP") }`,
		"outbox knob":    `package main; import "os"; func f() { _ = os.Getenv("OUTBOX_BATCH") }`,
	} {
		if v := a2aReadOnlyViolations(map[string]string{"bad.go": src}); len(v) == 0 {
			t.Errorf("%s must be a violation", name)
		}
	}
	if v := a2aReadOnlyViolations(map[string]string{"broken.go": "package"}); len(v) == 0 {
		t.Error("a file that does not parse must be reported")
	}
}
