package main

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

type mcpStatusRPC struct{}

func (mcpStatusRPC) Call(_ context.Context, id int, method string, result any, args ...any) error {
	if id != 71 {
		return errors.New("unexpected chain")
	}
	var value any
	from, block := common.HexToAddress("0x1234").Hex(), common.HexToHash("0x42").Hex()
	switch method {
	case "eth_getTransactionReceipt":
		receipt := map[string]any{"transactionHash": args[0], "blockHash": block, "blockNumber": "0x10", "from": from, "status": "0x1"}
		switch args[0] {
		case common.HexToHash("0x1").Hex():
			value = receipt
		case common.HexToHash("0x2").Hex():
			receipt["status"], receipt["gasFee"] = "0x0", "0x2a"
			value = receipt
		case common.HexToHash("0x3").Hex(), common.HexToHash("0x5").Hex():
			value = nil
		default:
			return errors.New("sensitive receipt error")
		}
	case "eth_getTransactionByHash":
		value = map[string]any{"hash": args[0], "from": from, "blockHash": block, "value": "0x0"}
		if args[0] == common.HexToHash("0x3").Hex() {
			value = nil
		} else if args[0] == common.HexToHash("0x5").Hex() {
			value = map[string]any{"hash": args[0], "from": from, "blockHash": nil, "value": "0x0"}
		}
	case "eth_blockNumber":
		value = "0x12"
	case "eth_getBlockByNumber":
		value = map[string]string{"number": "0x11"}
	default:
		return errors.New("sensitive RPC failure")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

func TestLegacyTransferHandlerReturnsPendingStatus(t *testing.T) {
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithTransfer(nil, service.NewTransferService(mcpStatusRPC{})))
	defer cleanup()
	got := callMCPTool(t, ctx, session, "get_transaction_status", map[string]any{"chainId": 71, "txHash": common.HexToHash("0x5").Hex()})
	if got["status"] != "pending" || got["from"] != common.HexToAddress("0x1234").Hex() || got["resubmissionRecommended"] != false {
		t.Fatalf("unexpected pending status: %+v", got)
	}
	for _, field := range []string{"networkFee", "assetChanges", "erc20ChangesUnknownReason"} {
		if _, present := got[field]; present {
			t.Errorf("pending must omit %q", field)
		}
	}
}

func TestTransactionStatusOverStreamableHTTP(t *testing.T) {
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithPoS(nil, service.NewTransferService(nil), nil, nil, service.NewTransactionService(mcpStatusRPC{}), service.NewPoSService(nil, nil)))
	defer cleanup()
	const name = "get_transaction_status"
	args := func(hash string) map[string]any {
		return map[string]any{"chainId": 71, "txHash": common.HexToHash(hash).Hex()}
	}
	got := callMCPTool(t, ctx, session, name, args("0x1"))
	fee, present := got["networkFee"]
	if got["chainId"] != json.Number("71") || got["txHash"] != args("0x1")["txHash"] || got["status"] != "executed" ||
		got["blockNumber"] != "16" || got["confirmations"] != json.Number("3") || got["safeStatus"] != "safe" ||
		got["finalizedStatus"] != "finalized" || got["queriedAt"] == nil || got["resubmissionRecommended"] != false ||
		got["from"] != common.HexToAddress("0x1234").Hex() || !present || fee != nil || got["erc20ChangesUnknownReason"] != "logs_unavailable" {
		t.Fatalf("missing status or unknown evidence: %+v", got)
	}
	changes := got["assetChanges"].([]any)
	if len(changes) != 1 || changes[0].(map[string]any)["reason"] != "trace_unavailable" {
		t.Fatalf("missing trace reason: %v", changes)
	}
	if amount, ok := changes[0].(map[string]any)["amount"]; !ok || amount != nil {
		t.Fatalf("expected unknown CFX amount: %v", changes)
	}
	failed := callMCPTool(t, ctx, session, name, args("0x2"))
	if failed["status"] != "failed" || failed["networkFee"] != "42" || len(failed["assetChanges"].([]any)) != 0 {
		t.Fatalf("unexpected failed status: %+v", failed)
	}
	missing := callMCPTool(t, ctx, session, name, args("0x3"))
	if missing["status"] != "not_found" || missing["resubmissionRecommended"] != true {
		t.Fatalf("unexpected missing status: %+v", missing)
	}
	for _, field := range []string{"from", "networkFee", "assetChanges", "erc20ChangesUnknownReason"} {
		if _, present := missing[field]; present {
			t.Errorf("not_found must omit %q", field)
		}
	}
	checkMCPError(t, ctx, session, name, args("0x4"), "receipt")
	checkMCPError(t, ctx, session, name, map[string]any{"chainId": 71, "txHash": "0x" + strings.Repeat("sensitive", 8)}, "hash")
	checkMCPError(t, ctx, session, name, map[string]any{"chainId": "sensitive", "txHash": args("0x1")["txHash"]}, "chainId")
}
