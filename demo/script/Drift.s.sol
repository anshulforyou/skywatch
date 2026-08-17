// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Script, console} from "forge-std/Script.sol";

import {IVaultV2} from "../src/Interfaces.sol";

/// Two ways to change a Vault V2, run against the fixture so a monitor can be
/// pointed at the result.
///
///   forge script script/Drift.s.sol --sig "instant()"  ...   zero warning
///   forge script script/Drift.s.sol --sig "queued()"   ...   three days warning
///   forge script script/Drift.s.sol --sig "cancel()"   ...   sentinel revokes
///
/// The contrast is the whole demo. instant() and queued() are the same pattern,
/// submit then execute, and the only thing separating them is whether
/// timelock[selector] happens to be zero. On this vault five selectors are, so
/// for those the submit and the execution land in one transaction and the
/// pending queue is empty at every block a poller could possibly observe.
///
/// That is a narrower claim than "you cannot see it". The Submit event still
/// fires. What does not exist is any window between seeing it and it having
/// already happened.
contract Drift is Script {
    function _vault() internal view returns (IVaultV2) {
        return IVaultV2(vm.envAddress("VAULT"));
    }

    /// setIsAllocator has a zero timelock, so this grants an address control
    /// over the vault's allocation in a single atomic transaction.
    function instant() external {
        IVaultV2 vault = _vault();
        address target = vm.envOr("TARGET", address(0xA11CE));

        require(vault.timelock(IVaultV2.setIsAllocator.selector) == 0, "setIsAllocator is timelocked here, use queued()");

        bytes memory call = abi.encodeCall(IVaultV2.setIsAllocator, (target, true));

        console.log("block           ", block.number);
        console.log("isAllocator pre ", vault.isAllocator(target));

        vm.startBroadcast();
        bytes[] memory batch = new bytes[](2);
        batch[0] = abi.encodeCall(IVaultV2.submit, (call));
        batch[1] = call;
        vault.multicall(batch);
        vm.stopBroadcast();

        console.log("isAllocator post", vault.isAllocator(target));
        console.log("pending queue   ", vault.executableAt(call));
        console.log("");
        console.log("Proposed and executed in one transaction. executableAt is back to");
        console.log("zero, so nothing polling the queue would ever have seen it pending.");
    }

    /// increaseAbsoluteCap carries a three day timelock, so this only queues.
    /// The action sits in executableAt until someone executes it, and anyone
    /// can, including a party who was not the curator.
    function queued() external {
        IVaultV2 vault = _vault();
        address adapter = vault.adapters(0);
        bytes memory idData = abi.encode("this", adapter);

        bytes memory call = abi.encodeCall(IVaultV2.increaseAbsoluteCap, (idData, 500_000e6));

        vm.startBroadcast();
        vault.submit(call);
        vm.stopBroadcast();

        uint256 at = vault.executableAt(call);
        console.log("queued until    ", at);
        console.log("seconds of warning", at - block.timestamp);
        console.log("");
        console.log("Nothing has changed yet. This is what a monitor is supposed to catch,");
        console.log("and there is no on-chain expiry, so it stays executable until revoked.");
    }

    /// The sentinel path. Revoking is the only thing that clears a pending
    /// action, since nothing expires on its own.
    function cancel() external {
        IVaultV2 vault = _vault();
        address adapter = vault.adapters(0);
        bytes memory call = abi.encodeCall(IVaultV2.increaseAbsoluteCap, (abi.encode("this", adapter), 500_000e6));

        require(vault.executableAt(call) != 0, "nothing pending");

        vm.startBroadcast();
        vault.revoke(call);
        vm.stopBroadcast();

        console.log("revoked, executableAt now", vault.executableAt(call));
    }
}
