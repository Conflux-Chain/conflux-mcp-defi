package wallfreex

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestFullInput(t *testing.T) {
	x, lo, hi := big.NewInt(100), big.NewInt(99), big.NewInt(101)
	if !fullInput(x, x, nil) || !fullInput(x, lo, hi) || fullInput(x, lo, x) || fullInput(x, lo, nil) || fullInput(x, hi, nil) {
		t.Fatal("incorrect full-input verification")
	}
}

func TestWallFreeXLongAPIRoute(t *testing.T) {
	req := testRequest()
	a, b, c := common.HexToAddress("0x1"), common.HexToAddress("0x2"), common.HexToAddress("0x3")
	path := []common.Address{req.In, a, b, c, req.Out}
	var hops []Hop
	for i := 0; i < 4; i++ {
		hops = append(hops, Hop{path[i], path[i+1], common.BigToAddress(big.NewInt(int64(10 + i))), 500})
	}
	if !validParts(req, []Allocation{{hops, req.Fixed}}) {
		t.Fatal("rejected API route over three hops")
	}
	hops[1].In = b
	if validParts(req, []Allocation{{hops, req.Fixed}}) {
		t.Fatal("disconnected route")
	}
}
func TestWallFreeXRejectsCyclicSplit(t *testing.T) {
	// The Router can pay a second WCFX hop from CFX reserved for another leg.
	// Distinct pools alone do not rule out this cycle.
	req := testRequest()
	mid := common.HexToAddress("0xff")
	parts := []Allocation{
		{Fixed: big.NewInt(65), Hops: []Hop{
			{req.In, mid, common.HexToAddress("0x11"), 500},
			{mid, req.In, common.HexToAddress("0x12"), 3000},
			{req.In, req.Out, common.HexToAddress("0x13"), 500},
		}},
		{Fixed: big.NewInt(35), Hops: []Hop{{req.In, req.Out, common.HexToAddress("0x14"), 3000}}},
	}
	if validParts(req, parts) {
		t.Fatal("accepted cyclic split with distinct pools")
	}
	parts[0].Hops = parts[0].Hops[2:]
	if !validParts(req, parts) {
		t.Fatal("distinct paths may share endpoints")
	}
}
