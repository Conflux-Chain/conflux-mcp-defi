package wallfreex_test

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	w "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/v3test"
)

func TestWallFreeXPoolVerification(t *testing.T) {
	hash := common.HexToHash("0x5")
	r := v3test.New(t, 71, hash, nil)
	c := w.NewClient(r, nil, "")
	if err := c.Verify(t.Context(), 71); err != nil {
		t.Fatal(err)
	}
	block := infrarpc.Block{Hash: hash}
	paths, err := c.Discover(t.Context(), 71, block, [][]common.Address{{r.In, r.Out}, {r.In, r.D.Candidates[1], r.Out}})
	if err != nil || len(paths) != 2 || r.Batches != 1 {
		t.Fatal(paths, err, r.Batches)
	}
	req := w.Request{ChainID: 71, In: r.In, Out: r.Out, ExactIn: true, Fixed: big.NewInt(1000)}
	parts := []w.Allocation{{Hops: paths[0], Fixed: big.NewInt(650)}, {Hops: paths[1], Fixed: big.NewInt(350)}}
	for _, exactIn := range []bool{true, false} {
		req.ExactIn = exactIn
		routes, err := c.QuoteAt(t.Context(), req, block, parts)
		if err != nil || len(routes) != 2 || routes[0].SqrtPricesX96[0].BitLen() != 97 {
			t.Fatal(routes, err)
		}
		if exactIn && (routes[0].AmountOut.Int64() != 649 || routes[1].AmountOut.Int64() != 348) || !exactIn && (routes[0].AmountIn.Int64() != 651 || routes[1].AmountIn.Int64() != 352) {
			t.Fatal(routes)
		}
	}
	parts[0].Hops[0].Pool = common.HexToAddress("0x1234")
	if _, err := c.QuoteAt(t.Context(), req, block, parts); err == nil {
		t.Fatal("trusted wrong pool")
	}
}
