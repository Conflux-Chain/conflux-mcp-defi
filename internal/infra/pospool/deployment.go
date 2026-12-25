// Package pospool reads allowlisted eSpace pools and their public rate sources.
package pospool

import (
	"context"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

const (
	Standard = "standard"
	Liquid   = "liquid"

	abcPool     = "0xb6eb7aa86f3886b6edc0fc1c826221b1fb26e437"
	phxV2Pool   = "0xa11ad495c3bf53c19368313a894ba49bc26e7f92"
	nucleonPool = "0x808f81acc4618a05c8253a7b41240468c08cd64c"
	shuiPool    = "0x1858a8d367e69cd9e23d0da4169885a47f05f1be"
	test5Pool   = "0x102e78b92be30e94203adf676f50563cbe3a5525"
	test6Pool   = "0x1e91e86c7f48ddab885d0f21b2f83965a549e233"
)

var multicall = common.HexToAddress("0xeff0078910f638cd81996cc117bccd3edf2b072f")

type Pool struct {
	Address, ReceiptToken common.Address
	Name, Type, Symbol    string
	Decimals              uint8
	Unit                  *big.Int
}

type Client struct{ source rpc.Caller }

func NewClient(source rpc.Caller) *Client { return &Client{source: source} }

func cfx(n int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(n), big.NewInt(1_000_000_000_000_000_000))
}

// Pools returns fresh values, including the mutable big integers. Deployment
// references and the per-network unit simulations are recorded in 007/design.md.
func Pools(chainID int) ([]Pool, error) {
	standard := func(name, addr string) Pool {
		return Pool{Name: name, Address: common.HexToAddress(addr), Type: Standard, Unit: cfx(1000)}
	}
	liquid := func(name, addr, symbol, token string) Pool {
		return Pool{Name: name, Address: common.HexToAddress(addr), Type: Liquid, Symbol: symbol, ReceiptToken: common.HexToAddress(token), Decimals: 18}
	}
	var pools []Pool
	switch chainID {
	case 1030:
		pools = []Pool{
			standard("PHX V1", "0x3cbc6F7D406fe9701573FE6DdF28f4F17b5d46A3"),
			standard("ABC", abcPool),
			liquid("PHX V2", phxV2Pool, "cCFX", phxV2Pool),
			liquid("Nucleon", nucleonPool, "xCFX", "0x889138644274a7dc602f25a7e7d53ff40e6d0091"),
			liquid("SHUI", shuiPool, "sCFX", shuiPool),
		}
	case 71:
		pools = []Pool{
			standard("e-test5", test5Pool),
			standard("e-test6", test6Pool),
		}
	default:
		return nil, errors.New("unsupported chainId")
	}
	if err := validatePools(pools); err != nil {
		return nil, err
	}
	return pools, nil
}

func validatePools(pools []Pool) error {
	seen := make(map[common.Address]bool)
	for _, p := range pools {
		if p.Address == (common.Address{}) || seen[p.Address] {
			return errors.New("invalid or duplicate PoS pool")
		}
		seen[p.Address] = true
	}
	return nil
}

func (c *Client) checkChain(ctx context.Context, chainID int) error {
	var actual hexutil.Uint64
	if c == nil || c.source == nil || (chainID != 1030 && chainID != 71) || c.source.Call(ctx, chainID, "eth_chainId", &actual) != nil || uint64(actual) != uint64(chainID) {
		return errors.New("cannot verify eSpace network")
	}
	return nil
}

func (c *Client) Verify(ctx context.Context, chainID int, b rpc.Block, pools []Pool) error {
	if err := c.checkChain(ctx, chainID); err != nil {
		return err
	}
	targets := []common.Address{multicall}
	for _, p := range pools {
		targets = append(targets, p.Address)
	}
	for _, target := range targets {
		var code hexutil.Bytes
		if b.Hash == (common.Hash{}) || c.source.Call(ctx, chainID, "eth_getCode", &code, target.Hex(), ethrpc.BlockNumberOrHashWithHash(b.Hash, true)) != nil || len(code) == 0 {
			return errors.New("cannot verify PoS pool or Multicall3 deployment")
		}
	}
	return nil
}
