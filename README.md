# skywatch

Configuration-drift monitor for Sky ecosystem contracts.

It reads on-chain state on a schedule, diffs it against the last observation, and reports every change against a trigger table that names the response someone has already agreed to. It ships pointed at the five [sky.money Morpho Vault V2](https://forum.skyeco.com/t/technical-scope-of-the-sky-money-morpho-vault-v2-deployments/27859) deployments and the Safe that allocates for the Flagship vault.

## Why it is built this way

**An alert without a named response is a notification, not a control.** The unit in `config.yaml` is not "condition to watch", it is condition, severity, and what the on-call person does about it. A rule at medium or above that names no response is rejected when the config loads, rather than discovered at 3am.

**State first, events second.** Events tell you what happened while you were listening. If the process was down, if a log was reorged out, or if a contract mutates state without emitting, the event stream is silently incomplete. Diffing consecutive state snapshots compares what *is*, so it survives an outage.

**State alone is not sufficient either, and on Vault V2 that is forced by the contract.** Two properties make it unavoidable:

- `executableAt` is `mapping(bytes => uint256)`, keyed by the *full calldata* of a proposed action. There is no index and no length. You can only ask "is this exact calldata pending?", which requires already knowing the calldata, and the only place it appears is the `Submit` event. A state-only monitor cannot see a queued cap increase or role change at all, no matter how often it polls.
- Caps are keyed by `bytes32 id = keccak256(idData)`. The preimage, which is what says *which* market a cap governs, is only ever emitted in event data. Read state alone and you have a set of unlabelled 32-byte keys.

So the event scanner is required for completeness rather than being an enhancement. It is the next thing to land; see [Status](#status).

**Not crying wolf is a feature, not a nicety.** A monitor that reports things which move by design teaches its audience to skim, and then it is worthless on the day it matters. Three mechanisms:

- Fields that legitimately move (balances, nonces, indices) are recorded as `info` and never diffed.
- Derived fields are suppressed where a more detailed field already covers them, so one change produces one alert. A signer change should not page twice because `owners` and `owner_count` both moved.
- Reads are pinned to a single block, and backed off from the tip by `confirmation_depth`, so a reorg cannot produce a change that later un-happens.

**Gaps in the trigger table are visible.** A change matching no rule surfaces as `(unclassified)` rather than being dropped, and `-coverage` lists every field being read that no rule covers. The table is meant to be exhaustive, and the tool will tell you when it is not.

## Running it

```sh
export SKYWATCH_RPC_URL="https://..."   # never put this in config.yaml, it carries your key

go build -o skywatch ./cmd/skywatch

./skywatch -config config.yaml -once       # one pass, then exit
./skywatch -config config.yaml -coverage   # what is read that no rule covers
./skywatch -config config.yaml             # run continuously
```

The first run establishes a baseline and stays quiet. Subsequent runs report drift.

Exit codes, so `-once` can gate a scheduled job without anything parsing the output:

| code | meaning |
|---|---|
| 0 | no actionable findings |
| 1 | skywatch could not do its job (config, RPC, unreadable target) |
| 2 | at least one finding at high or critical |

## What it watches

**Safe multisigs.** Signer set, threshold, enabled modules, guard, fallback handler, and the singleton in slot 0.

Threshold and owners are the obvious ones. The three that get forgotten: a **module** can move funds with no signatures at all, which is quieter than changing the threshold and just as total; a **guard** sits in the execution path of every transaction; and the **singleton** is the implementation the proxy delegates to, so if it changes, every other field you are reading is being interpreted by different code.

Module enumeration paginates to exhaustion rather than reading one page, because a fixed page size silently truncates and past that boundary is exactly where someone hiding a module would put it.

**Morpho Vault V2.** Owner, curator, sentinel and allocator roles; adapters and the adapter registry; the four gates; absolute and relative caps; per-selector timelock durations and abdication status; fees and recipients.

## One thing the live state shows

`timelock` and `abdicated` have to be read together to mean anything. A timelock of zero looks alarming alone, but if the selector is abdicated the function can never be called again and the zero is irrelevant.

On the five shipped vaults, **nine selectors sit at a zero timelock and four of those are abdicated**. Reporting all nine would be the textbook false positive. The real exposure is the remaining five, which skywatch derives into a single `instant_selectors` field:

```
setIsAllocator, setManagementFee, setMaxRate, setPerformanceFee, setSendAssetsGate
```

These execute with no warning window, so nothing that watches the pending queue will ever see them. Periodic observation is the only control that covers them, which makes that field the most load-bearing check in the table. It is identical across all five vaults, which suggests deployment intent rather than drift.

## Configuration

`config.yaml` holds both the targets and the trigger table. The RPC URL is deliberately not a config field, since provider URLs carry API keys and this file is meant to be committed.

`role_watch` on a vault target lists addresses whose allocator and sentinel status to check. It is required rather than optional because `isAllocator` and `isSentinel` are mappings with no enumeration: the chain cannot answer "who are the allocators?", only "is this address one?". Anything granted a role outside that list is invisible to a state read and is caught by the event scanner instead. This is a real limitation and it is stated rather than hidden.

A rule looks like this:

```yaml
- name: vault-allocator-granted
  match: "morpho_vault_v2/*/role.allocator[*]"
  when_to: "^true$"
  severity: critical
  why: >-
    setIsAllocator carries a zero timelock on these vaults. Every other
    privileged action gives three to seven days of warning; this one gives none.
  response: >-
    Confirm against the governance record immediately. If unexplained, treat as
    compromise and escalate without waiting for confirmation.
```

`match` is a wildcard over `<kind>/<target>/<field>` where `*` spans any characters including separators. First match wins, so a specific rule sits above a general one. `when_to` and `when_from` optionally constrain by value, which is what lets "threshold changed" and "threshold dropped to 1" carry different severities. `severity: suppress` drops a change entirely, and is used for derived fields.

## Rehearsing an alert

The response text is only worth something if it has been tried. To drill, edit a stored snapshot in `state/` so the live chain reads as an incident, then run `-once`. The tool will diff against your edited baseline and fire the real rule with the real response.

## Status

Working: state snapshotting and diffing for Safe and Morpho Vault V2, the trigger table, coverage reporting, text and JSONL output, persistence across restarts.

Next: the event scanner. `Submit` / `Revoke` / `Accept` to track the pending timelocked action queue, `IncreaseAbsoluteCap` and friends to recover cap id preimages so caps stop being unlabelled hashes, and reconciliation that alerts loudly when a state change arrives with no corresponding event, or an event arrives with no corresponding state change.

## Tests

```sh
go test ./...
```

Covers the diff engine (including that the first observation is silent and that `info` fields never produce changes) and the rules engine (wildcard matching, first-match-wins, suppression, unclassified surfacing, and that an actionable rule without a response is rejected at load time).
