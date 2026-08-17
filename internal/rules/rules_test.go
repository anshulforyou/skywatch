package rules

import (
	"testing"

	"github.com/anshulforyou/skywatch/internal/watch"
)

func change(kind, target, field, from, to string) watch.Change {
	return watch.Change{
		Kind:   kind,
		Target: target,
		Field:  field,
		From:   from,
		To:     to,
		Change: watch.ChangeModified,
	}
}

func TestMatchWildcard(t *testing.T) {
	cases := []struct {
		pattern, s string
		want       bool
	}{
		{"safe/*/threshold", "safe/my-safe/threshold", true},
		{"safe/*/threshold", "safe/a/b/threshold", true}, // * must span separators
		{"safe/*/threshold", "morpho/my-safe/threshold", false},
		{"safe/*/threshold", "safe/my-safe/owners", false},
		{"morpho_vault_v2/*/role.allocator[*]", "morpho_vault_v2/v/role.allocator[0xabc]", true},
		{"morpho_vault_v2/*/role.allocator[*]", "morpho_vault_v2/v/role.sentinel[0xabc]", false},
		{"morpho_vault_v2/*/fee.*", "morpho_vault_v2/v/fee.management", true},
		{"exact", "exact", true},
		{"exact", "exactly", false},
		{"*", "anything/at/all", true},
	}
	for _, c := range cases {
		if got := matchWildcard(c.pattern, c.s); got != c.want {
			t.Errorf("matchWildcard(%q, %q) = %v, want %v", c.pattern, c.s, got, c.want)
		}
	}
}

// A change nobody wrote a rule for must never vanish. Silent gaps in a trigger
// table are how a monitor develops a blind spot that is only found afterwards.
func TestUnmatchedChangeSurfacesAsUnclassified(t *testing.T) {
	table, err := NewTable([]Rule{
		{Name: "only-threshold", Match: "safe/*/threshold", Severity: SevHigh, Response: "check it"},
	})
	if err != nil {
		t.Fatal(err)
	}

	got := table.Evaluate([]watch.Change{change("safe", "s", "guard", "0x0", "0xbad")})
	if len(got) != 1 {
		t.Fatalf("want 1 finding, got %d", len(got))
	}
	if got[0].Rule != "(unclassified)" {
		t.Errorf("want unclassified, got rule %q", got[0].Rule)
	}
	if got[0].Severity == SevSuppress {
		t.Error("an unmatched change must not be suppressed")
	}
}

func TestFirstMatchWins(t *testing.T) {
	table, err := NewTable([]Rule{
		{Name: "collapsed", Match: "safe/*/threshold", WhenTo: "^1$", Severity: SevCritical, Response: "halt"},
		{Name: "general", Match: "safe/*/threshold", Severity: SevHigh, Response: "verify"},
	})
	if err != nil {
		t.Fatal(err)
	}

	got := table.Evaluate([]watch.Change{change("safe", "s", "threshold", "3", "1")})
	if got[0].Rule != "collapsed" || got[0].Severity != SevCritical {
		t.Errorf("specific rule should win: got %q at %q", got[0].Rule, got[0].Severity)
	}

	got = table.Evaluate([]watch.Change{change("safe", "s", "threshold", "3", "2")})
	if got[0].Rule != "general" || got[0].Severity != SevHigh {
		t.Errorf("value guard should not match: got %q at %q", got[0].Rule, got[0].Severity)
	}
}

func TestSuppressDropsTheFinding(t *testing.T) {
	table, err := NewTable([]Rule{
		{Name: "derived", Match: "safe/*/owner_count", Severity: SevSuppress},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := table.Evaluate([]watch.Change{change("safe", "s", "owner_count", "3", "4")}); len(got) != 0 {
		t.Fatalf("suppressed change should produce nothing, got %+v", got)
	}
}

// The core promise of the tool: an actionable alert always says what to do.
// A severity without a response is the alert-fatigue pattern this exists to avoid,
// so it is rejected at load time rather than discovered at 3am.
func TestActionableRuleMustNameAResponse(t *testing.T) {
	_, err := NewTable([]Rule{
		{Name: "no-response", Match: "safe/*/threshold", Severity: SevCritical},
	})
	if err == nil {
		t.Fatal("a critical rule with no response must be rejected")
	}
}

func TestInfoRuleNeedsNoResponse(t *testing.T) {
	if _, err := NewTable([]Rule{
		{Name: "fyi", Match: "safe/*/nonce", Severity: SevInfo},
	}); err != nil {
		t.Fatalf("info rules should not require a response: %v", err)
	}
}

func TestInvalidSeverityRejected(t *testing.T) {
	if _, err := NewTable([]Rule{
		{Name: "bad", Match: "x", Severity: Severity("urgent")},
	}); err == nil {
		t.Fatal("an unknown severity must be rejected at load time")
	}
}

func TestBadRegexpRejected(t *testing.T) {
	if _, err := NewTable([]Rule{
		{Name: "bad", Match: "x", WhenTo: "([", Severity: SevInfo},
	}); err == nil {
		t.Fatal("an invalid when_to regexp must be rejected at load time")
	}
}

func TestCoverageFindsUnruledFields(t *testing.T) {
	table, err := NewTable([]Rule{
		{Name: "threshold", Match: "safe/*/threshold", Severity: SevHigh, Response: "check"},
	})
	if err != nil {
		t.Fatal(err)
	}

	s := watch.NewSnapshot("s", "safe", "0xabc", 1)
	s.Set("threshold", "3")
	s.Set("guard", "0x0")

	got := table.Coverage([]watch.Snapshot{s})
	if len(got) != 1 || got[0] != "safe/s/guard" {
		t.Errorf("want [safe/s/guard], got %v", got)
	}
}
