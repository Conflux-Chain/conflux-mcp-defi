package pospool

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func TestPoolsByNetwork(t *testing.T) {
	for id, n := range map[int]int{1030: 5, 71: 2} {
		pools, err := Pools(id)
		if err != nil || len(pools) != n {
			t.Fatal(id, pools, err)
		}
		standard := 0
		for _, p := range pools {
			if p.Type == "standard" {
				standard++
				if p.Unit.String() != "1000000000000000000000" {
					t.Fatal(p)
				}
			} else if p.ReceiptToken == (common.Address{}) || p.Decimals != 18 || p.Symbol == "" {
				t.Fatal(p)
			}
			if p.Name == "Nucleon" && p.Address == p.ReceiptToken {
				t.Fatal("receipt token used as pool")
			}
		}
		if standard != 2 || validatePools(append(pools, pools[0])) == nil {
			t.Fatal("ordinary count or duplicate")
		}
	}
	if _, err := Pools(1029); err == nil {
		t.Fatal("accepted core chain")
	}
}
