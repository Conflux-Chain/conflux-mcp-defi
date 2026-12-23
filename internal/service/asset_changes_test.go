package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func rootCall(value string, descendants int) map[string]any {
	return callTrace([]int{}, descendants, "call", statusSender, statusTarget, value)
}

func callTrace(path []int, descendants int, kind string, from, to common.Address, value string) map[string]any {
	return map[string]any{
		"traceAddress": path, "subtraces": descendants, "valid": true,
		"transactionHash": statusHash, "blockHash": statusBlock, "blockNumber": 16,
		"type": "call", "action": map[string]any{"from": from, "to": to, "value": value, "callType": kind},
		"result": map[string]string{"gasUsed": "0x1", "output": "0x"},
	}
}

func transferLog(token, from, to common.Address, amount string) map[string]any {
	return map[string]any{
		"transactionHash": statusHash, "blockHash": statusBlock, "removed": false, "address": token,
		"topics": []common.Hash{
			common.HexToHash("0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"),
			common.BytesToHash(from[:]), common.BytesToHash(to[:]),
		},
		"data": common.HexToHash(amount),
	}
}

func TestAssetChangesPoSPrincipal(t *testing.T) {
	const value = "0x3635c9adc5dea00000" // 1,000 CFX
	tx := statusTransaction()
	tx["value"] = value
	assertNativeAmount(t, statusRPC(t, statusReceipt("0x1"), tx, []any{rootCall(value, 0)}), "-1000000000000000000000")
	traces := []any{rootCall("0x0", 1), callTrace([]int{0}, 0, "call", statusTarget, statusSender, value)}
	assertNativeAmount(t, statusRPC(t, statusReceipt("0x1"), statusTransaction(), traces), "1000000000000000000000")
}

func TestAssetChangesTokenNetByContract(t *testing.T) {
	a := common.HexToAddress("0x349298b0e20df67defd6efb8f3170cf4a32722ef")
	b := common.HexToAddress("0xfbef97434ffd0587e5a1c88efd5f7bdc405ba6fa")
	c := common.HexToAddress("0x03")
	zero := common.Address{}
	receipt := statusReceipt("0x1")
	receipt["logs"] = []any{
		transferLog(a, statusSender, statusTarget, "0x64"),
		transferLog(a, statusTarget, statusSender, "0x04"),
		transferLog(a, statusSender, statusSender, "0x123"),
		transferLog(b, zero, statusSender, "0x32"),
		transferLog(b, statusSender, zero, "0x05"),
		transferLog(c, a, b, "0x10"),
		transferLog(c, b, statusSender, "0x10000000000000001"),
	}
	fields := statusJSON(t, statusRPC(t, receipt, statusTransaction(), []any{rootCall("0x0", 0)}))
	var changes []struct{ Kind, Address, Amount, Symbol, Reason string }
	if err := json.Unmarshal(fields["assetChanges"], &changes); err != nil || len(changes) != 3 {
		t.Fatalf("changes=%s err=%v", fields["assetChanges"], err)
	}
	want := map[string]string{a.Hex(): "-96", b.Hex(): "45", c.Hex(): "18446744073709551617"}
	for _, change := range changes {
		if change.Kind != "ERC20" || change.Amount != want[change.Address] || change.Reason != "" ||
			(change.Address != c.Hex() && change.Symbol != "USDC") {
			t.Errorf("wrong token change %+v", change)
		}
		delete(want, change.Address)
	}
	if len(want) != 0 {
		t.Fatalf("missing assets %v", want)
	}
}

