// Package mcp is the inbound Model Context Protocol adapter: it exposes
// outbound-shipping to the AI ecosystem as a second driving adapter over the
// same application-layer read use cases the REST adapter uses. It is built
// on the official MCP Go SDK and served over Streamable HTTP only.
//
// The surface is READ-ONLY (fleet decision; the model's fleet_changes row
// for warehouse-ops-agent): loads_at_risk and missed_loads read the board
// and the package store, get_load, list_loads and get_bill_of_lading
// (docs/adr/0013-agent-surfaces.md) wrap the use cases that back the REST
// GETs /loads/{id}, /loads and /bills-of-lading/{n}, and audit_load (L2) and
// get_closure_checklist (L1, docs/adr/0014-load-audit-and-closure-checklist.md)
// read one load's local copies through pure functions; every mutating operation (stagings, loadings,
// unloadings, closures, reopenings, cancellations, BOL voids, sweeps) stays
// on REST. governance_test.go fails the build on any write-verb tool name.
// This package depends inward on the application layer only -- never on an
// outbound adapter or the REST adapter -- and nothing else may depend on it
// (internal/architecture's TestMCPAdapterDependencyRule). There is no auth
// of any kind (fleet-wide revert 2026-09-11; TestNoAuthMiddlewareReintroduced).
package mcp

import (
	"net/http"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// serverName and serverVersion identify this server in the MCP initialize
// handshake.
const (
	serverName    = "outbound-shipping-mcp"
	serverVersion = "1.0.0"
)

// instructions is what an MCP client is told about this server at initialize.
const instructions = "Outbound shipping of the warehouse (read-only): read one load with get_load, page through loads " +
	"with list_loads (site, state, operating date), see a load's despatch advices with list_despatch_advices, its advisory pallet build plan with get_pallet_plan, read one bill of lading with get_bill_of_lading, see the loads whose cutoff is at risk with " +
	"loads_at_risk (per site and cutoff: the open loads closing within the horizon, with their staged, loaded and " +
	"missed package counts), and the packages that raised PackageMissedLoad with missed_loads. audit_load (L2) checks " +
	"one load's bill of lading data against its package scans, trailer and carrier copy and returns coded findings " +
	"with evidence ids; get_closure_checklist (L1) lists what one load still lacks to be closed out. The board is the " +
	"projector-fed local copy, so it may lag the OLTP store by a few seconds. Nothing here changes data: staging, " +
	"loading, closing, reopening or cancelling a load, voiding a bill of lading and sweeping missed loads are REST " +
	"operations of outbound-shipping."

// NewServer builds the MCP server for this bounded context with every tool,
// resource and prompt registered.
func NewServer(deps Deps) *mcp.Server {
	server := mcp.NewServer(
		&mcp.Implementation{Name: serverName, Version: serverVersion},
		&mcp.ServerOptions{Instructions: instructions},
	)
	server.AddReceivingMiddleware(traceToolCalls)
	deps.registerTools(server)
	deps.registerResources(server)
	deps.registerPrompts(server)
	return server
}

// Handler returns the Streamable HTTP handler for the MCP server.
func Handler(server *mcp.Server) http.Handler {
	// Stateless (Agentic Standard v2, AS-4): no Mcp-Session-Id is issued, so
	// the server also answers the 2026-07-28 revision's per-request
	// handshake (server/discover) while legacy initialize clients keep
	// working. Every tool is a single request over the read models; nothing
	// here relies on cross-call session state.
	return mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{Stateless: true},
	)
}
