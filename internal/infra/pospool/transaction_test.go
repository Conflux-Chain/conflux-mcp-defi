package pospool

import (
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func TestPoSTransactionData(t *testing.T) {
	for action, sig := range map[string]string{"stake": "increaseStake(uint64)", "unstake": "decreaseStake(uint64)", "withdraw_principal": "withdrawStake(uint64)", "claim_rewards": "claimAllInterest()"} {
		var votes *big.Int
		want := crypto.Keccak256([]byte(sig))[:4:4]
		if action != "claim_rewards" {
			votes = new(big.Int).SetUint64(^uint64(0))
			want = append(want, votes.FillBytes(make([]byte, 32))...)
		}
		got, err := TransactionData(action, votes)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatal(action, got, err)
		}
	}
	for _, v := range []*big.Int{nil, big.NewInt(0), big.NewInt(-1), new(big.Int).Lsh(big.NewInt(1), 64)} {
		if _, err := TransactionData("stake", v); err == nil {
			t.Fatal(v)
		}
	}
	for _, a := range []string{"claim_rewards", "other"} {
		if _, err := TransactionData(a, big.NewInt(1)); err == nil {
			t.Fatal(a)
		}
	}
}

func TestPoSUnlock(t *testing.T) {
	pools, _ := Pools(71)
	for _, f := range []string{"", "history", "period"} {
		c := NewClient(&postest.RPC{Fault: f})
		b, err := c.VerifiedBlock(t.Context(), 71, pools[:1])
		if err != nil {
			t.Fatal(err)
		}
		u, err := c.Unlock(t.Context(), 71, b, pools[0])
		if f == "period" {
			if err == nil {
				t.Fatal(f)
			}
			continue
		}
		wait := int64(15)
		if f == "history" {
			wait = 10
		}
		if err != nil || u.Blocks != 10 || u.Rough != (f == "history") || u.At.Unix() != int64(b.Timestamp)+wait {
			t.Fatal(f, u, err)
		}
	}
}
