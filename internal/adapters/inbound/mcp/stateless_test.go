// The Streamable HTTP handler is stateless (Agentic Standard v2, AS-4): no
// Mcp-Session-Id is issued, and the 2026-07-28 per-request handshake
// (server/discover) answers while legacy initialize clients keep working.
// Raw POSTs, no SDK client: these pin the wire facts, not the SDK's
// negotiation.
package mcp_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	inboundmcp "github.com/claudioed/outbound-shipping/internal/adapters/inbound/mcp"
)

const newProtocol = "2026-07-28"

// newProtocolParams is the per-request _meta every 2026-07-28 call carries.
func newProtocolParams() map[string]any {
	return map[string]any{"_meta": map[string]any{
		"io.modelcontextprotocol/protocolVersion":    newProtocol,
		"io.modelcontextprotocol/clientCapabilities": map[string]any{},
	}}
}

// rawPost sends one JSON-RPC request and returns the status, the response
// headers and the decoded JSON-RPC response. A text/event-stream body is
// unwrapped to its first data: line.
func rawPost(t *testing.T, url string, headers map[string]string, method string, params any) (int, http.Header, map[string]any) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatalf("marshal request: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", method, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	payload := string(raw)
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		for _, line := range strings.Split(payload, "\n") {
			if data, ok := strings.CutPrefix(line, "data:"); ok {
				payload = strings.TrimSpace(data)
				break
			}
		}
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(payload), &out); err != nil {
		t.Fatalf("%s: response is not JSON (%v): %s", method, err, raw)
	}
	return resp.StatusCode, resp.Header, out
}

// newStatelessServer serves the REAL handler over the real server. Listing
// tools and the handshake never run a tool handler, so Deps is empty.
func newStatelessServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(inboundmcp.Handler(inboundmcp.NewServer(inboundmcp.Deps{})))
	t.Cleanup(srv.Close)
	return srv.URL
}

func resultOf(t *testing.T, resp map[string]any) map[string]any {
	t.Helper()
	if e, ok := resp["error"]; ok {
		t.Fatalf("JSON-RPC error: %v", e)
	}
	res, ok := resp["result"].(map[string]any)
	if !ok {
		t.Fatalf("response has no result object: %v", resp)
	}
	return res
}

// TestStateless_ServerDiscoverAdvertisesNewRevision: server/discover with no
// initialize and no session answers 200, issues no Mcp-Session-Id and lists
// 2026-07-28.
func TestStateless_ServerDiscoverAdvertisesNewRevision(t *testing.T) {
	status, hdr, resp := rawPost(t, newStatelessServer(t), map[string]string{
		"MCP-Protocol-Version": newProtocol,
		"Mcp-Method":           "server/discover",
	}, "server/discover", newProtocolParams())
	if status != http.StatusOK {
		t.Fatalf("server/discover status = %d, want 200 (body %v)", status, resp)
	}
	if id := hdr.Get("Mcp-Session-Id"); id != "" {
		t.Errorf("stateless server issued Mcp-Session-Id %q", id)
	}
	versions, _ := resultOf(t, resp)["supportedVersions"].([]any)
	for _, v := range versions {
		if v == newProtocol {
			return
		}
	}
	t.Fatalf("supportedVersions = %v, want it to contain %s", versions, newProtocol)
}

// TestStateless_LegacyInitializeIssuesNoSession: a legacy initialize still
// answers 200 and negotiates the legacy revision, but never issues a session.
func TestStateless_LegacyInitializeIssuesNoSession(t *testing.T) {
	status, hdr, resp := rawPost(t, newStatelessServer(t), map[string]string{
		"MCP-Protocol-Version": "2025-06-18",
	}, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "legacy-client", "version": "0.0.1"},
	})
	if status != http.StatusOK {
		t.Fatalf("legacy initialize status = %d, want 200 (body %v)", status, resp)
	}
	if id := hdr.Get("Mcp-Session-Id"); id != "" {
		t.Errorf("stateless server issued Mcp-Session-Id %q on initialize", id)
	}
	if got := resultOf(t, resp)["protocolVersion"]; got != "2025-06-18" {
		t.Errorf("protocolVersion = %v, want 2025-06-18", got)
	}
}

// TestStateless_ToolsListWithoutHandshake: tools/list answers without any
// prior initialize and carries every tool's authority in _meta.
func TestStateless_ToolsListWithoutHandshake(t *testing.T) {
	status, _, resp := rawPost(t, newStatelessServer(t), map[string]string{
		"MCP-Protocol-Version": newProtocol,
		"Mcp-Method":           "tools/list",
	}, "tools/list", newProtocolParams())
	if status != http.StatusOK {
		t.Fatalf("tools/list status = %d, want 200 (body %v)", status, resp)
	}
	tools, _ := resultOf(t, resp)["tools"].([]any)
	if len(tools) == 0 {
		t.Fatal("tools/list returned no tool")
	}
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		meta, _ := tool["_meta"].(map[string]any)
		if lvl, _ := meta["com.warehouse/authority"].(string); lvl == "" {
			t.Errorf("tool %v declares no authority in _meta", tool["name"])
		}
	}
}
