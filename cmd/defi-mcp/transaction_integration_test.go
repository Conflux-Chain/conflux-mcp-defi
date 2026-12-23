//go:build integration

package main

import (
	"context"
	"maps"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

// Expected sender deltas were read from the mined Transfer logs and successful
// value-carrying calls. Each sample excludes the receipt's separate gasFee.
type minedSample struct {
	name, hash, fee string
	transfers       int
	net             map[string]string
}

var minedSamples = map[int][]minedSample{
	1030: {
		// Two WallFreeX paths paid 300 USDT0 in total. The native refund was 5327433641017108523610 Drip.
		{"wallfreex_refund", "0x0bee7dfd447393d61ce1da34675831301592b117e04fdd668dd797b2dbc57695", "6081360000000000", 5,
			map[string]string{"native": "-10680968761949917539945", mainUSDT0: "300000000"}},
		{"native", "0x9d2bd372abf98d15e9214883bc02611743fe707502988ffc29494c5bc7bc63de", "420000000000000", 0,
			map[string]string{"native": "-5000000000000000000"}},
		{"transfer", "0x8ce319460d78f396849e75cb99b337767d14e885367054c2644b62ac90c5b901", "5714805600000000", 1,
			map[string]string{swapUSDT: "-1240000000000000000"}},
		{"approval", "0xf826bc7c0bc0ff722e32b5a0ea28ec59a31436d836f4cd78b3339251ef8fe92f", "0", 0, nil},
		{"system", "0x1f9807c6e8ac0c73646eac307b5ea7d9dff2bfab55dcc47f094bacf73e872eb5", "0", 0, nil},
		// The Router returned 30830312388194918 of 30861142700583113247 Drip.
		{"refund", "0x64dc523d01f69f1f6ee04397b3ff6f37465e6bb20ffbd5d31c46ed3d5903f9ba", "4218620000000000", 2,
			map[string]string{"native": "-30830312388194918329", mainUSDT0: "1000000"}},
		// gasUsed * effectiveGasPrice would incorrectly give 5763384000000000.
		{"swap_fee", "0x21293426305bbcd6a4d89f9cc9f7888ea33af836d1dc4272d71121bc3bf1e546", "7543712000000000", 2,
			map[string]string{"native": "-10000000000000000000000", swapUSDT: "280361997320337308146"}},
		{"other_contract", "0x37b503ec41ec4fd3cf3ce882587021683370f8256832cf052aa19d3c76a05d23", "20547360000000000", 0, nil},
		{"failed", "0x1bbbae1e2f37dd3deff7a5f2ed9185d2807a28daa3e5ce8e62ded0d0228f8867", "3428960000000000", 0, nil},
	},
	71: {
		// Two pools sent WCFX to the Router, which unwrapped it once for the sender.
		{"wallfreex_unwrap", "0xd984ad8b59d50655927495034121865ab9896ae53db629a9a5ea07c82034e0f6", "4451295500000000", 4,
			map[string]string{"native": "79261074839426304109", testUSDT: "-10022800000000000000"}},
		{"self", "0xce63048aa8a13c2ae348e9a9b5bbce4b64409a3dc3a1f8ad6cb593bc8ca7719b", "420000000000000", 0, nil},
		{"transfer", "0x6de85e2662547ecc3a80234565fdc0ba485052801b56ffb6c0dc1352520852ca", "689500000034475", 1,
			map[string]string{testUSDT: "-1000000000000000000000"}},
		{"approval", "0x8fb7683124d603524b0bcd131021b8764bf096035dcb39fa29fd12eeb56ece5d", "1431620500000000", 0, nil},
		{"multihop", "0x9a8df685b35b56e80ef3eac497325a48a4590d67d495d7bf0d0aa8906baa3c74", "4644408500000000", 4,
			map[string]string{"native": "-25180000000000000000", testETH: "342814246091239593245"}},
		{"failed", "0xa296ac2d3efdddced7d04733393c3b0799b2182efb5fd32ea13da4468d8924d3", "4420056000000000", 0, nil},
	},
}

func TestTransactionReadOnlyIntegration(t *testing.T) {
	bothNetworks(t, func(t *testing.T, r readOnlyRPC) {
		session, _, closeSession := servicesMCPClient(t, newHandlerWithServices(nil, nil, nil, nil, service.NewTransactionService(r)))
		defer closeSession()
		for i, sample := range minedSamples[r.id] {
			t.Run(sample.name, func(t *testing.T) {
				// Public endpoints allow one trace_transaction per second.
				if i > 0 && sample.name != "failed" {
					time.Sleep(1100 * time.Millisecond)
				}
				got := liveTool[service.TransactionStatus](t, session, "get_transaction_status", map[string]any{
					"chainId": r.id, "txHash": sample.hash,
				})
				sample.checkReceipt(t, r, got)
				if got.AssetChanges == nil || got.ERC20ChangesUnknownReason != "" {
					t.Fatalf("missing asset evidence: %+v", got)
				}
				net := map[string]string{}
				for _, change := range got.AssetChanges {
					kind := "ERC20"
					if change.Address == "native" {
						kind = "native"
					}
					if change.Amount == nil || change.Reason != "" || change.Kind != kind {
						t.Fatalf("unverified change for %s: %+v", sample.hash, change)
					}
					net[strings.ToLower(change.Address)] = *change.Amount
				}
				if len(net) != len(got.AssetChanges) || !maps.Equal(net, sample.net) {
					t.Fatalf("sender net=%v, want %v", net, sample.net)
				}
				t.Logf("chainId=%d block=%s tx=%s from=%s status=%s gasFee=%s net=%v",
					r.id, got.BlockNumber, got.Hash, got.From, got.Status, *got.NetworkFee, net)
			})
		}
	})
}

func (s minedSample) checkReceipt(t *testing.T, r readOnlyRPC, got service.TransactionStatus) {
	t.Helper()
	var receipt struct {
		TransactionHash     common.Hash
		From                *common.Address
		BlockNumber, Status hexutil.Uint64
		GasFee              *hexutil.Big
		Logs                []struct {
			Topics []common.Hash
			Data   hexutil.Bytes
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := r.Call(ctx, r.id, "eth_getTransactionReceipt", &receipt, s.hash); err != nil {
		t.Fatalf("independent receipt read failed (%T)", err)
	}
	status, code := "executed", hexutil.Uint64(1)
	if s.name == "failed" {
		status, code = "failed", 0
	}
	if got.ChainID != r.id || got.Hash != s.hash || receipt.TransactionHash.Hex() != s.hash || receipt.From == nil || got.From != receipt.From.Hex() ||
		got.BlockNumber != strconv.FormatUint(uint64(receipt.BlockNumber), 10) || got.Confirmations == 0 || got.Status != status || receipt.Status != code ||
		receipt.GasFee == nil || got.NetworkFee == nil || *got.NetworkFee != receipt.GasFee.ToInt().String() || *got.NetworkFee != s.fee {
		t.Fatalf("unexpected status or gasFee for %s: %+v", s.hash, got)
	}
	var transfers, approvals int
	for _, log := range receipt.Logs {
		if len(log.Topics) != 3 || len(log.Data) != 32 {
			continue
		}
		switch log.Topics[0] {
		case crypto.Keccak256Hash([]byte("Transfer(address,address,uint256)")):
			transfers++
		case crypto.Keccak256Hash([]byte("Approval(address,address,uint256)")):
			approvals++
		}
	}
	if receipt.Logs == nil || transfers != s.transfers || (s.name == "approval" && approvals != 1) {
		t.Fatalf("%s logs: transfers=%d approvals=%d", s.hash, transfers, approvals)
	}
}
