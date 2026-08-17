package watch

import (
	"context"
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/ethereum/go-ethereum/common"

	"github.com/anshulforyou/skywatch/internal/chain"
)

// KindMorphoVaultV2 watches a Morpho Vault V2 for curation risk: who holds the
// privileged roles, which adapters are wired in, what the caps are, and how long
// the timelock on each privileged action actually is.
//
// Two properties of the contract shape this watcher, and both are worth knowing
// before claiming any monitor "covers" a Vault V2.
//
// 1. The pending-action queue cannot be enumerated from state.
//
//	executableAt is `mapping(bytes => uint256)`, keyed by the *full calldata* of
//	the proposed action. There is no index, no length, and no way to ask "what is
//	pending?". You can only ask "is this exact calldata pending?", which requires
//	already knowing the calldata. The only place that calldata appears is the
//	Submit event. So a state-only monitor cannot see a queued cap increase or a
//	queued role change at all, no matter how often it polls.
//
// 2. Cap identifiers are opaque without event data.
//
//	Caps are keyed by `bytes32 id = keccak256(idData)`. The preimage idData, which
//	is what tells you *which market or risk factor* the cap governs, is only ever
//	emitted in the IncreaseAbsoluteCap / IncreaseRelativeCap / Submit events. Read
//	state alone and you have a set of unlabelled 32-byte keys.
//
// Hence the event scanner is not an enhancement here, it is required for
// completeness, and this watcher is deliberately explicit about what it cannot see.
const KindMorphoVaultV2 = "morpho_vault_v2"

const vaultABIJSON = `[
 {"name":"owner","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"curator","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"isSentinel","type":"function","stateMutability":"view","inputs":[{"type":"address"}],"outputs":[{"type":"bool"}]},
 {"name":"isAllocator","type":"function","stateMutability":"view","inputs":[{"type":"address"}],"outputs":[{"type":"bool"}]},
 {"name":"adaptersLength","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"name":"adapters","type":"function","stateMutability":"view","inputs":[{"type":"uint256"}],"outputs":[{"type":"address"}]},
 {"name":"liquidityAdapter","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"adapterRegistry","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"receiveSharesGate","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"sendSharesGate","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"receiveAssetsGate","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"sendAssetsGate","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"performanceFee","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint96"}]},
 {"name":"managementFee","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint96"}]},
 {"name":"performanceFeeRecipient","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"managementFeeRecipient","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"maxRate","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint64"}]},
 {"name":"timelock","type":"function","stateMutability":"view","inputs":[{"type":"bytes4"}],"outputs":[{"type":"uint256"}]},
 {"name":"abdicated","type":"function","stateMutability":"view","inputs":[{"type":"bytes4"}],"outputs":[{"type":"bool"}]},
 {"name":"allocation","type":"function","stateMutability":"view","inputs":[{"type":"bytes32"}],"outputs":[{"type":"uint256"}]},
 {"name":"absoluteCap","type":"function","stateMutability":"view","inputs":[{"type":"bytes32"}],"outputs":[{"type":"uint256"}]},
 {"name":"relativeCap","type":"function","stateMutability":"view","inputs":[{"type":"bytes32"}],"outputs":[{"type":"uint256"}]},
 {"name":"executableAt","type":"function","stateMutability":"view","inputs":[{"type":"bytes"}],"outputs":[{"type":"uint256"}]},
 {"name":"totalAssets","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"name":"totalSupply","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint256"}]},
 {"name":"asset","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"address"}]},
 {"name":"name","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"string"}]},
 {"name":"symbol","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"string"}]},
 {"name":"decimals","type":"function","stateMutability":"view","inputs":[],"outputs":[{"type":"uint8"}]},

 {"name":"setIsAllocator","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"},{"type":"bool"}],"outputs":[]},
 {"name":"addAdapter","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"removeAdapter","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"increaseAbsoluteCap","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes"},{"type":"uint256"}],"outputs":[]},
 {"name":"increaseRelativeCap","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes"},{"type":"uint256"}],"outputs":[]},
 {"name":"decreaseAbsoluteCap","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes"},{"type":"uint256"}],"outputs":[]},
 {"name":"decreaseRelativeCap","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes"},{"type":"uint256"}],"outputs":[]},
 {"name":"increaseTimelock","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes4"},{"type":"uint256"}],"outputs":[]},
 {"name":"decreaseTimelock","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes4"},{"type":"uint256"}],"outputs":[]},
 {"name":"abdicate","type":"function","stateMutability":"nonpayable","inputs":[{"type":"bytes4"}],"outputs":[]},
 {"name":"setAdapterRegistry","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"setForceDeallocatePenalty","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"},{"type":"uint256"}],"outputs":[]},
 {"name":"setPerformanceFee","type":"function","stateMutability":"nonpayable","inputs":[{"type":"uint256"}],"outputs":[]},
 {"name":"setManagementFee","type":"function","stateMutability":"nonpayable","inputs":[{"type":"uint256"}],"outputs":[]},
 {"name":"setReceiveSharesGate","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"setSendSharesGate","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"setReceiveAssetsGate","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"setSendAssetsGate","type":"function","stateMutability":"nonpayable","inputs":[{"type":"address"}],"outputs":[]},
 {"name":"setMaxRate","type":"function","stateMutability":"nonpayable","inputs":[{"type":"uint256"}],"outputs":[]}
]`

