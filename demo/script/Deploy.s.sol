// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {Script, console} from "forge-std/Script.sol";

import {BaseAddresses} from "../src/BaseAddresses.sol";
import {
    IERC20, IMorphoMarketV1AdapterV2Factory, IVaultV2, IVaultV2Factory, MarketParams
} from "../src/Interfaces.sol";

/// Deploys a Morpho Vault V2 on Base configured to the same shape as the
/// sky.money production vaults, so that skywatch has a target it is allowed to
/// perturb.
///
/// The point of the fixture is the timelock profile, not the money. Four
/// selectors get a real delay, three get a longer one, and five are left at
/// zero. Those five are the whole reason this exists: they are the ones that
/// execute in the same block they are proposed in, and the only way to show a
/// detector catching that is to have a vault you can actually fire them on.
///
/// Ordering note that is easy to get wrong. Every timelocked action here is
/// submitted and executed in the same transaction, which only works because
/// timelock[selector] is still zero during setup. increaseTimelock is itself
/// timelocked by timelock[increaseTimelock], so it has to be raised LAST. Raise
/// it early and every remaining step in this script waits seven days.
contract Deploy is Script {
    uint256 constant TIMELOCK_SHORT = 3 days;
    uint256 constant TIMELOCK_LONG = 7 days;

    // Mirrors the published allocation policy of the vault being modelled:
    // 20% aggregate to the adapter, 5% to any single market.
    uint256 constant CAP_REL_ADAPTER = 0.20e18;
    uint256 constant CAP_REL_COLLATERAL = 0.10e18;
    uint256 constant CAP_REL_MARKET = 0.05e18;

    uint256 constant CAP_ABS_ADAPTER = 100_000e6;
    uint256 constant CAP_ABS_COLLATERAL = 50_000e6;
    uint256 constant CAP_ABS_MARKET = 25_000e6;

    function run() external {
        require(block.chainid == BaseAddresses.CHAIN_ID, "wrong chain, expected Base 8453");

        address deployer = msg.sender;
        address allocator = vm.envOr("ALLOCATOR", deployer);
        uint256 seed = vm.envOr("SEED_USDC", uint256(0));

        console.log("deployer ", deployer);
        console.log("allocator", allocator);

        MarketParams memory market = BaseAddresses.usdcCbBtcMarket();

        vm.startBroadcast();

        // 1. Vault. The factory takes a temporary owner so the deployer can
        //    configure it before handing it over.
        IVaultV2 vault = IVaultV2(
            IVaultV2Factory(BaseAddresses.VAULT_V2_FACTORY).createVaultV2(
                deployer, BaseAddresses.USDC, keccak256("skywatch-fixture-v1")
            )
        );
        console.log("vault    ", address(vault));

        vault.setName("skywatch fixture USDC");
        vault.setSymbol("swfUSDC");

        // 2. Roles. The vault being modelled runs owner, curator and sentinel on
        //    one address, so the fixture does too. That is the configuration
        //    under test, not a recommendation.
        vault.setCurator(deployer);
        vault.setIsSentinel(deployer, true);

        // 3. Adapter. One adapter per parent vault, bound at construction to
        //    Morpho and the adaptive curve IRM, which is why the market chosen
        //    above has to use that exact IRM.
        IMorphoMarketV1AdapterV2Factory adapterFactory =
            IMorphoMarketV1AdapterV2Factory(BaseAddresses.MARKET_V1_ADAPTER_V2_FACTORY);
        require(adapterFactory.morpho() == BaseAddresses.MORPHO, "adapter factory: unexpected morpho");
        require(adapterFactory.adaptiveCurveIrm() == market.irm, "adapter factory: IRM mismatch with market");

        address adapter = adapterFactory.createMorphoMarketV1AdapterV2(address(vault));
        console.log("adapter  ", adapter);

        _submitAndExecute(vault, abi.encodeCall(IVaultV2.addAdapter, (adapter)));

        // 4. Caps, at all three levels the adapter reports. Note these take the
        //    idData preimage, not the hash. The contract hashes it internally
        //    and stores only the hash, which is why a monitor reading state
        //    alone gets a set of unlabelled 32-byte keys and has to recover the
        //    labels from event data.
        bytes memory idAdapter = abi.encode("this", adapter);
        bytes memory idCollateral = abi.encode("collateralToken", market.collateralToken);
        bytes memory idMarket = abi.encode("this/marketParams", adapter, market);

        _setCaps(vault, idAdapter, CAP_ABS_ADAPTER, CAP_REL_ADAPTER);
        _setCaps(vault, idCollateral, CAP_ABS_COLLATERAL, CAP_REL_COLLATERAL);
        _setCaps(vault, idMarket, CAP_ABS_MARKET, CAP_REL_MARKET);

        // 5. Allocator. Left at a zero timelock deliberately: this is the
        //    selector the drift demo fires.
        _submitAndExecute(vault, abi.encodeCall(IVaultV2.setIsAllocator, (allocator, true)));

        // 6. Optional dead deposit. Not decoration: a vault opened with zero
        //    supply lets the first depositor move the share price, so seeding a
        //    small amount that is never withdrawn closes that. Skipped when
        //    SEED_USDC is unset so the script still runs on an unfunded wallet.
        if (seed > 0) {
            IERC20(BaseAddresses.USDC).approve(address(vault), seed);
            vault.deposit(seed, address(0xdead));
            console.log("seeded   ", seed);
        }

        // 7. Timelocks, last. Everything above relied on these being zero.
        _submitAndExecute(vault, abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.addAdapter.selector, TIMELOCK_SHORT)));
        _submitAndExecute(
            vault, abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.increaseAbsoluteCap.selector, TIMELOCK_SHORT))
        );
        _submitAndExecute(
            vault, abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.increaseRelativeCap.selector, TIMELOCK_SHORT))
        );

        _submitAndExecute(vault, abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.removeAdapter.selector, TIMELOCK_LONG)));
        _submitAndExecute(vault, abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.abdicate.selector, TIMELOCK_LONG)));
        _submitAndExecute(
            vault,
            abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.setForceDeallocatePenalty.selector, TIMELOCK_LONG))
        );

        // And this one absolutely last, because it governs all the others.
        _submitAndExecute(
            vault, abi.encodeCall(IVaultV2.increaseTimelock, (IVaultV2.increaseTimelock.selector, TIMELOCK_LONG))
        );

        vm.stopBroadcast();

        _report(vault, adapter);
    }

    /// Submits and executes in one transaction. Only valid while the selector's
    /// timelock is zero, which during setup it is. This is also exactly the
    /// shape of the drift demo, and it is worth noticing that the two are
    /// indistinguishable on chain: a legitimate setup step and an unannounced
    /// config change are the same two calls in the same block.
    function _submitAndExecute(IVaultV2 vault, bytes memory call) internal {
        bytes[] memory batch = new bytes[](2);
        batch[0] = abi.encodeCall(IVaultV2.submit, (call));
        batch[1] = call;
        vault.multicall(batch);
    }

    function _setCaps(IVaultV2 vault, bytes memory idData, uint256 abs, uint256 rel) internal {
        _submitAndExecute(vault, abi.encodeCall(IVaultV2.increaseAbsoluteCap, (idData, abs)));
        _submitAndExecute(vault, abi.encodeCall(IVaultV2.increaseRelativeCap, (idData, rel)));
    }

    function _report(IVaultV2 vault, address adapter) internal view {
        console.log("");
        console.log("--- timelock profile ---");
        _line(vault, "setIsAllocator          ", IVaultV2.setIsAllocator.selector);
        _line(vault, "setManagementFee        ", IVaultV2.setManagementFee.selector);
        _line(vault, "setPerformanceFee       ", IVaultV2.setPerformanceFee.selector);
        _line(vault, "setMaxRate              ", IVaultV2.setMaxRate.selector);
        _line(vault, "setSendAssetsGate       ", IVaultV2.setSendAssetsGate.selector);
        _line(vault, "addAdapter              ", IVaultV2.addAdapter.selector);
        _line(vault, "increaseAbsoluteCap     ", IVaultV2.increaseAbsoluteCap.selector);
        _line(vault, "increaseRelativeCap     ", IVaultV2.increaseRelativeCap.selector);
        _line(vault, "removeAdapter           ", IVaultV2.removeAdapter.selector);
        _line(vault, "abdicate                ", IVaultV2.abdicate.selector);
        _line(vault, "setForceDeallocatePenalty", IVaultV2.setForceDeallocatePenalty.selector);
        _line(vault, "increaseTimelock        ", IVaultV2.increaseTimelock.selector);
        console.log("");
        console.log("adapters ", vault.adaptersLength());
        console.log("adapter0 ", vault.adapters(0));
        console.log("adapterOk", adapter == vault.adapters(0));
    }

    function _line(IVaultV2 vault, string memory name, bytes4 sel) internal view {
        console.log(name, vault.timelock(sel));
    }
}
