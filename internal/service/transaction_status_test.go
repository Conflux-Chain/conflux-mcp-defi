package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

var (
	statusHash   = common.HexToHash("0x1234")
	statusBlock  = common.HexToHash("0x20")
	statusSender = common.HexToAddress("0x01")
	statusTarget = common.HexToAddress("0x02")
)

func statusReceipt(status string) map[string]any {
	return map[string]any{
		"transactionHash": statusHash, "blockHash": statusBlock, "blockNumber": "0x10",
		"from": statusSender, "to": statusTarget, "status": status, "gasFee": "0x2a", "logs": []any{},
	}
}

func statusTransaction() map[string]any {
	return map[string]any{
		"hash": statusHash, "blockHash": statusBlock, "blockNumber": "0x10",
		"from": statusSender, "to": statusTarget, "value": "0x0",
	}
}

func statusRPC(t *testing.T, receipt, tx, traces any) *fakeTransferRPC {
	t.Helper()
	rpc := &fakeTransferRPC{}
	setRPCResponse(t, rpc, "eth_getTransactionReceipt", receipt)
	setRPCResponse(t, rpc, "eth_getTransactionByHash", tx)
	setRPCResponse(t, rpc, "eth_blockNumber", "0x12")
	setRPCBlockResponse(t, rpc, "safe", map[string]string{"number": "0x11"})
	setRPCBlockResponse(t, rpc, "finalized", map[string]string{"number": "0x10"})
	setRPCResponse(t, rpc, "trace_transaction", traces)
	return rpc
}

