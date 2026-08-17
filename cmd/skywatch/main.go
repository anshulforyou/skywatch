// Command skywatch watches Sky ecosystem contracts for configuration drift and
// reports every change against a trigger table that names the agreed response.
//
//	skywatch -config config.yaml -once        one pass, then exit
//	skywatch -config config.yaml -coverage    report fields no rule covers
//	skywatch -config config.yaml              run continuously
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math/big"
	"os"
	"os/signal"
	"sort"
	"syscall"
	"time"

	"github.com/anshulforyou/skywatch/internal/chain"
	"github.com/anshulforyou/skywatch/internal/config"
	"github.com/anshulforyou/skywatch/internal/rules"
	"github.com/anshulforyou/skywatch/internal/sink"
	"github.com/anshulforyou/skywatch/internal/store"
	"github.com/anshulforyou/skywatch/internal/watch"
)

// Exit codes are part of the interface, so -once can gate a scheduled job without
// anything having to parse the output.
//
//	0  no actionable findings
//	1  skywatch could not do its job (config, RPC, or a target it could not read)
//	2  at least one finding at high or critical
const (
	exitOK      = 0
	exitError   = 1
	exitFinding = 2
)

func main() {
	code, err := run()
	if err != nil {
		fmt.Fprintf(os.Stderr, "skywatch: %v\n", err)
		if code == exitOK {
			code = exitError
		}
	}
	os.Exit(code)
}

func run() (int, error) {
	var (
		configPath = flag.String("config", "config.yaml", "path to the config and trigger table")
		once       = flag.Bool("once", false, "run a single pass and exit")
		coverage   = flag.Bool("coverage", false, "report fields that no rule covers, then exit")
		jsonlPath  = flag.String("jsonl", "", "also append findings as JSON lines to this file")
	)
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		return exitError, err
	}

	table, err := rules.NewTable(cfg.Rules)
	if err != nil {
		return exitError, err
	}

	rpcURL, err := cfg.RPCURL()
	if err != nil {
		return exitError, err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	client, err := chain.Dial(ctx, rpcURL)
	if err != nil {
		return exitError, err
	}
	defer client.Close()

	chainID, err := client.ChainID(ctx)
	if err != nil {
		return exitError, fmt.Errorf("could not reach the RPC endpoint: %w", err)
	}
	if chainID.Cmp(big.NewInt(1)) != 0 {
		// Every address in the shipped config is Ethereum mainnet. Watching them
		// on another chain would read them as empty and report the world on fire.
		return exitError, fmt.Errorf("connected to chain id %s, but the configured targets are Ethereum mainnet (chain id 1)", chainID)
	}

	watchers, err := buildWatchers(client, cfg)
	if err != nil {
		return exitError, err
	}

	db, err := store.Open(cfg.StateDir)
	if err != nil {
		return exitError, err
	}

	out := sink.Multi{sink.Text{W: os.Stdout}}
	if *jsonlPath != "" {
		f, err := os.OpenFile(*jsonlPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return exitError, fmt.Errorf("open jsonl output: %w", err)
		}
		defer f.Close()
		out = append(out, sink.JSONL{W: f})
	}

	if *coverage {
		return exitOK, reportCoverage(ctx, client, cfg, table, watchers)
	}

	if *once {
		// pass returns whatever it managed to observe alongside any failures. A
		// target that could not be read must not discard the findings from the
		// targets that could: partial results are the normal case for a monitor
		// talking to a rate-limited RPC, and losing them is worse than the error.
		findings, passErr := pass(ctx, client, cfg, db, table, watchers, out)

		code := exitOK
		for _, f := range findings {
			if f.Severity.Rank() >= rules.SevHigh.Rank() {
				code = exitFinding
				break
			}
		}
		return code, passErr
	}

	interval, err := cfg.Interval()
	if err != nil {
		return exitError, err
	}

	fmt.Printf("skywatch: watching %d targets every %s (state in %s)\n", len(watchers), interval, cfg.StateDir)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	if _, err := pass(ctx, client, cfg, db, table, watchers, out); err != nil {
		fmt.Fprintf(os.Stderr, "skywatch: pass failed: %v\n", err)
	}

	for {
		select {
		case <-ctx.Done():
			fmt.Println("\nskywatch: shutting down")
			return exitOK, nil
		case <-ticker.C:
			// A failed pass must not kill the daemon. RPC endpoints rate-limit and
			// time out routinely, and a monitor that exits on the first transport
			// error is a monitor that is not running when you need it.
			if _, err := pass(ctx, client, cfg, db, table, watchers, out); err != nil {
				fmt.Fprintf(os.Stderr, "skywatch: pass failed: %v\n", err)
			}
		}
	}
}

