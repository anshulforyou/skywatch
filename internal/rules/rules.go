// Package rules is the trigger table.
//
// The premise of the whole tool: a monitor is only useful if every alert maps to a
// decision someone has already agreed to make. An alert that arrives without a
// named response is a notification, not a control. So the unit here is not
// "condition to watch" but "condition, severity, and what we do about it".
//
// Two properties are deliberate:
//
//   - First match wins, so ordering encodes precedence and a specific rule can sit
//     above a general one.
//   - A change that matches no rule is NOT dropped. It surfaces as Unclassified.
//     Silent gaps in a trigger table are how monitors develop blind spots that
//     nobody discovers until the incident review, so the tool refuses to have them.
package rules

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/anshulforyou/skywatch/internal/watch"
)

type Severity string

const (
	SevCritical Severity = "critical"
	SevHigh     Severity = "high"
	SevMedium   Severity = "medium"
	SevInfo     Severity = "info"
	SevSuppress Severity = "suppress"
)

var severityRank = map[Severity]int{
	SevCritical: 4,
	SevHigh:     3,
	SevMedium:   2,
	SevInfo:     1,
	SevSuppress: 0,
}

func (s Severity) Rank() int { return severityRank[s] }

func (s Severity) Valid() bool {
	_, ok := severityRank[s]
	return ok
}

// Rule maps an observed change to a severity and an agreed response.
type Rule struct {
	Name string `yaml:"name"`

	// Match is a wildcard pattern against "<kind>/<target>/<field>".
	// A single * matches any run of characters, including separators.
	Match string `yaml:"match"`

	// WhenTo and WhenFrom optionally constrain the rule to particular values,
	// as regular expressions. This is what lets "threshold changed" and
	// "threshold dropped to 1" be different severities.
	WhenTo   string `yaml:"when_to,omitempty"`
	WhenFrom string `yaml:"when_from,omitempty"`

	Severity Severity `yaml:"severity"`

	// Response is what the on-call person is expected to actually do. Required
	// for anything above info, because a severity without a response is exactly
	// the alert-fatigue pattern this tool exists to avoid.
	Response string `yaml:"response,omitempty"`

	// Why records the reasoning, so a future reader can tell whether the rule is
	// still correct rather than being afraid to touch it.
	Why string `yaml:"why,omitempty"`

	reTo   *regexp.Regexp
	reFrom *regexp.Regexp
}

type Finding struct {
	Change   watch.Change `json:"change"`
	Rule     string       `json:"rule"`
	Severity Severity     `json:"severity"`
	Response string       `json:"response,omitempty"`
	Why      string       `json:"why,omitempty"`
}

type Table struct {
	rules []Rule
}

func NewTable(rs []Rule) (*Table, error) {
	compiled := make([]Rule, 0, len(rs))
	for i, r := range rs {
		if r.Match == "" {
			return nil, fmt.Errorf("rule %d (%q): match is required", i, r.Name)
		}
		if !r.Severity.Valid() {
			return nil, fmt.Errorf("rule %q: %q is not a valid severity", r.Name, r.Severity)
		}
		if r.Severity.Rank() >= severityRank[SevMedium] && strings.TrimSpace(r.Response) == "" {
			return nil, fmt.Errorf("rule %q is severity %q but names no response: every actionable alert must say what to do", r.Name, r.Severity)
		}
		if r.WhenTo != "" {
			re, err := regexp.Compile(r.WhenTo)
			if err != nil {
				return nil, fmt.Errorf("rule %q: when_to is not a valid regexp: %w", r.Name, err)
			}
			r.reTo = re
		}
		if r.WhenFrom != "" {
			re, err := regexp.Compile(r.WhenFrom)
			if err != nil {
				return nil, fmt.Errorf("rule %q: when_from is not a valid regexp: %w", r.Name, err)
			}
			r.reFrom = re
		}
		compiled = append(compiled, r)
	}
	return &Table{rules: compiled}, nil
}

// Key is the string a rule pattern is matched against.
func Key(c watch.Change) string {
	return c.Kind + "/" + c.Target + "/" + c.Field
}

// Evaluate classifies every change. Changes matching a suppress rule are dropped.
// Changes matching nothing come back as Unclassified rather than disappearing.
func (t *Table) Evaluate(changes []watch.Change) []Finding {
	var out []Finding
	for _, c := range changes {
		f, drop := t.classify(c)
		if drop {
			continue
		}
		out = append(out, f)
	}
	return out
}

func (t *Table) classify(c watch.Change) (Finding, bool) {
	key := Key(c)
	for _, r := range t.rules {
		if !matchWildcard(r.Match, key) {
			continue
		}
		if r.reTo != nil && !r.reTo.MatchString(c.To) {
			continue
		}
		if r.reFrom != nil && !r.reFrom.MatchString(c.From) {
			continue
		}
		if r.Severity == SevSuppress {
			return Finding{}, true
		}
		return Finding{
			Change:   c,
			Rule:     r.Name,
			Severity: r.Severity,
			Response: r.Response,
			Why:      r.Why,
		}, false
	}

	return Finding{
		Change:   c,
		Rule:     "(unclassified)",
		Severity: SevMedium,
		Response: "No rule covers this field. Decide what the correct response is and add a rule, or add an explicit suppress rule if the change is expected. Leaving it unclassified means the next occurrence is equally unexplained.",
		Why:      "The trigger table is meant to be exhaustive over the fields skywatch reads. This is a gap in it.",
	}, false
}

// Coverage reports which of the fields skywatch is currently reading have no rule
// covering them. Run it against a live snapshot to find holes in the trigger table
// before an incident does.
func (t *Table) Coverage(snapshots []watch.Snapshot) []string {
	var uncovered []string
	for _, s := range snapshots {
		for field := range s.Fields {
			key := s.Kind + "/" + s.Target + "/" + field
			if !t.covers(key) {
				uncovered = append(uncovered, key)
			}
		}
	}
	return uncovered
}

func (t *Table) covers(key string) bool {
	for _, r := range t.rules {
		if matchWildcard(r.Match, key) {
			return true
		}
	}
	return false
}

// matchWildcard implements glob matching where '*' spans any characters including
// separators. Deliberately not filepath.Match, whose '*' stops at '/' and would
// make patterns like "safe/*/threshold" behave differently from how they read.
func matchWildcard(pattern, s string) bool {
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return pattern == s
	}

	if !strings.HasPrefix(s, parts[0]) {
		return false
	}
	s = s[len(parts[0]):]

	last := parts[len(parts)-1]
	middle := parts[1 : len(parts)-1]

	for _, part := range middle {
		if part == "" {
			continue
		}
		i := strings.Index(s, part)
		if i < 0 {
			return false
		}
		s = s[i+len(part):]
	}

	return strings.HasSuffix(s, last)
}
