package a2a

import (
	"fmt"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
)

// authorityTagPrefix is the pinned skill-tag form of a declaration (Agentic
// Standard v2): "authority:L1" .. "authority:L4".
const authorityTagPrefix = "authority:"

// skillAuthorityViolation returns why a skill breaks the authority rule, or
// "": exactly one authority:<L> tag with L in L1..L4; a skill tagged "write"
// must be L3 (L4 is forbidden here: no ADR grants it) and a non-write skill
// must be L1 or L2. This context's A2A surface is read-only (ADR 0013): every
// skill is L1, except shipment_status, which is L2 because include=audit
// returns the audit_load recommendation (ADR 0014).
func skillAuthorityViolation(s a2a.AgentSkill) string {
	var levels []string
	write := false
	for _, tag := range s.Tags {
		if lvl, ok := strings.CutPrefix(tag, authorityTagPrefix); ok {
			levels = append(levels, lvl)
		}
		if tag == "write" {
			write = true
		}
	}
	if len(levels) != 1 {
		return fmt.Sprintf("must carry exactly one %s<L> tag, got %v", authorityTagPrefix, levels)
	}
	level := levels[0]
	switch level {
	case "L1", "L2", "L3", "L4":
	default:
		return fmt.Sprintf("declares unknown authority level %q", level)
	}
	switch {
	case write && level != "L3":
		return fmt.Sprintf("is tagged write so it must be L3 (L4 is forbidden here), got %s", level)
	case !write && level != "L1" && level != "L2":
		return fmt.Sprintf("is a read skill so it must be L1 or L2, got %s", level)
	}
	return ""
}

// TestEveryAgentToolDeclaresAuthority (A2A half; the MCP half lives in the
// mcp package and the static sensor in internal/architecture) asserts every
// skill on the Agent Card declares exactly one valid authority level, and that
// this read-only agent's skills are L1, with shipment_status at L2.
func TestEveryAgentToolDeclaresAuthority(t *testing.T) {
	card := Card(Config{AgentURL: testAgentURL, Version: "1.0.0"})
	if len(card.Skills) == 0 {
		t.Fatal("card has no skills; the sensor is looking at nothing")
	}
	for _, s := range card.Skills {
		if v := skillAuthorityViolation(s); v != "" {
			t.Errorf("skill %q %s", s.ID, v)
		}
		want := authorityTagPrefix + "L1"
		if s.ID == skillShipmentStatus {
			want = authorityTagPrefix + "L2"
		}
		if !containsTag(s.Tags, want) {
			t.Errorf("skill %q must carry %s: the agent is read-only, and the skill that can return the audit is L2", s.ID, want)
		}
	}
}

// TestAuthoritySensorBites proves the helper is not vacuous.
func TestAuthoritySensorBites(t *testing.T) {
	for name, tags := range map[string][]string{
		"no level":         {"read"},
		"two levels":       {"authority:L1", "authority:L2"},
		"unknown level":    {"authority:L9"},
		"write below L3":   {"write", "authority:L1"},
		"read at L3":       {"read", "authority:L3"},
		"write at L4":      {"write", "authority:L4"},
		"read at L4":       {"authority:L4"},
		"empty level text": {"authority:"},
	} {
		if skillAuthorityViolation(a2a.AgentSkill{Tags: tags}) == "" {
			t.Errorf("%s: %v must be a violation", name, tags)
		}
	}
	for _, tags := range [][]string{{"read", "authority:L1"}, {"authority:L2"}, {"write", "authority:L3"}} {
		if v := skillAuthorityViolation(a2a.AgentSkill{Tags: tags}); v != "" {
			t.Errorf("%v must pass, got %q", tags, v)
		}
	}
}
