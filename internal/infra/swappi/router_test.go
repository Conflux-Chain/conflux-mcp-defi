package swappi

import (
	"math/big"
	"slices"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func TestRouterSixMethods(t *testing.T) {
	d, _ := DeploymentFor(71)
	owner := common.HexToAddress("0xabc")
	for _, tc := range []struct {
		selector                     string
		nativeIn, nativeOut, exactIn bool
		amounts                      []int64
	}{
		{"0x7ff36ab5", true, false, true, []int64{456}},
		{"0xfb3bdb41", true, false, false, []int64{123}},
		{"0x18cbafe5", false, true, true, []int64{123, 456}},
		{"0x4a25d94a", false, true, false, []int64{123, 456}},
		{"0x38ed1739", false, false, true, []int64{123, 456}},
		{"0x8803dbee", false, false, false, []int64{123, 456}},
	} {
		t.Run(tc.selector, func(t *testing.T) {
			path := []common.Address{common.HexToAddress("0x1"), d.Candidates[1], d.Candidates[2], common.HexToAddress("0x2")}
			if tc.nativeIn {
				path[0] = d.WCFX
			}
			if tc.nativeOut {
				path[3] = d.WCFX
			}
			swap := RouterSwap{
				NativeIn: tc.nativeIn, NativeOut: tc.nativeOut, ExactIn: tc.exactIn,
				Fixed: big.NewInt(123), Limit: big.NewInt(456),
				Path: slices.Clone(path), Recipient: owner, Deadline: 1700001800,
			}
			data, err := swap.Encode()
			// Decode the canonical Router words independently of the encoder ABI.
			n := len(tc.amounts)
			if err != nil || len(data) != 4+32*(n+4+len(path)) || hexutil.Encode(data[:4]) != tc.selector {
				t.Fatalf("data=%x err=%v", data, err)
			}
			word := func(i int) *big.Int { return new(big.Int).SetBytes(data[4+32*i : 4+32*(i+1)]) }
			for i, v := range tc.amounts {
				if word(i).Cmp(big.NewInt(v)) != 0 {
					t.Errorf("amount %d = %v, want %d", i, word(i), v)
				}
			}
			if word(n).Cmp(big.NewInt(int64((n+3)*32))) != 0 || word(n+1).Cmp(owner.Big()) != 0 || word(n+2).Cmp(big.NewInt(1700001800)) != 0 || word(n+3).Cmp(big.NewInt(4)) != 0 {
				t.Fatalf("wrong path offset, recipient, deadline or path length: %x", data)
			}
			for i, token := range path {
				if word(n+4+i).Cmp(token.Big()) != 0 {
					t.Errorf("path[%d]=%x, want %s", i, word(n+4+i), token)
				}
			}
		})
	}
}

func TestRouterRejectsInvalidParameters(t *testing.T) {
	a, b := common.HexToAddress("0x1"), common.HexToAddress("0x2")
	for _, change := range []func(*RouterSwap){
		func(s *RouterSwap) { s.Fixed = nil },
		func(s *RouterSwap) { s.Limit = new(big.Int).Lsh(big.NewInt(1), 256) },
		func(s *RouterSwap) { s.NativeIn, s.NativeOut = true, true },
		func(s *RouterSwap) { s.Path = nil },
		func(s *RouterSwap) { s.Recipient = common.Address{} },
		func(s *RouterSwap) { s.Deadline = 0 },
	} {
		s := RouterSwap{Fixed: big.NewInt(2), Limit: big.NewInt(3), Path: []common.Address{a, b}, Recipient: a, Deadline: 1700001800}
		change(&s)
		if data, err := s.Encode(); err == nil || len(data) > 0 {
			t.Errorf("invalid swap %+v encoded as %x", s, data)
		}
	}
}
