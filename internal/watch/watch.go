// Package watch defines the snapshot-and-diff engine that skywatch is built on.
//
// The design choice worth stating: skywatch primarily reads *state*, not events.
// Events tell you what happened while you were listening. If the process was down,
// if a log was reorged out, or if a contract mutates state without emitting, the
// event stream is silently incomplete. Diffing consecutive state snapshots tells
// you the truth regardless, because it compares what *is* rather than replaying
// what was announced.
//
// State alone is not sufficient either, and on Morpho Vault V2 that is forced by
// the contract rather than a matter of taste. See internal/watch/vault.go.
// The intended end state is both, with a loud alert when the two disagree.
package watch

import (
	"context"
	"math/big"
	"sort"
	"time"
)

// Snapshot is a flat, comparable view of one target's on-chain state at one block.
//
// Fields are configuration: they are expected to be stable, so any movement is
// worth a human looking at it. Info is everything that legitimately moves on its
// own (balances, indices, timestamps). Info is recorded for context and is never
// diffed, because alerting on values that change by design is the fastest way to
// train an on-call rotation to ignore the monitor.
type Snapshot struct {
	Target  string            `json:"target"`
	Kind    string            `json:"kind"`
	Address string            `json:"address"`
	Block   uint64            `json:"block"`
	TakenAt time.Time         `json:"taken_at"`
	Fields  map[string]string `json:"fields"`
	Info    map[string]string `json:"info,omitempty"`
}

func NewSnapshot(target, kind, address string, block uint64) Snapshot {
	return Snapshot{
		Target:  target,
		Kind:    kind,
		Address: address,
		Block:   block,
		TakenAt: time.Now().UTC(),
		Fields:  map[string]string{},
		Info:    map[string]string{},
	}
}

func (s Snapshot) Set(field, value string)   { s.Fields[field] = value }
func (s Snapshot) SetInfo(field, val string) { s.Info[field] = val }

// ChangeKind distinguishes a value moving from a field appearing or vanishing.
// A field that disappears usually means a read failed or an interface changed,
// which is operationally different from a value being deliberately altered.
type ChangeKind string

const (
	ChangeModified ChangeKind = "modified"
	ChangeAdded    ChangeKind = "added"
	ChangeRemoved  ChangeKind = "removed"
)

type Change struct {
	Target    string     `json:"target"`
	Kind      string     `json:"target_kind"`
	Address   string     `json:"address"`
	Field     string     `json:"field"`
	Change    ChangeKind `json:"change"`
	From      string     `json:"from"`
	To        string     `json:"to"`
	FromBlock uint64     `json:"from_block"`
	ToBlock   uint64     `json:"to_block"`
}

// Diff compares two snapshots of the same target and returns every field that moved.
//
// A zero-valued prev (no stored baseline) yields no changes. The first run of a
// watcher establishes the baseline and stays quiet; alerting on everything the
// first time you look at a contract is noise, not signal.
func Diff(prev, cur Snapshot) []Change {
	if prev.Block == 0 && len(prev.Fields) == 0 {
		return nil
	}

	var out []Change
	for field, to := range cur.Fields {
		from, existed := prev.Fields[field]
		switch {
		case !existed:
			out = append(out, change(cur, field, ChangeAdded, "", to, prev.Block))
		case from != to:
			out = append(out, change(cur, field, ChangeModified, from, to, prev.Block))
		}
	}
	for field, from := range prev.Fields {
		if _, still := cur.Fields[field]; !still {
			out = append(out, change(cur, field, ChangeRemoved, from, "", prev.Block))
		}
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Field < out[j].Field })
	return out
}

func change(cur Snapshot, field string, kind ChangeKind, from, to string, fromBlock uint64) Change {
	return Change{
		Target:    cur.Target,
		Kind:      cur.Kind,
		Address:   cur.Address,
		Field:     field,
		Change:    kind,
		From:      from,
		To:        to,
		FromBlock: fromBlock,
		ToBlock:   cur.Block,
	}
}

// Watcher produces one snapshot of one target, pinned to the given block.
type Watcher interface {
	Target() string
	Kind() string
	Address() string
	Snapshot(ctx context.Context, block *big.Int) (Snapshot, error)
}
