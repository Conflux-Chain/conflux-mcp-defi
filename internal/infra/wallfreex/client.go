// Package wallfreex reads and verifies WallFreeX V3 routes on Conflux eSpace.
package wallfreex

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	ethrpc "github.com/ethereum/go-ethereum/rpc"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
)

type Deployment struct {
	Factory, Quoter, Router, Multicall3, WCFX common.Address
	Candidates                                []common.Address
}

// The two DEXes use the same wrapped native asset and read-only Multicall3.
func DeploymentFor(chainID int) (Deployment, error) {
	shared, err := swappi.DeploymentFor(chainID)
	if err != nil {
		return Deployment{}, err
	}
	d := Deployment{WCFX: shared.WCFX, Multicall3: shared.Multicall3, Candidates: shared.Candidates}
	switch chainID {
	case 1030:
		d.Factory = common.HexToAddress("0x50caddc77c6727bdd3c78b428c149bf110b4f595")
		d.Quoter = common.HexToAddress("0x8e52aa02245134becdf3e0405a40ae04e151ed5c")
		d.Router = common.HexToAddress("0x3b02e356d09e758e2711bc64cf33e48f3e1239b8")
	case 71:
		d.Factory = common.HexToAddress("0x3ca06df0da13841e03b6ee24d2ab62023de41b03")
		d.Quoter = common.HexToAddress("0xeb6b81abf107f25c765a71ca6ba0952be5d43fc4")
		d.Router = common.HexToAddress("0xddae0b2317505630854014ad0f9637d989073597")
	default:
		return Deployment{}, errors.New("unsupported chainId")
	}
	return d, nil
}

type Client struct {
	source   infrarpc.Caller
	http     *http.Client
	url      string
	verified sync.Map
}

func NewClient(source infrarpc.Caller, httpClient *http.Client, quoteURL string) *Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{source: source, http: httpClient, url: quoteURL}
}

func (c *Client) Ready(chainID int) bool {
	if c == nil {
		return false
	}
	_, ok := c.verified.Load(chainID)
	return ok
}

func (c *Client) Verify(ctx context.Context, chainID int) error {
	d, err := DeploymentFor(chainID)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c.verified.Delete(chainID)
	var id hexutil.Uint64
	if err := c.source.Call(ctx, chainID, "eth_chainId", &id); err != nil || uint64(id) != uint64(chainID) {
		return errors.New("cannot verify WallFreeX network")
	}
	block, err := infrarpc.LatestBlock(ctx, c.source, chainID)
	if err != nil {
		return err
	}
	for _, target := range []common.Address{d.Factory, d.Router, d.Quoter, d.Multicall3} {
		var code hexutil.Bytes
		if err := c.source.Call(ctx, chainID, "eth_getCode", &code, target.Hex(), ethrpc.BlockNumberOrHashWithHash(block.Hash, true)); err != nil || len(code) == 0 {
			return errors.New("cannot verify WallFreeX deployment")
		}
	}
	for _, target := range []common.Address{d.Router, d.Quoter} {
		// factory() and WETH9()
		for selector, want := range map[string]common.Address{"0xc45a0155": d.Factory, "0x4aa4a4fc": d.WCFX} {
			raw, err := infrarpc.CallAt(ctx, c.source, chainID, block.Hash, target, hexutil.MustDecode(selector))
			if err != nil || len(raw) != 32 || common.BytesToHash(raw) != common.BytesToHash(want[:]) {
				return errors.New("unexpected WallFreeX Factory or WCFX")
			}
		}
	}
	c.verified.Store(chainID, true)
	return nil
}