var vaultABI = chain.MustABI("morpho_vault_v2", vaultABIJSON)

// TimelockedSelectors are the privileged curator actions whose timelock duration is
// itself worth watching. Shortening a timelock is a governance action that removes
// the warning window for every future use of that action, so it deserves an alert
// in its own right rather than only being noticed when the action later fires.
var TimelockedSelectors = []string{
	"setIsAllocator",
	"addAdapter",
	"removeAdapter",
	"increaseAbsoluteCap",
	"increaseRelativeCap",
	"increaseTimelock",
	"abdicate",
	"setAdapterRegistry",
	"setForceDeallocatePenalty",
	"setPerformanceFee",
	"setManagementFee",
	"setReceiveSharesGate",
	"setSendSharesGate",
	"setReceiveAssetsGate",
	"setSendAssetsGate",
	"setMaxRate",
}

// CapID is a cap key plus the human label for it, since the chain only stores the
// hash. Labels are supplied by config or recovered from event preimages.
type CapID struct {
	ID    string
	Label string
}

type MorphoVaultV2 struct {
	name    string
	address common.Address
	client  *chain.Client

	// roleWatch are addresses whose sentinel/allocator status is checked every
	// round. isAllocator and isSentinel are mappings, so there is nothing to
	// enumerate; you can only ask about addresses you already suspect.
	roleWatch []common.Address
	capIDs    []CapID
}

func NewMorphoVaultV2(client *chain.Client, name, address string, roleWatch []string, capIDs []CapID) (*MorphoVaultV2, error) {
	if !common.IsHexAddress(address) {
		return nil, fmt.Errorf("vault %q: %q is not a valid address", name, address)
	}
	v := &MorphoVaultV2{
		name:    name,
		address: common.HexToAddress(address),
		client:  client,
		capIDs:  capIDs,
	}
	for _, r := range roleWatch {
		if !common.IsHexAddress(r) {
			return nil, fmt.Errorf("vault %q: role_watch entry %q is not a valid address", name, r)
		}
		v.roleWatch = append(v.roleWatch, common.HexToAddress(r))
	}
	return v, nil
}

func (v *MorphoVaultV2) Target() string  { return v.name }
func (v *MorphoVaultV2) Kind() string    { return KindMorphoVaultV2 }
func (v *MorphoVaultV2) Address() string { return v.address.Hex() }

