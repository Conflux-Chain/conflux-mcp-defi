package service

import (
	"errors"
	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	w "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/v3test"
	"github.com/ethereum/go-ethereum/common"
	"math/big"
	"strings"
	"testing"
)

func TestWallFreeXFallback(t *testing.T) {
	for _, tc := range []struct {
		fault string
		fee   uint32
	}{{"", 500}, {"partial", 3000}, {"first", 3000}, {"empty", 0}, {"batch", 0}, {"revert", 0}} {
		r := v3test.New(t, 71, common.HexToHash("0x5"), nil)
		r.Fault = tc.fault
		c := w.NewClient(r, nil, "")
		if err := c.Verify(t.Context(), 71); err != nil {
			t.Fatal(err)
		}
		req := w.Request{ChainID: 71, In: r.In, Out: r.Out, ExactIn: true, Fixed: big.NewInt(1000)}
		routes, warnings, err := quoteWallFreeX(t.Context(), c, req, infrarpc.Block{Hash: r.Hash}, nil, errors.New("rate limited"))
		if tc.fee == 0 {
			if err == nil || len(routes) != 0 || strings.Contains(err.Error(), "sensitive") {
				t.Fatal(tc, err)
			}
			continue
		}
		if err != nil || len(routes) != 1 || routes[0].Hops[0].Fee != tc.fee || len(warnings) != 1 || !strings.Contains(warnings[0].Message, "rate limited") {
			t.Fatal(tc, routes, warnings, err)
		}
	}
}
