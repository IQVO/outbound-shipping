//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aclient"
	"github.com/a2aproject/a2a-go/v2/a2aclient/agentcard"
)

// A SIGTERM handler is registered ONCE for the whole test binary and never
// stopped: run() installs its own signal.NotifyContext, and unregistering the
// last handler would restore Go's default SIGTERM disposition while a retry
// signal is still in flight, killing the test binary ("signal: terminated").
func init() { signal.Notify(make(chan os.Signal, 16), syscall.SIGTERM) }

// freeAddr reserves a loopback port for A2A_ADDR.
func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	return ln.Addr().String()
}

// discover resolves the Agent Card the way a delegating agent does: GET
// <base>/.well-known/agent-card.json (the discovery contract, ADR 0013). The
// card advertises A2A_AGENT_URL, the in-cluster name nothing here can dial,
// so the interface URL is rewritten to the test server, mirroring the
// gateway rewrite that fronts the agent in the cluster. It returns the card
// as SERVED (before the rewrite) and a client built from the rewritten one.
func discover(t *testing.T, base, endpoint string) (served *a2a.AgentCard, client *a2aclient.Client) {
	t.Helper()
	ctx := context.Background()
	card, err := agentcard.DefaultResolver.Resolve(ctx, base)
	if err != nil {
		t.Fatalf("resolve the agent card at %s: %v", base, err)
	}
	raw, _ := json.Marshal(card)
	var rewritten a2a.AgentCard
	if err := json.Unmarshal(raw, &rewritten); err != nil {
		t.Fatal(err)
	}
	for _, i := range rewritten.SupportedInterfaces {
		i.URL = endpoint
	}
	client, err = a2aclient.NewFromCard(ctx, &rewritten)
	if err != nil {
		t.Fatalf("client from the discovered card: %v", err)
	}
	return card, client
}

// serveAgent binds the listener FIRST, so the agent card can advertise the
// address the server really listens on, then serves the cmd's real router
// (newAgent: the card, the JSON-RPC handler, /healthz) over the real deps.
func serveAgent(t *testing.T, url string) (base, advertised string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil) // binds 127.0.0.1:0 now
	base = "http://" + srv.Listener.Addr().String() + "/"
	advertised = testAgentURL // A2A_AGENT_URL: what the cluster would advertise
	deps, closeAdapters, err := buildDeps(url)
	if err != nil {
		t.Fatalf("buildDeps: %v", err)
	}
	t.Cleanup(closeAdapters)
	srv.Config.Handler = newAgent(deps, advertised, "it", quietLogger(), defaultServiceName)
	srv.Start()
	t.Cleanup(srv.Close)
	return base, advertised
}

// reply is one skill answer: the structured envelope and the text summary.
type reply struct {
	t       *testing.T
	skill   string
	env     map[string]any
	summary string
}

// ask sends one skill request as a Data part, the documented wire contract.
func ask(t *testing.T, client *a2aclient.Client, skill string, args map[string]any) reply {
	t.Helper()
	return send(t, client, skill, a2a.NewDataPart(map[string]any{"skill": skill, "arguments": args}))
}

// send sends one message with the given first part and decodes the reply:
// a Data part with the envelope, then a Text part with the summary.
func send(t *testing.T, client *a2aclient.Client, skill string, part *a2a.Part) reply {
	t.Helper()
	resp, err := client.SendMessage(context.Background(), &a2a.SendMessageRequest{Message: a2a.NewMessage(a2a.MessageRoleUser, part)})
	if err != nil {
		t.Fatalf("%s: %v", skill, err)
	}
	msg, ok := resp.(*a2a.Message)
	if !ok || len(msg.Parts) != 2 {
		t.Fatalf("%s: want one agent message of two parts (data, text), got %T %+v", skill, resp, resp)
	}
	data, ok := msg.Parts[0].Content.(a2a.Data)
	if !ok {
		t.Fatalf("%s: first part is %T, want data", skill, msg.Parts[0].Content)
	}
	raw, _ := json.Marshal(data.Value)
	var env map[string]any
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatal(err)
	}
	text, _ := msg.Parts[1].Content.(a2a.Text)
	return reply{t: t, skill: skill, env: env, summary: string(text)}
}

// at walks the envelope along a dotted path ("data.shipmentStatus.load.state",
// list indexes as numbers: "findings.0.code"); a missing step is nil, so an
// omitted field reads as nil.
func (r reply) at(path string) any {
	var cur any = r.env
	for _, step := range strings.Split(path, ".") {
		switch node := cur.(type) {
		case map[string]any:
			cur = node[step]
		case []any:
			i, err := strconv.Atoi(step)
			if err != nil || i >= len(node) {
				return nil
			}
			cur = node[i]
		default:
			return nil
		}
	}
	return cur
}

// expect asserts every path of want (a nil want means "absent"), naming the
// path that differs.
func (r reply) expect(want map[string]any) {
	r.t.Helper()
	for path, w := range want {
		if got := r.at(path); got != w {
			r.t.Errorf("%s: %s = %#v, want %#v", r.skill, path, got, w)
		}
	}
	if r.t.Failed() {
		r.t.Fatalf("answer was %s", r.dump())
	}
}

func (r reply) dump() string {
	raw, _ := json.Marshal(r.env)
	return fmt.Sprintf("%s: %s", r.skill, raw)
}

// wantProblem asserts the in-band RFC 7807-shaped rejection of the ADR.
func (r reply) wantProblem(slug string, status float64) {
	r.t.Helper()
	if r.at("data.shipmentStatus") != nil || r.at("data.cutoffRisk") != nil ||
		r.at("problem.type") != slug || r.at("problem.status") != status {
		r.t.Fatalf("want problem %s (%v), got %s", slug, status, r.dump())
	}
	if !strings.Contains(r.summary, fmt.Sprintf("(%d)", int(status))) {
		r.t.Fatalf("the problem summary must carry the status, got %q", r.summary)
	}
}

// wantTime asserts a JSON timestamp equals want at the microsecond precision
// Postgres keeps.
func (r reply) wantTime(got any, want time.Time, what string) {
	r.t.Helper()
	s, _ := got.(string)
	parsed, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || !parsed.Equal(want.Truncate(time.Microsecond)) {
		r.t.Fatalf("%s = %v (%v), want %s: %s", what, got, err, want.Truncate(time.Microsecond).Format(time.RFC3339Nano), r.dump())
	}
}

// getJSON GETs url and returns the status and body; 0 when nothing answers.
func getJSON(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url) //nolint:gosec // loopback test server
	if err != nil {
		return 0, ""
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}
