package mcp

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The MCP surface of outbound-shipping is read-only (server.go, tools.go):
// every mutating operation stays on REST. These tests pin that through the
// real tools/list a client sees, so a write tool cannot be added by accident.
// The static authority sensors live in internal/architecture
// (TestEveryMCPToolDeclaresAuthority, TestMCPWriteToolsAreAtLeastL3); this file
// pins the exact tool set, the read-only annotations and the verb vocabulary.

// writeVerbs are the tokens of a tool name that mark a mutation. A tool name
// is split on '_' and each token is compared whole, so "loads_at_risk" (noun
// "loads") is fine while "load_package" or "close_load" fail.
var writeVerbs = map[string]bool{
	"add": true, "assign": true, "book": true, "cancel": true, "close": true,
	"complete": true, "confirm": true, "create": true, "delete": true,
	"depart": true, "dispatch": true, "load": true, "mark": true,
	"publish": true, "put": true, "remove": true, "reopen": true,
	"reschedule": true, "set": true, "ship": true, "stage": true,
	"sweep": true, "unload": true, "update": true, "void": true, "write": true,
}

// wantTools is the complete, expected read-only tool set.
var wantTools = []string{"audit_load", "get_bill_of_lading", "get_closure_checklist", "get_load", "get_pallet_plan", "list_despatch_advices", "list_loads", "loads_at_risk", "missed_loads"}

// wantAuthority is the level a tool declares when it is not L1: audit_load
// recommends (L2, ADR 0014).
var wantAuthority = map[string]string{"audit_load": "L2"}

// nounWhenNotFirst are tokens that are a write verb only in the leading
// position of a tool name ("load_package") and a plain noun anywhere else
// ("get_load", "list_loads" read the outbound load; "loads" never matched).
var nounWhenNotFirst = map[string]bool{"load": true}

// writeVerbIn returns the write verb found in a tool name, or "".
func writeVerbIn(name string) string {
	for i, tok := range strings.Split(strings.ToLower(name), "_") {
		if i > 0 && nounWhenNotFirst[tok] {
			continue
		}
		if writeVerbs[tok] {
			return tok
		}
	}
	return ""
}

// listTools connects an in-memory client to the real server and returns the
// tools/list result. Deps carries no queries: listing never runs a handler.
func listTools(t *testing.T) []*mcp.Tool {
	t.Helper()
	ctx := context.Background()
	server := NewServer(Deps{})
	ct, st := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "governance-test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("tools/list: %v", err)
	}
	return res.Tools
}

// TestGovernance_ToolSetIsPinnedAndHasNoWriteVerb: the registered tools are
// exactly wantTools and none of their names carries a write verb.
func TestGovernance_ToolSetIsPinnedAndHasNoWriteVerb(t *testing.T) {
	var got []string
	for _, tool := range listTools(t) {
		got = append(got, tool.Name)
		if v := writeVerbIn(tool.Name); v != "" {
			t.Errorf("tool %q carries the write verb %q: mutations stay on REST", tool.Name, v)
		}
	}
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(wantTools, ",") {
		t.Fatalf("tool set = %v, want %v (a new tool needs an ADR and an update of this pin)", got, wantTools)
	}
}

// TestGovernance_EveryToolIsReadOnlyIdempotentClosedWorldWithItsLevel: each
// tool is annotated read-only, idempotent, closed-world, non-destructive and
// declares its authority level in its tools/list _meta: L2 for audit_load,
// L1 for every other tool.
func TestGovernance_EveryToolIsReadOnlyIdempotentClosedWorldWithItsLevel(t *testing.T) {
	tools := listTools(t)
	if len(tools) == 0 {
		t.Fatal("tools/list returned no tool")
	}
	for _, tool := range tools {
		a := tool.Annotations
		if a == nil {
			t.Errorf("tool %q has no annotations", tool.Name)
			continue
		}
		if !a.ReadOnlyHint {
			t.Errorf("tool %q is not ReadOnlyHint", tool.Name)
		}
		if !a.IdempotentHint {
			t.Errorf("tool %q is not IdempotentHint", tool.Name)
		}
		if a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("tool %q is not closed-world (OpenWorldHint must be false)", tool.Name)
		}
		if a.DestructiveHint != nil && *a.DestructiveHint {
			t.Errorf("tool %q is destructive", tool.Name)
		}
		want := authorityL1
		if l, ok := wantAuthority[tool.Name]; ok {
			want = l
		}
		if lvl, _ := tool.Meta[authorityMetaKey].(string); lvl != want {
			t.Errorf("tool %q authority = %q, want %q", tool.Name, lvl, want)
		}
	}
}

// TestGovernance_WriteVerbDetectorBites proves the verb check fails on write
// names and passes the real ones, so the pin above cannot go vacuous.
func TestGovernance_WriteVerbDetectorBites(t *testing.T) {
	for _, bad := range []string{"close_load", "stage_package", "void_bol", "cancel_load", "sweep_missed_loads", "Reopen_Load", "load_package", "get_close_load", "list_and_stage_loads"} {
		if writeVerbIn(bad) == "" {
			t.Errorf("%q must be refused as a write-verb name", bad)
		}
	}
	for _, good := range wantTools {
		if v := writeVerbIn(good); v != "" {
			t.Errorf("%q must pass, got verb %q", good, v)
		}
	}
}

// TestGovernance_ReadParityToolsAreAnnotatedAndNamed pins the three read
// tools that mirror a REST GET (ADR 0013): each is an L1 tool whose name
// starts with a read verb.
func TestGovernance_ReadParityToolsAreAnnotatedAndNamed(t *testing.T) {
	want := map[string]bool{"get_load": true, "list_loads": true, "get_bill_of_lading": true}
	for _, tool := range listTools(t) {
		if !want[tool.Name] {
			continue
		}
		delete(want, tool.Name)
		if !strings.HasPrefix(tool.Name, "get_") && !strings.HasPrefix(tool.Name, "list_") {
			t.Errorf("%q must start with a read verb", tool.Name)
		}
	}
	if len(want) != 0 {
		t.Errorf("read-parity tools missing from tools/list: %v", want)
	}
}

// update regenerates testdata/tool_registry.golden.json:
//
//	go test ./internal/adapters/inbound/mcp -run TestToolRegistryGolden -update
var update = flag.Bool("update", false, "rewrite the MCP tool registry golden file")

// TestToolRegistryGolden pins the whole advertised registry (names,
// descriptions, annotations, input AND output schemas) byte for byte, so any
// change to what an MCP client sees shows up as a reviewed golden diff.
func TestToolRegistryGolden(t *testing.T) {
	tools := listTools(t)
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	got, err := json.MarshalIndent(tools, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')

	path := filepath.Join("testdata", "tool_registry.golden.json")
	if *update {
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden (run with -update to create it): %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("the MCP tool registry drifted from %s; review the change and re-run with -update.\ngot:\n%s", path, got)
	}
}
