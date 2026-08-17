package watch

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/anshulforyou/skywatch/internal/chain"
)

// KindSafe watches a Gnosis Safe / Safe{Wallet} multisig for configuration drift:
// signer set, threshold, enabled modules, the guard, the fallback handler, and the
// singleton the proxy delegates to.
//
// Threshold and owners are the obvious ones. The three that actually matter and get
// forgotten:
//
//   - Modules. An enabled module can move funds with no signatures at all. Adding
//     one is functionally equivalent to setting the threshold to zero for that
//     module's capabilities, and it is much quieter.
//   - Guard. A guard sits in the execution path of every transaction. A malicious
//     guard can censor or grief; removing an expected guard removes a control.
//   - Singleton. The proxy's slot 0 points at the implementation. Change it and
//     every other field you are reading becomes meaningless, because the code
//     interpreting them is different code.
const KindSafe = "safe"

const safeABIJSON = `[
 {"name":"getOwners","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address[]"}]},
 {"name":"getThreshold","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"name":"getModulesPaginated","type":"function","stateMutability":"view","inputs":[{"name":"start","type":"address"},{"name":"pageSize","type":"uint256"}],"outputs":[{"name":"array","type":"address[]"},{"name":"next","type":"address"}]},
 {"name":"VERSION","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"string"}]},
 {"name":"nonce","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]}
]`

var safeABI = chain.MustABI("safe", safeABIJSON)

// Safe keeps these behind fixed storage slots rather than getters. Derived rather
// than hardcoded so the constant is checkable against the Safe source by eye.
var (
	slotSingleton       = common.Hash{} // slot 0
	slotFallbackHandler = crypto.Keccak256Hash([]byte("fallback_manager.handler.address"))
	slotGuard           = crypto.Keccak256Hash([]byte("guard_manager.guard.address"))
)

// SENTINEL_MODULES, the head and tail of the Safe's linked list of modules.
var sentinelModules = common.HexToAddress("0x1")

type Safe struct {
	name    string
	address common.Address
	client  *chain.Client
}

func NewSafe(client *chain.Client, name, address string) (*Safe, error) {
	if !common.IsHexAddress(address) {
		return nil, fmt.Errorf("safe %q: %q is not a valid address", name, address)
	}
	return &Safe{name: name, address: common.HexToAddress(address), client: client}, nil
}

func (s *Safe) Target() string  { return s.name }
func (s *Safe) Kind() string    { return KindSafe }
func (s *Safe) Address() string { return s.address.Hex() }

func (s *Safe) Snapshot(ctx context.Context, block *big.Int) (Snapshot, error) {
	snap := NewSnapshot(s.name, KindSafe, s.address.Hex(), block.Uint64())

	size, err := s.client.CodeSize(ctx, s.address, block)
	if err != nil {
		return snap, err
	}
	if size == 0 {
		return snap, fmt.Errorf("safe %s (%s): no contract code at this address", s.name, s.address.Hex())
	}

	threshold, err := s.client.Call(ctx, safeABI, s.address, block, "getThreshold")
	if err != nil {
		return snap, err
	}
	th, ok := threshold[0].(*big.Int)
	if !ok {
		return snap, fmt.Errorf("safe %s: unexpected type for threshold", s.name)
	}

	ownersOut, err := s.client.Call(ctx, safeABI, s.address, block, "getOwners")
	if err != nil {
		return snap, err
	}
	owners, ok := ownersOut[0].([]common.Address)
	if !ok {
		return snap, fmt.Errorf("safe %s: unexpected type for owners", s.name)
	}

	modules, err := s.modules(ctx, block)
	if err != nil {
		return snap, err
	}

	singleton, err := s.client.StorageAt(ctx, s.address, slotSingleton, block)
	if err != nil {
		return snap, err
	}
	handler, err := s.client.StorageAt(ctx, s.address, slotFallbackHandler, block)
	if err != nil {
		return snap, err
	}
	guard, err := s.client.StorageAt(ctx, s.address, slotGuard, block)
	if err != nil {
		return snap, err
	}

	snap.Set("threshold", th.String())
	snap.Set("owner_count", fmt.Sprint(len(owners)))
	snap.Set("owners", joinAddresses(owners))
	snap.Set("module_count", fmt.Sprint(len(modules)))
	snap.Set("modules", joinAddresses(modules))
	snap.Set("singleton", addressFromSlot(singleton))
	snap.Set("fallback_handler", addressFromSlot(handler))
	snap.Set("guard", addressFromSlot(guard))

	// The threshold on its own does not say how much redundancy the Safe has.
	// "1 of 3" and "1 of 9" are the same threshold and very different postures,
	// so record the shape as a single readable field that a rule can match on.
	snap.Set("policy", fmt.Sprintf("%s-of-%d", th.String(), len(owners)))

	// Nonce moves with every executed transaction, so it belongs in Info. It is
	// useful context when reading an alert (was there activity around the change?)
	// but diffing it would fire on every single Safe transaction forever.
	if nonce, err := s.client.Call(ctx, safeABI, s.address, block, "nonce"); err == nil {
		if n, ok := nonce[0].(*big.Int); ok {
			snap.SetInfo("nonce", n.String())
		}
	}
	if version, err := s.client.Call(ctx, safeABI, s.address, block, "VERSION"); err == nil {
		if v, ok := version[0].(string); ok {
			snap.SetInfo("version", v)
		}
	}

	return snap, nil
}

// modules walks the Safe's linked list of enabled modules to exhaustion.
//
// Paginating properly matters. A single getModulesPaginated call with a fixed page
// size silently truncates, and a monitor that reads the first page only will not
// notice a module appended past that boundary, which is exactly where someone
// hiding one would put it.
func (s *Safe) modules(ctx context.Context, block *big.Int) ([]common.Address, error) {
	const pageSize = 100
	const maxPages = 50 // refuse to spin forever on a malformed or hostile list

	var all []common.Address
	cursor := sentinelModules

	for page := 0; page < maxPages; page++ {
		out, err := s.client.Call(ctx, safeABI, s.address, block, "getModulesPaginated", cursor, big.NewInt(pageSize))
		if err != nil {
			// Safe versions before 1.3.0 have no module enumeration at all. Treat
			// that as "cannot observe" rather than "none enabled", because the two
			// are very different claims and only one of them is safe to make.
			return nil, fmt.Errorf("%w (safe may predate getModulesPaginated)", err)
		}
		batch, ok := out[0].([]common.Address)
		if !ok {
			return nil, fmt.Errorf("safe %s: unexpected type for modules page", s.name)
		}
		next, ok := out[1].(common.Address)
		if !ok {
			return nil, fmt.Errorf("safe %s: unexpected type for modules cursor", s.name)
		}

		all = append(all, batch...)

		if next == sentinelModules || next == (common.Address{}) || len(batch) == 0 {
			return all, nil
		}
		cursor = next
	}
	return nil, fmt.Errorf("safe %s: module list did not terminate after %d pages", s.name, maxPages)
}

// joinAddresses renders an address set order-independently, so that a Safe
// reordering its owner list internally does not read as a membership change.
func joinAddresses(addrs []common.Address) string {
	if len(addrs) == 0 {
		return "(none)"
	}
	out := make([]string, len(addrs))
	for i, a := range addrs {
		out[i] = strings.ToLower(a.Hex())
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func addressFromSlot(h common.Hash) string {
	return strings.ToLower(common.BytesToAddress(h.Bytes()).Hex())
}
