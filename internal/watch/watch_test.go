package watch

import "testing"

func snap(block uint64, fields map[string]string) Snapshot {
	s := NewSnapshot("t", "safe", "0xabc", block)
	for k, v := range fields {
		s.Set(k, v)
	}
	return s
}

// The first observation of a target must be silent. A monitor that reports every
// field the first time it looks at a contract buries the one real change under a
// hundred non-events, and that is how an on-call rotation learns to ignore it.
func TestDiffFirstRunEstablishesBaselineSilently(t *testing.T) {
	cur := snap(100, map[string]string{"threshold": "3", "owners": "0xa,0xb"})

	if got := Diff(Snapshot{}, cur); len(got) != 0 {
		t.Fatalf("first run should produce no changes, got %d: %+v", len(got), got)
	}
}

func TestDiffDetectsModification(t *testing.T) {
	prev := snap(100, map[string]string{"threshold": "3"})
	cur := snap(120, map[string]string{"threshold": "1"})

	got := Diff(prev, cur)
	if len(got) != 1 {
		t.Fatalf("want 1 change, got %d: %+v", len(got), got)
	}
	c := got[0]
	if c.Field != "threshold" || c.From != "3" || c.To != "1" {
		t.Errorf("wrong change: %+v", c)
	}
	if c.Change != ChangeModified {
		t.Errorf("want %q, got %q", ChangeModified, c.Change)
	}
	if c.FromBlock != 100 || c.ToBlock != 120 {
		t.Errorf("want blocks 100 -> 120, got %d -> %d", c.FromBlock, c.ToBlock)
	}
}

// A field vanishing is operationally different from a value changing: it usually
// means a read failed or the interface moved, not that someone made a decision.
func TestDiffDistinguishesAddedAndRemoved(t *testing.T) {
	prev := snap(100, map[string]string{"threshold": "3", "guard": "0xg"})
	cur := snap(120, map[string]string{"threshold": "3", "module": "0xm"})

	byField := map[string]Change{}
	for _, c := range Diff(prev, cur) {
		byField[c.Field] = c
	}

	if len(byField) != 2 {
		t.Fatalf("want 2 changes, got %d: %+v", len(byField), byField)
	}
	if got := byField["module"].Change; got != ChangeAdded {
		t.Errorf("module: want %q, got %q", ChangeAdded, got)
	}
	if got := byField["guard"].Change; got != ChangeRemoved {
		t.Errorf("guard: want %q, got %q", ChangeRemoved, got)
	}
	if got := byField["guard"].From; got != "0xg" {
		t.Errorf("a removed field must carry its last known value, got %q", got)
	}
}

func TestDiffIgnoresInfoFields(t *testing.T) {
	prev := NewSnapshot("t", "safe", "0xabc", 100)
	prev.Set("threshold", "3")
	prev.SetInfo("nonce", "1")

	cur := NewSnapshot("t", "safe", "0xabc", 120)
	cur.Set("threshold", "3")
	cur.SetInfo("nonce", "999")

	// Nonce moves on every Safe transaction. Diffing it would fire forever.
	if got := Diff(prev, cur); len(got) != 0 {
		t.Fatalf("info fields must never produce changes, got %+v", got)
	}
}

func TestDiffIsStableWhenNothingMoves(t *testing.T) {
	fields := map[string]string{"threshold": "3", "owners": "0xa,0xb", "guard": "0x0"}
	if got := Diff(snap(100, fields), snap(200, fields)); len(got) != 0 {
		t.Fatalf("identical state across blocks must be silent, got %+v", got)
	}
}

func TestJoinExceptRemovesAbdicatedSelectors(t *testing.T) {
	// The live-instant set is what carries risk. A zero timelock on an abdicated
	// selector is harmless because the function can never be called again.
	got := joinExcept(
		[]string{"setIsAllocator", "setAdapterRegistry", "setMaxRate"},
		[]string{"setAdapterRegistry"},
	)
	if want := "setIsAllocator,setMaxRate"; got != want {
		t.Errorf("want %q, got %q", want, got)
	}
}

func TestJoinExceptEmptyIsExplicit(t *testing.T) {
	// "(none)" rather than "" so an empty set is distinguishable from a field
	// that failed to populate.
	if got := joinExcept([]string{"a"}, []string{"a"}); got != "(none)" {
		t.Errorf("want %q, got %q", "(none)", got)
	}
}
