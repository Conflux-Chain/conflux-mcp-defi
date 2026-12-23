package service

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

func preparePoS(t *testing.T, r *postest.RPC, action, amount string) (PoSPreparation, error) {
	t.Helper()
	pools, _ := pospool.Pools(71)
	return NewPoSService(r, nil).PreparePoSPoolTransaction(t.Context(), 71, statusSender, pools[0].Address, action, amount)
}

func TestPreparePoSRequests(t *testing.T) {
	d := postest.Drip
	for _, tc := range []struct {
		action, amount, sig string
		votes, change       int64
	}{
		{"stake", "all", "increaseStake(uint64)", 2, -2000},
		{"stake", d(1000).String(), "increaseStake(uint64)", 1, -1000},
		{"unstake", "all", "decreaseStake(uint64)", 3, 0},
		{"unstake", d(1000).String(), "decreaseStake(uint64)", 1, 0},
		{"withdraw_principal", "all", "withdrawStake(uint64)", 2, 2000},
		{"withdraw_principal", d(1000).String(), "withdrawStake(uint64)", 1, 1000},
		{"claim_rewards", "", "claimAllInterest()", 0, 25},
	} {
		r := &postest.RPC{Rewards: d(25), Zero: tc.action == "claim_rewards"}
		got, err := preparePoS(t, r, tc.action, tc.amount)
		if err != nil || got.Action != tc.action || got.ChainID != 71 || got.Name != "e-test5" || got.RequestedAmount != tc.amount ||
			len(got.WalletRequest.Params) != 1 || got.WalletRequest.Method != "eth_sendTransaction" || len(r.Estimates) != 1 || got.FeeEstimate.ReservedFee != "18" || !got.BalanceCheck.Sufficient {
			t.Fatal(tc, got, err)
		}
		tx := got.WalletRequest.Params[0]
		data := common.FromHex(tx.Data)
		if tx.To != got.Pool || tx.From != statusSender.Hex() || len(data) < 4 || tx.Data[:10] != hexutil.Encode(crypto.Keccak256([]byte(tc.sig))[:4]) || r.Estimates[0]["data"] != tx.Data || r.Estimates[0]["value"] != tx.Value || r.Estimates[0]["to"] != tx.To || r.Estimates[0]["from"] != tx.From {
			t.Fatal(tc, tx)
		}
		if tc.votes > 0 {
			if got.Amount != d(tc.votes*1000).String() || len(data) != 36 || new(big.Int).SetBytes(data[4:]).Cmp(big.NewInt(tc.votes)) != 0 || r.Simulations != 1 {
				t.Fatal(tc, got)
			}
		} else if len(data) != 4 || got.Amount != "" || r.Simulations != 0 {
			t.Fatal(tc, got)
		}
		if tc.action == "stake" {
			if tx.Value != hexutil.EncodeBig(d(tc.votes*1000)) {
				t.Fatal(tx)
			}
		} else if tx.Value != "" {
			t.Fatal(tx)
		}
		if tc.change != 0 {
			if len(got.ExpectedAssetChanges) != 1 || *got.ExpectedAssetChanges[0].Amount != d(tc.change).String() {
				t.Fatal(got)
			}
		} else if got.ExpectedAssetChanges == nil || len(got.ExpectedAssetChanges) != 0 || got.Limit != d(3000).String() || got.RestrictedPrincipal != d(2000).String() || len(got.RestrictionReasons) != 2 || got.EstimatedUnlockAt == "" || got.UnlockPeriodBlocks != "10" {
			t.Fatal(got)
		}
		if tc.action == "withdraw_principal" && (got.Limit != d(2000).String() || got.UnlockedPrincipal != d(3000).String() || got.PoolWithdrawable == got.Limit) {
			t.Fatal(got)
		}
	}
}

func TestPoSStakeBoundary(t *testing.T) {
	for _, tc := range []struct {
		balance, extra, want int64
		estimates            int
	}{
		{999, 0, 0, 0}, {1000, 0, 0, 0}, {1000, 17, 0, 1}, {1000, 18, 1000, 1}, {2500, 0, 2000, 1}, {3000, 0, 2000, 1}, {3000, 17, 2000, 2},
	} {
		r := &postest.RPC{Balance: new(big.Int).Add(postest.Drip(tc.balance), big.NewInt(tc.extra))}
		got, err := preparePoS(t, r, "stake", "all")
		if (err != nil) != (tc.want == 0) || len(r.Estimates) != tc.estimates || tc.want != 0 && got.Amount != postest.Drip(tc.want).String() {
			t.Fatal(tc, got, err)
		}
		if tc.estimates == 2 && (r.Estimates[0]["value"] == r.Estimates[1]["value"] || r.Estimates[0]["data"] == r.Estimates[1]["data"]) {
			t.Fatal(r)
		}
	}
}

func TestPreparePoSRejection(t *testing.T) {
	d := postest.Drip
	for _, action := range []string{"stake", "unstake", "withdraw_principal", "claim_rewards", "other"} {
		for _, bad := range []string{"-1", "0", "1", "+1", "1.5", "", new(big.Int).Lsh(d(1000), 64).String()} {
			if action == "claim_rewards" && bad == "" {
				continue
			}
			r := &postest.RPC{}
			got, err := preparePoS(t, r, action, bad)
			if err == nil || r.Requests != 0 || got.WalletRequest.Method != "" {
				t.Fatal(action, bad, r, err)
			}
		}
	}
	for _, tc := range []struct {
		r           postest.RPC
		action, amt string
	}{
		{postest.RPC{Fault: "estimate"}, "stake", "all"},
		{postest.RPC{Fault: "gas"}, "stake", "all"},
		{postest.RPC{Fault: "price"}, "unstake", "all"},
		{postest.RPC{Fault: "unit"}, "stake", "all"},
		{postest.RPC{Fault: "period"}, "unstake", "all"},
		{postest.RPC{FinalBalance: d(1000)}, "stake", "all"},
		{postest.RPC{Balance: d(2000)}, "stake", d(2000).String()},
		{postest.RPC{}, "unstake", d(4000).String()},
		{postest.RPC{}, "withdraw_principal", d(3000).String()},
		{postest.RPC{Funds: d(999)}, "withdraw_principal", "all"},
		{postest.RPC{Rewards: d(0)}, "claim_rewards", ""},
		{postest.RPC{}, "claim_rewards", "all"},
		{postest.RPC{Balance: big.NewInt(17)}, "claim_rewards", ""},
		{postest.RPC{Balance: big.NewInt(17)}, "withdraw_principal", "all"},
	} {
		got, err := preparePoS(t, &tc.r, tc.action, tc.amt)
		if err == nil || strings.Contains(err.Error(), "private") || got.WalletRequest.Method != "" || len(tc.r.Estimates) > 1 {
			t.Fatal(tc, got, err)
		}
	}
	got, err := preparePoS(t, &postest.RPC{Funds: d(3000)}, "withdraw_principal", "all")
	if err != nil || got.Amount != d(3000).String() {
		t.Fatal(got, err)
	}
}