func (v *MorphoVaultV2) Snapshot(ctx context.Context, block *big.Int) (Snapshot, error) {
	snap := NewSnapshot(v.name, KindMorphoVaultV2, v.address.Hex(), block.Uint64())

	size, err := v.client.CodeSize(ctx, v.address, block)
	if err != nil {
		return snap, err
	}
	if size == 0 {
		return snap, fmt.Errorf("vault %s (%s): no contract code at this address", v.name, v.address.Hex())
	}

	// Roles and wiring. Every one of these is a field: none of them should move
	// without a governance action behind it.
	for field, method := range map[string]string{
		"owner":                     "owner",
		"curator":                   "curator",
		"liquidity_adapter":         "liquidityAdapter",
		"adapter_registry":          "adapterRegistry",
		"gate.receive_shares":       "receiveSharesGate",
		"gate.send_shares":          "sendSharesGate",
		"gate.receive_assets":       "receiveAssetsGate",
		"gate.send_assets":          "sendAssetsGate",
		"fee.performance_recipient": "performanceFeeRecipient",
		"fee.management_recipient":  "managementFeeRecipient",
	} {
		out, err := v.client.Call(ctx, vaultABI, v.address, block, method)
		if err != nil {
			return snap, err
		}
		addr, ok := out[0].(common.Address)
		if !ok {
			return snap, fmt.Errorf("vault %s: unexpected type from %s", v.name, method)
		}
		snap.Set(field, strings.ToLower(addr.Hex()))
	}

	for field, method := range map[string]string{
		"fee.performance": "performanceFee",
		"fee.management":  "managementFee",
	} {
		out, err := v.client.Call(ctx, vaultABI, v.address, block, method)
		if err != nil {
			return snap, err
		}
		n, ok := out[0].(*big.Int)
		if !ok {
			return snap, fmt.Errorf("vault %s: unexpected type from %s", v.name, method)
		}
		snap.Set(field, n.String())
	}

	if out, err := v.client.Call(ctx, vaultABI, v.address, block, "maxRate"); err == nil {
		if n, ok := out[0].(uint64); ok {
			snap.Set("max_rate", fmt.Sprint(n))
		}
	} else {
		return snap, err
	}

	adapters, err := v.adapters(ctx, block)
	if err != nil {
		return snap, err
	}
	snap.Set("adapter_count", fmt.Sprint(len(adapters)))
	snap.Set("adapters", joinAddresses(adapters))

	// Role membership for the addresses we were told to care about.
	for _, addr := range v.roleWatch {
		key := strings.ToLower(addr.Hex())
		for field, method := range map[string]string{
			"role.allocator[" + key + "]": "isAllocator",
			"role.sentinel[" + key + "]":  "isSentinel",
		} {
			out, err := v.client.Call(ctx, vaultABI, v.address, block, method, addr)
			if err != nil {
				return snap, err
			}
			b, ok := out[0].(bool)
			if !ok {
				return snap, fmt.Errorf("vault %s: unexpected type from %s", v.name, method)
			}
			snap.Set(field, fmt.Sprint(b))
		}
	}

	// Timelock durations and abdication status per privileged selector.
	//
	// These two mappings have to be read together to mean anything. A timelock of
	// zero looks alarming on its own, but if the selector has been abdicated the
	// function can never be called again and the zero is irrelevant. Reporting
	// those as risks would be exactly the kind of false positive that teaches an
	// on-call rotation to ignore the tool.
	//
	// What actually matters is the intersection: selectors that execute instantly
	// AND are still callable. Those have no warning window, which means no
	// timelock-based control covers them and periodic observation is the only
	// thing that will ever notice them firing.
	var zeroTimelock, abdicatedSel []string

	for _, name := range TimelockedSelectors {
		method, ok := vaultABI.Methods[name]
		if !ok {
			return snap, fmt.Errorf("vault %s: %q is not in the built-in ABI", v.name, name)
		}
		var sel [4]byte
		copy(sel[:], method.ID)

		out, err := v.client.Call(ctx, vaultABI, v.address, block, "timelock", sel)
		if err != nil {
			return snap, err
		}
		d, ok := out[0].(*big.Int)
		if !ok {
			return snap, fmt.Errorf("vault %s: unexpected type from timelock", v.name)
		}
		snap.Set("timelock["+name+"]", d.String())
		if d.Sign() == 0 {
			zeroTimelock = append(zeroTimelock, name)
		}

		out, err = v.client.Call(ctx, vaultABI, v.address, block, "abdicated", sel)
		if err != nil {
			return snap, err
		}
		ab, ok := out[0].(bool)
		if !ok {
			return snap, fmt.Errorf("vault %s: unexpected type from abdicated", v.name)
		}
		snap.Set("abdicated["+name+"]", fmt.Sprint(ab))
		if ab {
			abdicatedSel = append(abdicatedSel, name)
		}
	}

	snap.Set("instant_selectors", joinExcept(zeroTimelock, abdicatedSel))

	// Caps for the ids we know about. Absolute and relative caps are config and
	// belong in Fields. Current allocation against them moves with ordinary
	// deposits and withdrawals, so it goes in Info and is never diffed.
	for _, cap := range v.capIDs {
		id := common.HexToHash(cap.ID)
		label := cap.Label
		if label == "" {
			label = cap.ID
		}
		for field, method := range map[string]string{
			"cap.absolute[" + label + "]": "absoluteCap",
			"cap.relative[" + label + "]": "relativeCap",
		} {
			out, err := v.client.Call(ctx, vaultABI, v.address, block, method, id)
			if err != nil {
				return snap, err
			}
			n, ok := out[0].(*big.Int)
			if !ok {
				return snap, fmt.Errorf("vault %s: unexpected type from %s", v.name, method)
			}
			snap.Set(field, n.String())
		}
		if out, err := v.client.Call(ctx, vaultABI, v.address, block, "allocation", id); err == nil {
			if n, ok := out[0].(*big.Int); ok {
				snap.SetInfo("allocation["+label+"]", n.String())
			}
		}
	}

	// Identity and size, recorded for context only.
	for field, method := range map[string]string{
		"name":         "name",
		"symbol":       "symbol",
		"total_assets": "totalAssets",
		"total_supply": "totalSupply",
	} {
		out, err := v.client.Call(ctx, vaultABI, v.address, block, method)
		if err != nil {
			continue
		}
		snap.SetInfo(field, fmt.Sprint(out[0]))
	}
	// The underlying asset is not context, it is identity. A vault whose asset
	// changed is not the same vault.
	if out, err := v.client.Call(ctx, vaultABI, v.address, block, "asset"); err == nil {
		if a, ok := out[0].(common.Address); ok {
			snap.Set("asset", strings.ToLower(a.Hex()))
		}
	}

	return snap, nil
}

