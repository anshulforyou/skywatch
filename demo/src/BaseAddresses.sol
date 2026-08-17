// SPDX-License-Identifier: MIT
pragma solidity 0.8.28;

import {MarketParams} from "./Interfaces.sol";

/// Base mainnet (chain 8453). Every address here was read off chain at block
/// 50105846 and checked for non-empty code before being written down.
library BaseAddresses {
    uint256 internal constant CHAIN_ID = 8453;

    address internal constant VAULT_V2_FACTORY = 0x4501125508079A99ebBebCE205DeC9593C2b5857;
    address internal constant MARKET_V1_ADAPTER_V2_FACTORY = 0x9a1B378C43BA535cDB89934230F0D3890c51C0EB;
    address internal constant MORPHO = 0xBBBBBbbBBb9cC5e90e3b3Af64bdAF62C37EEFFCb;
    address internal constant ADAPTIVE_CURVE_IRM = 0x46415998764C29aB2a25CbeA6254146D50D22687;

    address internal constant USDC = 0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913;
    address internal constant CBBTC = 0xcbB7C0000aB88B473b1f5aFd9ef808440eed33Bf;

    /// USDC/cbBTC at 86% LLTV. Chosen because it is the deepest market on Base
    /// (~$1.47B supplied) and because cbBTC is one of the collaterals on the
    /// vault this fixture is modelled after.
    address internal constant USDC_CBBTC_ORACLE = 0x663BECd10daE6C4A3Dcd89F1d76c1174199639B9;
    uint256 internal constant USDC_CBBTC_LLTV = 860000000000000000;

    function usdcCbBtcMarket() internal pure returns (MarketParams memory) {
        return MarketParams({
            loanToken: USDC,
            collateralToken: CBBTC,
            oracle: USDC_CBBTC_ORACLE,
            irm: ADAPTIVE_CURVE_IRM,
            lltv: USDC_CBBTC_LLTV
        });
    }
}