func statusJSON(t *testing.T, rpc *fakeTransferRPC) map[string]json.RawMessage {
	t.Helper()
	got, err := NewTransferService(rpc).GetTransactionStatus(t.Context(), 71, statusHash)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestGetTransactionStatusPoS(t *testing.T) {
	// A preview at 25 CFX is not evidence of what the contract actually paid.
	paid := []any{rootCall("0x0", 1), callTrace([]int{0}, 0, "call", statusTarget, statusSender, "0x168d28e3f00280000")}
	for _, tc := range []struct {
		name, code, want string
		trace            []any
	}{
		{"claim", "0x1", "26000000000000000000", paid},
		{"unstake", "0x1", "", []any{rootCall("0x0", 0)}},
		{"reverted", "0x0", "", paid},
		{"missing trace", "0x1", "unknown", nil},
	} {
		src := statusRPC(t, statusReceipt(tc.code), statusTransaction(), tc.trace)
		got, err := NewTransactionService(src).GetTransactionStatus(t.Context(), 71, statusHash)
		if err != nil || got.NetworkFee == nil || *got.NetworkFee != "42" || (got.Status == "failed") != (tc.code == "0x0") {
			t.Fatal(tc, got, err)
		}
		switch tc.want {
		case "":
			if len(got.AssetChanges) != 0 {
				t.Fatal(tc, got)
			}
		case "unknown":
			if len(got.AssetChanges) != 1 || got.AssetChanges[0].Amount != nil || got.AssetChanges[0].Reason == "" {
				t.Fatal(tc, got)
			}
		default:
			if len(got.AssetChanges) != 1 || *got.AssetChanges[0].Amount != tc.want {
				t.Fatal(tc, got)
			}
		}
	}
}

func TestGetTransactionStatusFailedFee(t *testing.T) {
	rpc := &fakeTransferRPC{}
	hash := common.HexToHash("0x1234")
	setRPCResponse(t, rpc, "eth_getTransactionReceipt", map[string]string{
		"transactionHash": hash.Hex(), "blockHash": common.HexToHash("0x20").Hex(),
		"from": common.HexToAddress("0x01").Hex(), "blockNumber": "0x10",
		"status": "0x0", "gasFee": "0x2a", "gasUsed": "0x1", "effectiveGasPrice": "0x2",
	})
	setRPCResponse(t, rpc, "eth_blockNumber", "0x10")
	got, err := NewTransactionService(rpc).GetTransactionStatus(t.Context(), 1030, hash)
	if err != nil || got.Status != "failed" || got.NetworkFee == nil || *got.NetworkFee != "42" {
		t.Fatalf("status=%+v err=%v", got, err)
	}
}

func TestGetTransactionStatusJSON(t *testing.T) {
	pending := map[string]any{"hash": statusHash, "from": statusSender, "blockHash": nil}
	failed := statusReceipt("0x0")
	delete(failed, "gasFee")
	delete(failed, "logs")
	zero := statusReceipt("0x1")
	zero["gasFee"] = "0x0"
	for _, tc := range []struct {
		status       string
		receipt, tx  any
		fee, changes string
	}{
		{"not_found", nil, nil, "", ""},
		{"pending", nil, pending, "", ""},
		{"failed", failed, nil, "null", "[]"},
		{"executed", zero, statusTransaction(), `"0"`, "[]"},
	} {
		t.Run(tc.status, func(t *testing.T) {
			rpc := statusRPC(t, tc.receipt, tc.tx, []any{rootCall("0x0", 0)})
			fields := statusJSON(t, rpc)
			from := `"` + statusSender.Hex() + `"`
			if tc.status == "not_found" {
				from = ""
			}
			if fields["erc20ChangesUnknownReason"] != nil || string(fields["status"]) != `"`+tc.status+`"` || string(fields["from"]) != from ||
				string(fields["networkFee"]) != tc.fee || string(fields["assetChanges"]) != tc.changes {
				t.Fatalf("wrong fields for %s: %s", tc.status, fields)
			}
		})
	}
}

func TestGetTransactionStatusLogAvailability(t *testing.T) {
	for _, tc := range []struct {
		name, value, reason string
	}{
		{"missing", "0x0", `"logs_unavailable"`},
		{"null", "0x5", `"logs_unavailable"`},
		{"empty", "0x0", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt, tx := statusReceipt("0x1"), statusTransaction()
			switch tc.name {
			case "missing":
				delete(receipt, "logs")
			case "null":
				receipt["logs"] = nil
			}
			tx["value"] = tc.value
			fields := statusJSON(t, statusRPC(t, receipt, tx, []any{rootCall(tc.value, 0)}))
			if string(fields["status"]) != `"executed"` || string(fields["networkFee"]) != `"42"` ||
				string(fields["erc20ChangesUnknownReason"]) != tc.reason {
				t.Fatalf("status=%s networkFee=%s erc20ChangesUnknownReason=%s, want reason %s",
					fields["status"], fields["networkFee"], fields["erc20ChangesUnknownReason"], tc.reason)
			}
			if tc.value == "0x0" {
				if string(fields["assetChanges"]) != "[]" {
					t.Fatalf("unexpected changes: %s", fields["assetChanges"])
				}
				return
			}
			var changes []struct{ Kind, Amount string }
			if err := json.Unmarshal(fields["assetChanges"], &changes); err != nil || len(changes) != 1 ||
				changes[0].Kind != "native" || changes[0].Amount != "-5" {
				t.Fatalf("lost verified CFX change: %s", fields["assetChanges"])
			}
		})
	}
}

func TestGetTransactionStatusInvalidGasFee(t *testing.T) {
	for _, fee := range []any{nil, "0x", "0x00", "0x-1", "bad", 12, "0x1" + strings.Repeat("0", 64)} {
		receipt := statusReceipt("0x0")
		receipt["gasFee"], receipt["gasUsed"], receipt["effectiveGasPrice"] = fee, "0x4", "0x3"
		fields := statusJSON(t, statusRPC(t, receipt, nil, nil))
		if string(fields["networkFee"]) != "null" {
			t.Errorf("gasFee=%v, got networkFee=%s, want null", fee, fields["networkFee"])
		}
	}
}

type slowStatusRPC struct {
	*fakeTransferRPC
	slowMethod string
}

func (s slowStatusRPC) Call(ctx context.Context, chainID int, method string, result any, args ...any) error {
	if method == s.slowMethod {
		if _, ok := ctx.Deadline(); ok {
			<-ctx.Done()
			return ctx.Err()
		}
	}
	return s.fakeTransferRPC.Call(ctx, chainID, method, result, args...)
}

