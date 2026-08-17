// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

/// Minimal interfaces for the pieces of Morpho this fixture touches. Declared
/// locally rather than pulled in as submodules: the fixture only needs call
/// shapes, and vendoring the whole of morpho-blue to get five structs would be
/// a worse trade than typing them out.

struct MarketParams {
    address loanToken;
    address collateralToken;
    address oracle;
    address irm;
    uint256 lltv;
}

interface IERC20 {
    function balanceOf(address) external view returns (uint256);
    function approve(address, uint256) external returns (bool);
    function decimals() external view returns (uint8);
}

interface IVaultV2Factory {
    function createVaultV2(address owner, address asset, bytes32 salt) external returns (address);
}

interface IMorphoMarketV1AdapterV2Factory {
    function createMorphoMarketV1AdapterV2(address parentVault) external returns (address);
    function morpho() external view returns (address);
    function adaptiveCurveIrm() external view returns (address);
}

interface IMorphoMarketV1AdapterV2 {
    function ids(MarketParams memory marketParams) external view returns (bytes32[] memory);
    function adapterId() external view returns (bytes32);
}

interface IVaultV2 {
    // reads
    function owner() external view returns (address);
    function curator() external view returns (address);
    function asset() external view returns (address);
    function isSentinel(address) external view returns (bool);
    function isAllocator(address) external view returns (bool);
    function adaptersLength() external view returns (uint256);
    function adapters(uint256) external view returns (address);
    function absoluteCap(bytes32) external view returns (uint256);
    function relativeCap(bytes32) external view returns (uint256);
    function timelock(bytes4) external view returns (uint256);
    function abdicated(bytes4) external view returns (bool);
    function executableAt(bytes memory) external view returns (uint256);
    function totalAssets() external view returns (uint256);

    // owner-gated, no timelock
    function setOwner(address) external;
    function setCurator(address) external;
    function setIsSentinel(address, bool) external;
    function setName(string memory) external;
    function setSymbol(string memory) external;

    // the timelock machine
    function submit(bytes memory data) external;
    function revoke(bytes memory data) external;
    /// @dev Returns nothing. Declaring a return value here makes every call
    /// revert with empty data while the transaction itself succeeded, which is
    /// a genuinely confusing failure to debug.
    function multicall(bytes[] memory data) external;

    // curator-gated, all routed through submit()
    function setIsAllocator(address account, bool newIsAllocator) external;
    function addAdapter(address account) external;
    function removeAdapter(address account) external;
    function increaseAbsoluteCap(bytes memory idData, uint256 newAbsoluteCap) external;
    function increaseRelativeCap(bytes memory idData, uint256 newRelativeCap) external;
    function increaseTimelock(bytes4 selector, uint256 newDuration) external;
    function abdicate(bytes4 selector) external;
    function setPerformanceFee(uint256) external;
    function setManagementFee(uint256) external;
    function setMaxRate(uint256) external;
    function setSendAssetsGate(address) external;
    function setForceDeallocatePenalty(address adapter, uint256 penalty) external;
    function setAdapterRegistry(address) external;

    // allocator-gated
    function setLiquidityAdapterAndData(address newLiquidityAdapter, bytes memory newLiquidityData) external;

    // 4626
    function deposit(uint256 assets, address receiver) external returns (uint256);
}
