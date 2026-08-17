// Package chain wraps the JSON-RPC client with the few primitives skywatch needs:
// pinned-block contract reads and raw storage reads.
//
// Every read in a single polling round is pinned to one block number. Without
// that, a snapshot can straddle a block boundary and produce a "change" that
// never existed at any single point in time, which is the classic way a monitor
// starts crying wolf.
package chain

import (
	"context"
	"fmt"
	"math/big"
	"strings"

	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
)

type Client struct {
	eth *ethclient.Client
}

func Dial(ctx context.Context, url string) (*Client, error) {
	c, err := ethclient.DialContext(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("dial %s: %w", redact(url), err)
	}
	return &Client{eth: c}, nil
}

func (c *Client) Close() { c.eth.Close() }

func (c *Client) BlockNumber(ctx context.Context) (uint64, error) {
	return c.eth.BlockNumber(ctx)
}

func (c *Client) ChainID(ctx context.Context) (*big.Int, error) {
	return c.eth.ChainID(ctx)
}

// Call performs an eth_call against `to` at `block` and returns the unpacked outputs.
func (c *Client) Call(ctx context.Context, a abi.ABI, to common.Address, block *big.Int, method string, args ...any) ([]any, error) {
	in, err := a.Pack(method, args...)
	if err != nil {
		return nil, fmt.Errorf("pack %s: %w", method, err)
	}
	out, err := c.eth.CallContract(ctx, ethereum.CallMsg{To: &to, Data: in}, block)
	if err != nil {
		return nil, fmt.Errorf("call %s on %s: %w", method, to.Hex(), err)
	}
	if len(out) == 0 {
		// An empty return from a view call means there is no contract at this
		// address, or it does not implement the method. Both are worth surfacing
		// rather than silently unpacking into zero values.
		return nil, fmt.Errorf("call %s on %s: empty return, wrong address or interface", method, to.Hex())
	}
	vals, err := a.Unpack(method, out)
	if err != nil {
		return nil, fmt.Errorf("unpack %s: %w", method, err)
	}
	return vals, nil
}

// StorageAt reads a raw storage slot. Safe keeps its singleton, fallback handler
// and guard in fixed slots rather than behind getters, so there is no way to read
// them other than this.
func (c *Client) StorageAt(ctx context.Context, addr common.Address, slot common.Hash, block *big.Int) (common.Hash, error) {
	b, err := c.eth.StorageAt(ctx, addr, slot, block)
	if err != nil {
		return common.Hash{}, fmt.Errorf("storage %s slot %s: %w", addr.Hex(), slot.Hex(), err)
	}
	return common.BytesToHash(b), nil
}

// CodeSize reports whether an address currently holds bytecode. A watched target
// with no code is either the wrong address or a contract that has selfdestructed,
// and either way the operator needs to know before the diff engine reports every
// field as missing.
func (c *Client) CodeSize(ctx context.Context, addr common.Address, block *big.Int) (int, error) {
	code, err := c.eth.CodeAt(ctx, addr, block)
	if err != nil {
		return 0, fmt.Errorf("code %s: %w", addr.Hex(), err)
	}
	return len(code), nil
}

func MustABI(name, jsonSpec string) abi.ABI {
	a, err := abi.JSON(strings.NewReader(jsonSpec))
	if err != nil {
		panic(fmt.Sprintf("skywatch: built-in %s ABI is invalid: %v", name, err))
	}
	return a
}

// redact strips the path of an RPC URL so provider API keys never reach a log line.
func redact(url string) string {
	if i := strings.Index(url, "://"); i >= 0 {
		rest := url[i+3:]
		if j := strings.Index(rest, "/"); j >= 0 {
			return url[:i+3] + rest[:j] + "/..."
		}
	}
	return url
}