func buildWatchers(client *chain.Client, cfg *config.Config) ([]watch.Watcher, error) {
	var ws []watch.Watcher
	for _, t := range cfg.Targets {
		switch t.Kind {
		case watch.KindSafe:
			w, err := watch.NewSafe(client, t.Name, t.Address)
			if err != nil {
				return nil, err
			}
			ws = append(ws, w)
		case watch.KindMorphoVaultV2:
			caps := make([]watch.CapID, 0, len(t.CapIDs))
			for _, c := range t.CapIDs {
				caps = append(caps, watch.CapID{ID: c.ID, Label: c.Label})
			}
			w, err := watch.NewMorphoVaultV2(client, t.Name, t.Address, t.RoleWatch, caps)
			if err != nil {
				return nil, err
			}
			ws = append(ws, w)
		}
	}
	return ws, nil
}

// pass takes one snapshot of every target, diffs against the stored baseline,
// classifies the result and emits it.
func pass(
	ctx context.Context,
	client *chain.Client,
	cfg *config.Config,
	db *store.Store,
	table *rules.Table,
	watchers []watch.Watcher,
	out sink.Sink,
) ([]rules.Finding, error) {
	head, err := client.BlockNumber(ctx)
	if err != nil {
		return nil, fmt.Errorf("get head: %w", err)
	}

	// Back off from the tip so a reorg cannot produce a change that un-happens.
	block := head
	if cfg.ConfirmationDepth > 0 {
		if head < cfg.ConfirmationDepth {
			return nil, fmt.Errorf("chain head %d is below the configured confirmation depth %d", head, cfg.ConfirmationDepth)
		}
		block = head - cfg.ConfirmationDepth
	}
	at := new(big.Int).SetUint64(block)

	var (
		all      []rules.Finding
		failures []error
	)

	for _, w := range watchers {
		cur, err := w.Snapshot(ctx, at)
		if err != nil {
			// One unreachable target must not stop the others being checked.
			failures = append(failures, err)
			continue
		}

		prev, err := db.Load(w.Target())
		if err != nil {
			failures = append(failures, err)
			continue
		}

		changes := watch.Diff(prev, cur)
		if len(changes) > 0 {
			all = append(all, table.Evaluate(changes)...)
		}

		if err := db.Save(cur); err != nil {
			failures = append(failures, err)
		}

		if prev.Block == 0 && len(prev.Fields) == 0 {
			fmt.Printf("skywatch: baseline established for %s (%d fields at block %d)\n", w.Target(), len(cur.Fields), cur.Block)
		}
	}

	if len(all) > 0 {
		fmt.Printf("\nskywatch: %d change(s) at block %d\n", len(all), block)
		if err := out.Emit(all); err != nil {
			failures = append(failures, err)
		}
	}

	if len(failures) > 0 {
		return all, errors.Join(failures...)
	}
	return all, nil
}

// reportCoverage takes one snapshot of everything and lists the fields no rule
// matches. This is the trigger table's own test: it answers "what am I reading
// that nobody has decided how to respond to?".
func reportCoverage(
	ctx context.Context,
	client *chain.Client,
	cfg *config.Config,
	table *rules.Table,
	watchers []watch.Watcher,
) error {
	head, err := client.BlockNumber(ctx)
	if err != nil {
		return err
	}
	block := head
	if cfg.ConfirmationDepth > 0 && head > cfg.ConfirmationDepth {
		block = head - cfg.ConfirmationDepth
	}
	at := new(big.Int).SetUint64(block)

	var snaps []watch.Snapshot
	total := 0
	for _, w := range watchers {
		s, err := w.Snapshot(ctx, at)
		if err != nil {
			return err
		}
		snaps = append(snaps, s)
		total += len(s.Fields)
	}

	uncovered := table.Coverage(snaps)
	sort.Strings(uncovered)

	fmt.Printf("skywatch coverage at block %d\n", block)
	fmt.Printf("  targets          %d\n", len(snaps))
	fmt.Printf("  fields observed  %d\n", total)
	fmt.Printf("  rules            %d\n", len(cfg.Rules))
	fmt.Printf("  uncovered        %d\n", len(uncovered))

	if len(uncovered) == 0 {
		fmt.Println("\nEvery observed field has a rule.")
		return nil
	}

	fmt.Println("\nNo rule covers these fields. Each one is a change that could happen with no agreed response:")
	for _, k := range uncovered {
		fmt.Printf("  %s\n", k)
	}
	return nil
}