func TestGetTransactionStatusBoundsOptionalReads(t *testing.T) {
	for _, method := range []string{"eth_getTransactionByHash", "trace_transaction"} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				receipt := statusReceipt("0x1")
				receipt["logs"] = []any{transferLog(statusTarget, statusTarget, statusSender, "0x7")}
				rpc := slowStatusRPC{statusRPC(t, receipt, statusTransaction(), []any{rootCall("0x0", 0)}), method}
				start := time.Now()
				got, err := NewTransactionService(rpc).GetTransactionStatus(context.Background(), 71, statusHash)
				if err != nil || got.Status != "executed" || got.NetworkFee == nil || *got.NetworkFee != "42" ||
					time.Since(start) >= 30*time.Second || len(got.AssetChanges) != 2 || got.AssetChanges[0].Amount != nil ||
					got.AssetChanges[1].Amount == nil || *got.AssetChanges[1].Amount != "7" {
					t.Fatalf("elapsed=%v status=%+v err=%v", time.Since(start), got, err)
				}
			})
		})
	}
}

func TestGetTransactionStatusRejectsUnrelatedReceiptOrPendingTransaction(t *testing.T) {
	for _, tc := range []struct {
		field   string
		value   any
		pending bool
	}{
		{"transactionHash", statusBlock, false},
		{"blockHash", nil, false},
		{"from", nil, false},
		{"hash", statusBlock, true},
		{"from", "0x01", true},
	} {
		receipt, tx := statusReceipt("0x1"), statusTransaction()
		if tc.pending {
			receipt = nil
			tx[tc.field] = tc.value
		} else {
			receipt[tc.field] = tc.value
		}
		rpc := statusRPC(t, receipt, tx, nil)
		if got, err := NewTransferService(rpc).GetTransactionStatus(t.Context(), 1030, statusHash); err == nil {
			t.Errorf("accepted invalid %s=%v: %+v", tc.field, tc.value, got)
		}
	}
}

func TestGetTransactionStatusMissingIdentityCannotMatchZeroHash(t *testing.T) {
	receipt, tx := statusReceipt("0x1"), statusTransaction()
	delete(receipt, "transactionHash")
	delete(tx, "hash")
	for _, rpc := range []*fakeTransferRPC{statusRPC(t, receipt, nil, nil), statusRPC(t, nil, tx, nil)} {
		if got, err := NewTransactionService(rpc).GetTransactionStatus(t.Context(), 1030, common.Hash{}); err == nil {
			t.Errorf("accepted transaction without hash: %+v", got)
		}
	}
}

func TestGetTransactionStatusExplicitZeroSender(t *testing.T) {
	zero := common.Address{}
	receipt, tx := statusReceipt("0x1"), statusTransaction()
	receipt["from"], tx["from"], receipt["gasFee"] = zero, zero, "0x0"
	trace := callTrace([]int{}, 0, "call", zero, statusTarget, "0x0")
	token := common.HexToAddress("0x03")
	receipt["logs"] = []any{
		transferLog(token, zero, statusTarget, "0x2a"),
		transferLog(token, statusTarget, zero, "0x1"),
	}
	fields := statusJSON(t, statusRPC(t, receipt, tx, []any{trace}))
	if string(fields["status"]) != `"executed"` || string(fields["from"]) != `"`+zero.Hex()+`"` ||
		string(fields["networkFee"]) != `"0"` || string(fields["assetChanges"]) != "[]" {
		t.Fatalf("unexpected system transaction: %s", fields)
	}
	pending := map[string]any{"hash": statusHash, "from": zero, "blockHash": nil}
	fields = statusJSON(t, statusRPC(t, nil, pending, nil))
	if string(fields["status"]) != `"pending"` || string(fields["from"]) != `"`+zero.Hex()+`"` {
		t.Fatalf("unexpected pending sender: %s", fields)
	}
}

func TestGetTransactionStatusRejectsAbsentSender(t *testing.T) {
	for _, missing := range []bool{true, false} {
		receipt, tx := statusReceipt("0x1"), statusTransaction()
		if missing {
			delete(receipt, "from")
			delete(tx, "from")
		} else {
			receipt["from"], tx["from"] = nil, nil
		}
		for _, rpc := range []*fakeTransferRPC{statusRPC(t, receipt, nil, nil), statusRPC(t, nil, tx, nil)} {
			if got, err := NewTransactionService(rpc).GetTransactionStatus(t.Context(), 1030, statusHash); err == nil {
				t.Errorf("accepted absent sender (missing=%v): %+v", missing, got)
			}
		}
	}
}
