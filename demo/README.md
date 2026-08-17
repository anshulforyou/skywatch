# Fixture vault

A Morpho Vault V2 on Base, deployed so skywatch has a target that can be made to misbehave on command.

## Why this exists

skywatch watches production vaults. Production vaults do not change their configuration because someone would like a demonstration, which leaves a gap: the monitor can produce a report, but it cannot be shown catching anything. Everything it claims about detection is taken on trust.

This fixture closes that. It is a real Vault V2 at a real address on Base, configured to the same timelock shape as the vaults skywatch actually watches, including the five selectors left at zero. Because it is ours, we can fire those selectors and watch what the monitor does.

It holds no meaningful money and is not intended to. The configuration is the artifact.

## The shape it reproduces

| Selector | Timelock |
|---|---|
| `setIsAllocator` | none |
| `setManagementFee` | none |
| `setPerformanceFee` | none |
| `setMaxRate` | none |
| `setSendAssetsGate` | none |
| `addAdapter` | 3 days |
| `increaseAbsoluteCap` | 3 days |
| `increaseRelativeCap` | 3 days |
| `removeAdapter` | 7 days |
| `abdicate` | 7 days |
| `setForceDeallocatePenalty` | 7 days |
| `increaseTimelock` | 7 days |

Owner, curator and sentinel are one address, matching the deployments being modelled. That is the configuration under test, not a recommendation about how a vault ought to be run.

The adapter points at USDC/cbBTC on Base, 86% LLTV, the deepest market on that chain. Caps are set at all three levels the adapter reports: adapter aggregate, collateral, and the individual market.

## Ordering, which is the part worth reading

Every timelocked action in `Deploy.s.sol` is submitted and executed in the same transaction. That only works because `timelock[selector]` is still zero during setup.

`increaseTimelock` is itself governed by `timelock[increaseTimelock]`, so it has to be raised last. Raise it early and every remaining step in the script waits seven days. The same applies to `decreaseTimelock`, which the vault deliberately keys off the timelock of the selector being weakened rather than its own, so a delay can never be shortened faster than it currently is.

## Running it

Prerequisites are Foundry, a burner wallet, and roughly 0.001 ETH on Base. The measured cost of a full deployment is 0.000134 ETH at 0.011 gwei, so the funding is mostly headroom.

Create an encrypted keystore rather than putting a key in the environment:

```
cast wallet import fixture-deployer --interactive
```

Dry run against a local fork first. This costs nothing and exercises the whole script:

```
anvil --fork-url https://mainnet.base.org &
# anvil prints ten funded accounts and their keys on startup; use the first one
forge script script/Deploy.s.sol:Deploy \
  --rpc-url http://127.0.0.1:8545 \
  --private-key <anvil account 0 key> \
  --broadcast
```

Then the real thing:

```
forge script script/Deploy.s.sol:Deploy \
  --rpc-url https://mainnet.base.org \
  --account fixture-deployer \
  --broadcast --verify
```

Optional environment: `ALLOCATOR` to grant the allocator role to something other than the deployer, and `SEED_USDC` to make a dead deposit. The seed is skipped when unset so the script still runs on a wallet holding nothing but gas. It is not decoration: a vault opened at zero supply lets the first depositor move the share price, and a small deposit that is never withdrawn closes that.

## The demonstration

Put the deployed address in `skywatch.fixture.yaml`, point `SKYWATCH_RPC_URL` at Base, and take a baseline:

```
skywatch -config demo/skywatch.fixture.yaml -once
```

Then grant an allocator with no warning at all:

```
VAULT=<address> forge script script/Drift.s.sol:Drift --sig "instant()" \
  --rpc-url https://mainnet.base.org --account fixture-deployer --broadcast
```

Run skywatch again and `vault-allocator-granted` fires at critical.

The contrast is the point. `queued()` performs the same submit-then-execute pattern against `increaseAbsoluteCap`, which carries a three day delay, so the action sits visible in `executableAt` and nothing has changed yet. `cancel()` runs the sentinel path and revokes it, which is the only way a pending action ever clears, because nothing expires on its own.

## What it actually establishes

That a zero-timelock selector is not invisible. The `Submit` event still fires. What does not exist is any interval between observing it and it having already taken effect, which is a narrower and more defensible claim than saying the change cannot be seen.

It also shows why the state snapshot and the event scanner are both required rather than one being a nicer version of the other. `executableAt` is keyed by full calldata with no enumeration, so the pending queue cannot be listed from state at any polling frequency. Cap identifiers are keccak hashes whose preimages appear only in event data, so caps read from state alone arrive unlabelled. Run `instant()` and the queue is empty at every block a poller could have looked at, yet the state diff still catches the result.