func (v *MorphoVaultV2) adapters(ctx context.Context, block *big.Int) ([]common.Address, error) {
	out, err := v.client.Call(ctx, vaultABI, v.address, block, "adaptersLength")
	if err != nil {
		return nil, err
	}
	n, ok := out[0].(*big.Int)
	if !ok {
		return nil, fmt.Errorf("vault %s: unexpected type from adaptersLength", v.name)
	}
	count := int(n.Int64())
	if count < 0 || count > 512 {
		return nil, fmt.Errorf("vault %s: implausible adapter count %d", v.name, count)
	}

	all := make([]common.Address, 0, count)
	for i := 0; i < count; i++ {
		out, err := v.client.Call(ctx, vaultABI, v.address, block, "adapters", big.NewInt(int64(i)))
		if err != nil {
			return nil, err
		}
		a, ok := out[0].(common.Address)
		if !ok {
			return nil, fmt.Errorf("vault %s: unexpected type from adapters(%d)", v.name, i)
		}
		all = append(all, a)
	}
	return all, nil
}

// joinExcept renders the members of `all` that are not in `except`, sorted, as a
// single comparable field value. Used to derive the set of selectors that execute
// with no warning window and are still live.
func joinExcept(all, except []string) string {
	skip := make(map[string]struct{}, len(except))
	for _, e := range except {
		skip[e] = struct{}{}
	}
	out := make([]string, 0, len(all))
	for _, a := range all {
		if _, ok := skip[a]; !ok {
			out = append(out, a)
		}
	}
	if len(out) == 0 {
		return "(none)"
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// SortedCapLabels is a helper for rendering, kept here so config and reporting
// agree on ordering.
func SortedCapLabels(ids []CapID) []string {
	out := make([]string, 0, len(ids))
	for _, c := range ids {
		if c.Label != "" {
			out = append(out, c.Label)
		} else {
			out = append(out, c.ID)
		}
	}
	sort.Strings(out)
	return out
}