func TestAssetChangesLogIndex(t *testing.T) {
	a, b, c := common.HexToAddress("0x03"), common.HexToAddress("0x04"), common.HexToAddress("0x05")
	indexed := func(token, from, to common.Address, index string) map[string]any {
		log := transferLog(token, from, to, "0x7")
		log["logIndex"] = index
		return log
	}
	credit := indexed(a, statusTarget, statusSender, "0x0")
	unindexed := transferLog(a, statusTarget, statusSender, "0x7")
	unrelated := indexed(b, statusTarget, c, "0x0")
	otherEvent := map[string]any{"logIndex": "0x0", "address": b, "topics": []common.Hash{}}
	for _, tc := range []struct {
		name string
		logs []any
		want []string // JSON amounts for a, then b if present.
	}{
		{"duplicate", []any{credit, credit}, []string{"null"}},
		{"opposite directions", []any{credit, indexed(a, statusSender, statusTarget, "0x0")}, []string{"null"}},
		{"conflicting tokens", []any{unindexed, credit, indexed(b, statusSender, statusTarget, "0x0"), unindexed}, []string{"null", "null"}},
		{"unrelated transfer", []any{unrelated, credit}, []string{"null"}},
		{"unrelated duplicates", []any{unrelated, unrelated, unindexed}, []string{`"7"`}},
		{"other event", []any{credit, otherEvent}, []string{"null"}},
		{"invalid index", []any{indexed(a, statusTarget, statusSender, "bad")}, []string{"null"}},
		{"distinct indexes", []any{credit, indexed(a, statusTarget, statusSender, "0x1")}, []string{`"14"`}},
		{"missing indexes", []any{unindexed, unindexed}, []string{`"14"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt, tx := statusReceipt("0x1"), statusTransaction()
			receipt["logs"] = append(tc.logs, indexed(c, statusSender, statusTarget, "0x2"))
			tx["value"] = "0x5"
			fields := statusJSON(t, statusRPC(t, receipt, tx, []any{rootCall("0x5", 0)}))
			var changes []struct {
				Address, Reason string
				Amount          json.RawMessage
			}
			if err := json.Unmarshal(fields["assetChanges"], &changes); err != nil || len(changes) != len(tc.want)+2 ||
				string(fields["networkFee"]) != `"42"` || string(fields["status"]) != `"executed"` || fields["erc20ChangesUnknownReason"] != nil {
				t.Fatalf("unexpected status: %s", fields)
			}
			want := map[string]string{"native": `"-5"`, a.Hex(): tc.want[0], c.Hex(): `"-7"`}
			if len(tc.want) == 2 {
				want[b.Hex()] = tc.want[1]
			}
			for _, change := range changes {
				amount, ok := want[change.Address]
				if !ok || string(change.Amount) != amount || (change.Reason != "") != (amount == "null") {
					t.Fatalf("want %s for %s, got %s", amount, change.Address, fields["assetChanges"])
				}
				delete(want, change.Address)
			}
		})
	}
}

func TestAssetChangesIgnoreNonstandardEventsAndSelfTransfers(t *testing.T) {
	token := common.HexToAddress("0x03")
	transfer := func() map[string]any { return transferLog(token, statusSender, statusTarget, "0x1") }
	approval, nft, padded, short, foreign, removed := transfer(), transfer(), transfer(), transfer(), transfer(), transfer()
	approval["topics"].([]common.Hash)[0] = common.HexToHash("0x8c5be1e5ebec7d5bd14f71427d1e84f3dd0314c0f7b2291e5b200ac8c7c3b925")
	nft["topics"] = append(nft["topics"].([]common.Hash), common.HexToHash("0x2"))
	padded["topics"].([]common.Hash)[2][0] = 1
	short["data"] = "0x01"
	foreign["blockHash"] = statusHash
	removed["removed"] = true
	receipt, tx := statusReceipt("0x1"), statusTransaction()
	receipt["logs"] = []any{approval, nft, padded, short, foreign, removed, transferLog(token, statusSender, statusSender, "0x2")}
	receipt["to"], tx["to"], tx["value"] = statusSender, statusSender, "0x2"
	traces := []any{callTrace([]int{}, 0, "call", statusSender, statusSender, "0x2")}
	if got := statusJSON(t, statusRPC(t, receipt, tx, traces))["assetChanges"]; string(got) != "[]" {
		t.Fatalf("unexpected asset changes: %s", got)
	}
}

func TestAssetChangesCFXRefundAndRevertedSubtrees(t *testing.T) {
	tx := statusTransaction()
	tx["value"] = "0x64"
	refund := func(path ...int) map[string]any {
		return callTrace(path, 0, "call", statusTarget, statusSender, "0x10")
	}
	other := common.HexToAddress("0x03")
	reverted := callTrace([]int{1}, 1, "call", statusTarget, other, "0x0")
	reverted["error"] = "Reverted"
	invalid := refund(2)
	invalid["valid"] = false
	traces := []any{
		rootCall("0x64", 7), refund(0),
		reverted, callTrace([]int{1, 0}, 0, "call", other, statusSender, "0x10"), invalid,
		callTrace([]int{3}, 0, "delegatecall", statusTarget, statusSender, "0x64"),
		callTrace([]int{4}, 0, "callcode", statusTarget, statusSender, "0x64"),
		callTrace([]int{5}, 0, "staticcall", statusTarget, statusSender, "0x0"),
	}
	assertNativeAmount(t, statusRPC(t, statusReceipt("0x1"), tx, traces), "-84")
}

func TestAssetChangesCFXCreationAndSelfDestruct(t *testing.T) {
	receipt, tx := statusReceipt("0x1"), statusTransaction()
	tx["value"], tx["to"], receipt["to"], receipt["contractAddress"] = "0xa", nil, nil, statusTarget
	root := rootCall("0xa", 2)
	root["type"], root["result"] = "create", map[string]any{"address": statusTarget}
	created := common.HexToAddress("0x03")
	child := callTrace([]int{0}, 1, "", statusTarget, created, "0x5")
	child["type"], child["result"] = "create", map[string]any{"address": created}
	destroy := map[string]any{
		"traceAddress": []int{0, 0}, "subtraces": 0, "type": "suicide", "valid": true,
		"transactionHash": statusHash, "blockHash": statusBlock,
		"action": map[string]any{"address": created, "refundAddress": statusSender, "balance": "0x5"},
	}
	assertNativeAmount(t, statusRPC(t, receipt, tx, []any{root, child, destroy}), "-5")
}

func TestAssetChangesCFXInternalPayment(t *testing.T) {
	other := common.HexToAddress("0x04")
	for _, tc := range []struct {
		callType string
		payer    common.Address
	}{
		{"delegatecall", statusTarget},
		{"callcode", statusTarget},
		{"call", other},
	} {
		t.Run(tc.callType, func(t *testing.T) {
			rpc := statusRPC(t, statusReceipt("0x1"), statusTransaction(), []any{
				callTrace([]int{0, 0}, 0, "call", tc.payer, statusSender, "0x10000000000000001"),
				rootCall("0x0", 2),
				callTrace([]int{0}, 1, tc.callType, statusTarget, other, "0x0"),
			})
			assertNativeAmount(t, rpc, "18446744073709551617")
		})
	}
}

func TestAssetChangesCFXRejectImpossiblePayments(t *testing.T) {
	other := common.HexToAddress("0x04")
	receipt := statusReceipt("0x1")
	receipt["logs"] = []any{transferLog(other, statusTarget, statusSender, "0x5")}
	child := func(callType string) map[string]any {
		return callTrace([]int{0}, 1, callType, statusTarget, other, "0x0")
	}
	payment := func(payer common.Address, path ...int) map[string]any {
		return callTrace(path, 0, "call", payer, statusSender, "0x7")
	}
	create := payment(other, 0)
	create["type"], create["result"] = "create", map[string]any{"address": statusSender}
	destroy := payment(other, 0)
	destroy["type"] = "suicide"
	destroy["action"] = map[string]any{"address": other, "refundAddress": statusSender, "balance": "0x7"}
	for name, traces := range map[string][]any{
		"unexpected direct caller": {rootCall("0x0", 1), payment(other, 0)},
		"wrong delegate context":   {rootCall("0x0", 2), child("delegatecall"), payment(other, 0, 0)},
		"wrong call context":       {rootCall("0x0", 2), child("call"), payment(statusTarget, 0, 0)},
		"static payment":           {rootCall("0x0", 2), child("staticcall"), payment(other, 0, 0)},
		"unexpected creator":       {rootCall("0x0", 1), create},
		"unexpected selfdestruct":  {rootCall("0x0", 1), destroy},
	} {
		t.Run(name, func(t *testing.T) {
			fields := statusJSON(t, statusRPC(t, receipt, statusTransaction(), traces))
			var changes []struct {
				Address, Reason string
				Amount          json.RawMessage
			}
			if err := json.Unmarshal(fields["assetChanges"], &changes); err != nil || len(changes) != 2 ||
				string(fields["networkFee"]) != `"42"` || string(fields["status"]) != `"executed"` ||
				changes[0].Address != "native" || string(changes[0].Amount) != "null" || changes[0].Reason == "" ||
				changes[1].Address != other.Hex() || string(changes[1].Amount) != `"5"` {
				t.Fatalf("unverified payment or lost ERC-20: %s", fields["assetChanges"])
			}
		})
	}
}

func TestAssetChangesCFXRejectIncompleteSubtrees(t *testing.T) {
	child := func(path ...int) map[string]any {
		return callTrace(path, 0, "call", statusTarget, statusSender, "0x1")
	}
	unconfirmed := child(0)
	delete(unconfirmed, "valid")
	delete(unconfirmed, "result")
	badValue := child(0)
	delete(badValue["action"].(map[string]any), "value")
	for name, traces := range map[string][]any{
		"unknown child result": {rootCall("0x0", 1), unconfirmed},
		"duplicate child":      {rootCall("0x0", 2), child(0), child(0)},
		"missing parent":       {rootCall("0x0", 1), child(0, 0)},
		"missing sibling":      {rootCall("0x0", 1), child(1)},
		"invalid descendants":  {rootCall("0x0", 2), child(0), child(0, 0)},
		"missing value":        {rootCall("0x0", 1), badValue},
	} {
		t.Run(name, func(t *testing.T) {
			rpc := statusRPC(t, statusReceipt("0x1"), statusTransaction(), traces)
			got, err := NewTransactionService(rpc).GetTransactionStatus(t.Context(), 1030, statusHash)
			if err != nil || len(got.AssetChanges) != 1 || got.AssetChanges[0].Amount != nil || got.AssetChanges[0].Reason == "" {
				t.Fatalf("changes=%+v err=%v", got.AssetChanges, err)
			}
		})
	}
}

func assertNativeAmount(t *testing.T, rpc *fakeTransferRPC, want string) {
	t.Helper()
	fields := statusJSON(t, rpc)
	var changes []struct{ Kind, Address, Amount, Reason string }
	if err := json.Unmarshal(fields["assetChanges"], &changes); err != nil || len(changes) != 1 ||
		changes[0].Kind != "native" || changes[0].Address != "native" || changes[0].Amount != want || changes[0].Reason != "" {
		t.Fatalf("changes=%s err=%v, want %s Drip", fields["assetChanges"], err, want)
	}
}

func TestAssetChangesPreserveTokensWhenNativeUnknown(t *testing.T) {
	receipt := statusReceipt("0x1")
	token := common.HexToAddress("0x03")
	receipt["logs"] = []any{transferLog(token, statusTarget, statusSender, "0x2a")}
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{"timeout", "", nil}, {"missing", "", nil}, {"transaction", "from", token},
		{"transaction", "hash", statusBlock}, {"transaction", "blockHash", statusHash},
		{"transaction", "value", "0x1"}, {"transaction", "to", nil},
		{"trace", "transactionHash", statusBlock}, {"trace", "blockHash", statusHash},
		{"trace", "valid", false}, {"trace", "subtraces", 1}, {"trace", "traceAddress", []int{1}},
		{"action", "from", token}, {"action", "to", token}, {"action", "value", "0x1"},
	} {
		t.Run(tc.name+"_"+tc.field, func(t *testing.T) {
			tx, root := statusTransaction(), rootCall("0x0", 0)
			switch tc.name {
			case "transaction":
				tx[tc.field] = tc.value
			case "trace":
				root[tc.field] = tc.value
			case "action":
				root["action"].(map[string]any)[tc.field] = tc.value
			}
			rpc := statusRPC(t, receipt, tx, []any{root})
			if tc.name == "timeout" {
				rpc.methodErrors = map[string]error{"trace_transaction": context.DeadlineExceeded}
			}
			if tc.name == "missing" {
				setRPCResponse(t, rpc, "trace_transaction", nil)
			}
			fields := statusJSON(t, rpc)
			if string(fields["status"]) != `"executed"` || string(fields["networkFee"]) != `"42"` ||
				string(fields["confirmations"]) != "3" || string(fields["safeStatus"]) != `"safe"` ||
				string(fields["finalizedStatus"]) != `"finalized"` {
				t.Fatalf("lost receipt information: %s", fields)
			}
			var changes []struct {
				Address, Reason string
				Amount          json.RawMessage
			}
			if err := json.Unmarshal(fields["assetChanges"], &changes); err != nil || len(changes) != 2 ||
				changes[0].Address != "native" || string(changes[0].Amount) != "null" || changes[0].Reason == "" ||
				strings.Contains(changes[0].Reason, "deadline") || changes[1].Address != token.Hex() || string(changes[1].Amount) != `"42"` {
				t.Fatalf("changes=%s err=%v", fields["assetChanges"], err)
			}
		})
	}
}
