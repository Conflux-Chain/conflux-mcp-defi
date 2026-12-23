package main

import (
	"context"
	"encoding/json"
	"maps"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/testutil/postest"
)

const (
	phxV1        = "0x3cbc6F7D406fe9701573FE6DdF28f4F17b5d46A3"
	posPrepare   = "prepare_pos_pool_transaction"
	posPositions = "get_pos_pool_positions"
)

func TestPoSToolsOverHTTP(t *testing.T) {
	r := &postest.RPC{}
	pools := service.NewPoSService(r, nil)
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithPoS(service.NewAssetService(testAssetSource{}, pools), service.NewTransferService(r), nil, nil, service.NewTransactionService(mcpStatusRPC{}), pools))
	defer cleanup()
	list, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	required := map[string]string{"list_pos_pools": "pools", posPositions: "positions", posPrepare: "walletRequest", "get_asset_overview": "protocolAssets", "get_transaction_status": "status"}
	seen := map[string]int{}
	for _, tool := range list.Tools {
		if key, ok := required[tool.Name]; ok {
			seen[tool.Name]++
			in, out := schemaFromTool(t, tool.InputSchema), schemaFromTool(t, tool.OutputSchema)
			if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint || len(in.Properties["chainId"].Enum) != 2 || out.Properties[key] == nil || out.Properties["chainId"] == nil {
				t.Fatal(tool.Name)
			}
			if tool.Name == posPrepare && len(in.OneOf) != 2 {
				t.Fatal(in)
			}
		}
	}
	for name := range required {
		if seen[name] != 1 {
			t.Fatal(name, seen)
		}
	}
	for id, count := range map[int]int{1030: 5, 71: 2} {
		out := callMCPTool(t, ctx, session, "list_pos_pools", map[string]any{"chainId": id})
		if len(out["pools"].([]any)) != count {
			t.Fatal(out)
		}
		args := map[string]any{"chainId": id, "address": swapOwner}
		positions := callMCPTool(t, ctx, session, posPositions, args)
		if len(positions["positions"].([]any)) != 2 {
			t.Fatal(positions)
		}
		args["pool"] = out["pools"].([]any)[0].(map[string]any)["pool"]
		positions = callMCPTool(t, ctx, session, posPositions, args)
		if len(positions["positions"].([]any)) != 1 || positions["positions"].([]any)[0].(map[string]any)["pool"] != args["pool"] {
			t.Fatal(positions)
		}
	}
	for _, action := range []string{"stake", "unstake", "withdraw_principal", "claim_rewards"} {
		args := map[string]any{"chainId": 1030, "pool": phxV1, "from": swapOwner, "action": action}
		if action != "claim_rewards" {
			args["amount"] = "all"
		}
		got := callMCPTool(t, ctx, session, posPrepare, args)
		if got["action"] != action || got["chainId"] != json.Number("1030") || got["requestedAmount"] != args["amount"] {
			t.Fatal(got)
		}
		tx := got["walletRequest"].(map[string]any)["params"].([]any)[0].(map[string]any)
		if tx["to"] != phxV1 || (tx["value"] != nil) != (action == "stake") || len(tx) > 4 {
			t.Fatal(tx)
		}
	}
}

func TestPoSValidationBeforeRPC(t *testing.T) {
	r := &postest.RPC{}
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithPoS(nil, nil, nil, nil, nil, service.NewPoSService(r, nil)))
	defer cleanup()
	base := map[string]any{"chainId": 1030, "pool": phxV1, "from": swapOwner, "action": "stake"}
	for _, tc := range []struct {
		key  string
		v    any
		hint string
	}{
		{"chainId", 1029, "chainId"}, {"from", "", "from"}, {"from", common.Address{}.Hex(), "from"}, {"action", "other", "action"},
		{"pool", "all", "pool"}, {"pool", "", "pool"}, {"pool", swapOwner, "allowlist"}, {"pool", "0xa11ad495c3bf53c19368313a894ba49bc26e7f92", "liquid"},
		{"pool", "0x102e78b92Be30e94203Adf676f50563cbe3A5525", "network"}, {"data", "sensitive", "amount"},
		{"amount", 0, "amount"}, {"amount", "1", "amount"}, {"amount", "-1", "amount"}, {"amount", "", "amount"},
	} {
		args := maps.Clone(base)
		args["amount"] = "all"
		args[tc.key] = tc.v
		checkMCPError(t, ctx, session, posPrepare, args, tc.hint)
	}
	checkMCPError(t, ctx, session, posPrepare, base, "amount")
	for _, amount := range []any{nil, "", "1", "all"} {
		args := maps.Clone(base)
		args["action"], args["amount"] = "claim_rewards", amount
		checkMCPError(t, ctx, session, posPrepare, args, "amount")
	}
	for _, v := range []any{nil, "", "all", common.Address{}.Hex()} {
		checkMCPError(t, ctx, session, posPositions, map[string]any{"chainId": 71, "address": swapOwner, "pool": v}, "pool")
	}
	checkMCPError(t, ctx, session, "list_pos_pools", map[string]any{"chainId": 1029}, "chainId")
	if r.Requests != 0 {
		t.Fatal("invalid input reached RPC", r)
	}
}

func TestPoSMaxAmountsOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		balance int64
		action  string
		want    int64
	}{
		{999, "stake", 0}, {1000, "stake", 0}, {2500, "stake", 2000}, {3000, "stake", 2000},
		{500, "unstake", 3000}, {500, "withdraw_principal", 2000},
	} {
		pools := service.NewPoSService(&postest.RPC{Balance: postest.Drip(tc.balance)}, nil)
		session, ctx, cleanup := servicesMCPClient(t, newHandlerWithPoS(nil, nil, nil, nil, nil, pools))
		defer cleanup()
		args := map[string]any{"chainId": 1030, "from": swapOwner, "pool": phxV1, "action": tc.action, "amount": "all"}
		if tc.want == 0 {
			checkMCPError(t, ctx, session, posPrepare, args, "one vote")
			continue
		}
		got := callMCPTool(t, ctx, session, posPrepare, args)
		if got["amount"] != postest.Drip(tc.want).String() {
			t.Fatal(tc, got)
		}
	}
}

type pricedPoS struct {
	testAssetSource
	wallet, principal, rewards int64
}

func (s pricedPoS) ListAccountTokens(context.Context, int, string) ([]scan.AccountToken, error) {
	return []scan.AccountToken{{Type: "native", Amount: "0", PriceSource: "test", PriceInUSDT: "0.5", PriceUpdatedAt: time.Now().UTC().Format(time.RFC3339)}}, nil
}

func (s pricedPoS) OverviewBalances(context.Context, int, common.Address) (service.PoSBalances, error) {
	return service.PoSBalances{Block: rpc.Block{Number: 16, Hash: common.HexToHash("0x10")}, Wallet: postest.Drip(s.wallet), Principal: postest.Drip(s.principal), Rewards: postest.Drip(s.rewards)}, nil
}

func TestPoSValuationOverHTTP(t *testing.T) {
	for _, tc := range []struct {
		wallet, principal, rewards int64
		subtotal, total            string
		count                      int
	}{
		{500, 5000, 25, "250", "2762.5", 2},
		{1499, 4000, 25, "749.5", "2762", 2},
		{1523, 4000, 0, "761.5", "2761.5", 1},
		{500, 0, 0, "250", "250", 0},
	} {
		src := pricedPoS{wallet: tc.wallet, principal: tc.principal, rewards: tc.rewards}
		session, ctx, cleanup := servicesMCPClient(t, newHandler(service.NewAssetService(src, src)))
		defer cleanup()
		got := callMCPTool(t, ctx, session, "get_asset_overview", map[string]any{"chainId": 1030, "address": swapOwner})
		if got["walletTotalQuote"] != tc.subtotal || got["totalQuote"] != tc.total || got["valuationStatus"] != "complete" || len(got["protocolAssets"].([]any)) != tc.count {
			t.Fatal(tc, got)
		}
	}
}

func TestPoSPreparationError(t *testing.T) {
	r := &postest.RPC{Fault: "estimate"}
	session, ctx, cleanup := servicesMCPClient(t, newHandlerWithPoS(nil, nil, nil, nil, nil, service.NewPoSService(r, nil)))
	defer cleanup()
	checkMCPError(t, ctx, session, posPrepare, map[string]any{"chainId": 1030, "pool": phxV1, "from": swapOwner, "action": "stake", "amount": "all"}, "fee")
}
