// Package swappi reads Swappi deployments on Conflux eSpace.
package swappi

import (
	"context"
	"errors"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type Deployment struct {
	Router, Factory, Multicall3, WCFX common.Address
	Candidates                        []common.Address
}

// DeploymentFor returns an independent copy of the chain's fixed routing configuration.
func DeploymentFor(chainID int) (Deployment, error) {
	d := Deployment{Multicall3: common.HexToAddress("0xeff0078910f638cd81996cc117bccd3edf2b072f")}
	switch chainID {
	case 1030:
		d.Router = common.HexToAddress("0xe37b52296b0baa91412cd0cd97975b0805037b84")
		d.Factory = common.HexToAddress("0xe2a6f7c0ce4d5d300f97aa7e125455f5cd3342f5")
		d.WCFX = common.HexToAddress("0x14b2d3bc65e74dae1030eafd8ac30c533c976a9b")
		d.Candidates = []common.Address{
			d.WCFX,
			common.HexToAddress("0x1f545487c62e5acfea45dcadd9c627361d1616d8"), // WBTC
			common.HexToAddress("0xa47f43de2f9623acb395ca4905746496d2014d57"), // ETH
			common.HexToAddress("0xfe97e85d13abd9c1c33384e796f10b73905637ce"), // USDT
			common.HexToAddress("0x6963efed0ab40f6c3d7bda44a05dcf1437c44372"), // USDC
			common.HexToAddress("0x70bfd7f7eadf9b9827541272589a6b2bb760ae2e"), // AxCNH
			common.HexToAddress("0xaf37e8b6c9ed7f6318979f56fc287d76c30847ff"), // USDT0
		}
	case 71:
		d.Router = common.HexToAddress("0x4f2c7ccd7b8d7a05bae594697b31e493d3be4535")
		d.Factory = common.HexToAddress("0x36b83e0d41d1dd9c73a006f0c1cbc1f096e69e34")
		d.WCFX = common.HexToAddress("0x2ed3dddae5b2f321af0806181fbfa6d049be47d8")
		d.Candidates = []common.Address{
			d.WCFX,
			common.HexToAddress("0x54593e02c39aeff52b166bd036797d2b1478de8d"), // Faucet BTC
			common.HexToAddress("0xcd71270f82f319e0498ff98af8269c3f0d547c65"), // Faucet ETH
			common.HexToAddress("0x7d682e65efc5c13bf4e394b8f376c48e6bae0355"), // Faucet USDT
		}
	default:
		return Deployment{}, errors.New("unsupported chainId")
	}
	return d, nil
}

type Client struct {
	source   infrarpc.Caller
	mu       sync.RWMutex
	verified map[int]bool
	cache    map[poolKey]common.Address
}

func NewClient(source infrarpc.Caller) *Client {
	return &Client{source: source, verified: make(map[int]bool), cache: make(map[poolKey]common.Address)}
}

func (c *Client) ready(chainID int) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.verified[chainID]
}

func (c *Client) call(ctx context.Context, chainID int, target common.Address, data []byte, hash common.Hash) ([]byte, error) {
	var raw hexutil.Bytes
	msg := map[string]string{"to": target.Hex(), "data": hexutil.Encode(data)}
	if err := c.source.Call(ctx, chainID, "eth_call", &raw, msg, ethrpc.BlockNumberOrHashWithHash(hash, true)); err != nil {
		return nil, errors.New("cannot read Swappi contract at canonical block")
	}
	return raw, nil
}

type header struct {
	Number    *hexutil.Uint64
	Hash      common.Hash
	Timestamp *hexutil.Uint64
}

func (c *Client) latest(ctx context.Context, chainID int) (header, error) {
	var h header
	if err := c.source.Call(ctx, chainID, "eth_getBlockByNumber", &h, "latest", false); err != nil || h.Hash == (common.Hash{}) || h.Number == nil || h.Timestamp == nil {
		return header{}, errors.New("cannot read latest Swappi block")
	}
	return h, nil
}

// A failed deployment check leaves the chain disabled until a later refresh succeeds.
func (c *Client) verify(ctx context.Context, chainID int, d Deployment) (header, error) {
	var network hexutil.Uint64
	if err := c.source.Call(ctx, chainID, "eth_chainId", &network); err != nil || uint64(network) != uint64(chainID) {
		return header{}, errors.New("cannot verify Swappi network")
	}
	h, err := c.latest(ctx, chainID)
	if err != nil {
		return header{}, err
	}
	var code hexutil.Bytes
	if err := c.source.Call(ctx, chainID, "eth_getCode", &code, d.Multicall3.Hex(), ethrpc.BlockNumberOrHashWithHash(h.Hash, true)); err != nil || len(code) == 0 {
		return header{}, errors.New("cannot verify Multicall3 deployment")
	}
	for _, check := range []struct {
		method string
		want   common.Address
	}{{"factory", d.Factory}, {"WETH", d.WCFX}} {
		raw, err := c.call(ctx, chainID, d.Router, viewABI.Methods[check.method].ID, h.Hash)
		if err != nil || len(raw) != 32 || common.BytesToHash(raw) != common.BytesToHash(check.want[:]) {
			return header{}, errors.New("cannot verify Swappi Router " + check.method)
		}
	}
	c.mu.Lock()
	c.verified[chainID] = true
	c.mu.Unlock()
	return h, nil
}
