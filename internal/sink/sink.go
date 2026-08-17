// Package sink renders findings.
//
// Text output is written for a human reading a terminal at an unsociable hour:
// severity first, then what moved, then what to do about it. JSON output exists so
// the same findings can be piped into whatever actually pages someone.
package sink

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/anshulforyou/skywatch/internal/rules"
)

type Sink interface {
	Emit(findings []rules.Finding) error
}

type Text struct {
	W io.Writer
}

func (t Text) Emit(findings []rules.Finding) error {
	if len(findings) == 0 {
		return nil
	}

	sorted := make([]rules.Finding, len(findings))
	copy(sorted, findings)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Severity.Rank() != sorted[j].Severity.Rank() {
			return sorted[i].Severity.Rank() > sorted[j].Severity.Rank()
		}
		return rules.Key(sorted[i].Change) < rules.Key(sorted[j].Change)
	})

	for _, f := range sorted {
		c := f.Change
		fmt.Fprintf(t.W, "\n[%s] %s\n", strings.ToUpper(string(f.Severity)), c.Target)
		fmt.Fprintf(t.W, "  contract  %s (%s)\n", c.Address, c.Kind)
		fmt.Fprintf(t.W, "  field     %s (%s)\n", c.Field, c.Change)
		switch c.Change {
		case "added":
			fmt.Fprintf(t.W, "  value     %s\n", c.To)
		case "removed":
			fmt.Fprintf(t.W, "  was       %s\n", c.From)
		default:
			fmt.Fprintf(t.W, "  from      %s\n", c.From)
			fmt.Fprintf(t.W, "  to        %s\n", c.To)
		}
		fmt.Fprintf(t.W, "  blocks    %d -> %d\n", c.FromBlock, c.ToBlock)
		fmt.Fprintf(t.W, "  rule      %s\n", f.Rule)
		if f.Why != "" {
			fmt.Fprintf(t.W, "  why       %s\n", wrap(f.Why, 74, 12))
		}
		if f.Response != "" {
			fmt.Fprintf(t.W, "  response  %s\n", wrap(f.Response, 74, 12))
		}
	}
	return nil
}

// JSONL writes one finding per line, which is what log shippers and alert routers
// want and what a human never has to read.
type JSONL struct {
	W io.Writer
}

type jsonlRecord struct {
	Time     time.Time `json:"time"`
	Severity string    `json:"severity"`
	Rule     string    `json:"rule"`
	Response string    `json:"response,omitempty"`
	Change   any       `json:"change"`
}

func (j JSONL) Emit(findings []rules.Finding) error {
	enc := json.NewEncoder(j.W)
	now := time.Now().UTC()
	for _, f := range findings {
		rec := jsonlRecord{
			Time:     now,
			Severity: string(f.Severity),
			Rule:     f.Rule,
			Response: f.Response,
			Change:   f.Change,
		}
		if err := enc.Encode(rec); err != nil {
			return fmt.Errorf("encode finding: %w", err)
		}
	}
	return nil
}

type Multi []Sink

func (m Multi) Emit(findings []rules.Finding) error {
	for _, s := range m {
		if err := s.Emit(findings); err != nil {
			return err
		}
	}
	return nil
}

// wrap reflows long text under an indented label without breaking words.
func wrap(s string, width, indent int) string {
	words := strings.Fields(s)
	if len(words) == 0 {
		return ""
	}
	pad := strings.Repeat(" ", indent)

	var b strings.Builder
	lineLen := 0
	for i, w := range words {
		if i > 0 {
			if lineLen+1+len(w) > width {
				b.WriteString("\n" + pad)
				lineLen = 0
			} else {
				b.WriteString(" ")
				lineLen++
			}
		}
		b.WriteString(w)
		lineLen += len(w)
	}
	return b.String()
}
