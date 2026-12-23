package pospool

import (
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
	"github.com/ethereum/go-ethereum/common"
	"testing"
)

func TestPoSSnapshot(t *testing.T) {
	pools, _ := Pools(71)
	for _, tc := range []struct {
		mode            ReadMode
		count, n, units int
	}{{Details, 2, 8, 1}, {Overview, 2, 5, 1}, {Details, 1, 4, 1}, {Overview, 1, 3, 0}} {
		src := &postest.RPC{Zero: tc.units == 0}
		s, err := NewClient(src).Snapshot(t.Context(), 71, common.HexToAddress("0x5"), pools[:tc.count], tc.mode)
		if err != nil || len(s.Rows) != tc.count || src.Calls != 1 || src.Items != tc.n || src.Simulations != tc.units {
			t.Fatal(tc, s, src, err)
		}
		if tc.mode == Overview && s.Wallet.Cmp(cfx(500)) != 0 {
			t.Fatal(s.Wallet)
		}
	}
}
func TestPoSRejectIncomplete(t *testing.T) {
	pools, _ := Pools(71)
	for _, mode := range []string{"reorg", "empty", "revert", "truncated", "invalid", "timeout", "unit"} {
		src := &postest.RPC{Fault: mode}
		s, err := NewClient(src).Snapshot(t.Context(), 71, common.HexToAddress("0x1"), pools, Overview)
		if err == nil || len(s.Rows) != 0 {
			t.Fatal(mode, s, err)
		}
	}
}
