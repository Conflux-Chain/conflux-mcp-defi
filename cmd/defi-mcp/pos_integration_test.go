//go:build integration

package main

import (
	"context"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

func liveEndpoint(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// Verify the Core network independently of the service's chain check.
func liveCore(t *testing.T, id int) *pospool.CoreClient {
	t.Helper()
	var url string
	var want hexutil.Uint64
	switch id {
	case 1030:
		url, want = liveEndpoint("DEFI_MCP_CORE_RPC_MAINNET_URL", "https://main.confluxrpc.com"), 1029
	case 71:
		url, want = liveEndpoint("DEFI_MCP_CORE_RPC_TESTNET_URL", "https://test.confluxrpc.com"), 1
	default:
		t.Fatal("unsupported eSpace network", id)
	}
	c, err := rpc.DialHTTP(url)
	if err != nil {
		t.Fatal("invalid Core endpoint")
	}
	t.Cleanup(c.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var status struct {
		ChainID hexutil.Uint64 `json:"chainId"`
	}
	if err := c.CallContext(ctx, &status, "cfx_getStatus"); err != nil {
		t.Log("Core preflight unavailable, testing eSpace only")
		return nil
	}
	if status.ChainID != want {
		t.Fatal("wrong Core network", status.ChainID)
	}
	t.Logf("verified Core chainId=%d", status.ChainID)
	// Forward only the public read methods authorized for the integration suite.
	guard := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error("invalid Core request")
			return
		}
		switch req.Method {
		case "cfx_getStatus", "cfx_epochNumber", "cfx_call":
		default:
			t.Error("unexpected Core RPC method", req.Method)
			return
		}
		var params []any
		for _, p := range req.Params {
			params = append(params, p)
		}
		var result json.RawMessage
		if err := c.CallContext(r.Context(), &result, req.Method, params...); err != nil {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		if req.Method == "cfx_epochNumber" {
			var epoch hexutil.Uint64
			if err := json.Unmarshal(result, &epoch); err != nil {
				t.Error(err)
			}
			t.Logf("Core epoch=%d", epoch)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(guard.Close)
	core, err := pospool.NewCoreClient(guard.URL, guard.URL)
	if err != nil {
		t.Fatal("cannot open Core client")
	}
	t.Cleanup(core.Close)
	return core
}

// Fixed acceptance fixtures from 007/design.md, independent of the runtime list.
var livePools = map[int][]struct{ name, address, receipt string }{
	1030: {
		{"PHX V1", phxV1, ""},
		{"ABC", "0xb6Eb7AA86f3886b6eDc0fC1C826221b1fb26e437", ""},
		{"PHX V2", "0xa11ad495c3bf53c19368313a894ba49bc26e7f92", "0xa11ad495c3bf53c19368313a894ba49bc26e7f92"},
		{"Nucleon", "0x808f81acc4618a05c8253a7b41240468c08cd64c", "0x889138644274a7dc602f25a7e7d53ff40e6d0091"},
		{"SHUI", "0x1858a8d367e69cd9e23d0da4169885a47f05f1be", "0x1858a8d367e69cd9e23d0da4169885a47f05f1be"},
	},
	71: {
		{"e-test5", "0x102e78b92Be30e94203Adf676f50563cbe3A5525", ""},
		{"e-test6", "0x1E91e86C7f48DDAB885d0f21b2F83965a549E233", ""},
	},
}

// Record the actual header used for the fee query, independently of positions.
type livePoolRPC struct {
	readOnlyRPC
	t *testing.T
}

func (r livePoolRPC) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	var raw json.RawMessage
	out := result
	if method == "eth_getBlockByNumber" {
		out = &raw
	}
	if err := r.readOnlyRPC.Call(ctx, id, method, out, args...); err != nil {
		r.t.Logf("%s unavailable (%T)", method, err)
		return err
	}
	if method != "eth_getBlockByNumber" {
		return nil
	}
	var header struct{ Number hexutil.Uint64 }
	if err := json.Unmarshal(raw, &header); err != nil {
		return err
	}
	r.t.Logf("eSpace block=%d", header.Number)
	return json.Unmarshal(raw, result)
}

func TestPoSFeesReadOnlyIntegration(t *testing.T) {
	bothNetworks(t, func(t *testing.T, r readOnlyRPC) {
		pools := service.NewPoSService(livePoolRPC{r, t}, liveCore(t, r.id))
		session, _, closeSession := servicesMCPClient(t, newHandlerWithPoS(nil, nil, nil, nil, nil, pools))
		defer closeSession()
		list := liveTool[service.PoolList](t, session, "list_pos_pools", map[string]any{"chainId": r.id})
		expected := livePools[r.id]
		actions := []string{"stake", "unstake", "withdraw_principal", "claim_rewards"}
		if list.ChainID != r.id || len(list.Pools) != len(expected) {
			t.Fatal(list)
		}
		var unavailable []string
		for i, p := range list.Pools {
			if !strings.EqualFold(p.Pool, expected[i].address) || p.Name != expected[i].name || p.SupportsPositions != (i < 2) {
				t.Fatal(p)
			}
			if i < 2 && (p.Type != "standard" || p.ReceiptToken != nil || !slices.Equal(p.SupportedActions, actions)) {
				t.Fatal(p)
			}
			if i >= 2 && (p.Type != "liquid" || p.ReceiptToken == nil || !strings.EqualFold(p.ReceiptToken.Address, expected[i].receipt) || len(p.SupportedActions) > 0) {
				t.Fatal(p)
			}
			if (p.Name == "PHX V1" && p.ServiceFeePercent != nil) || (p.Name == "Nucleon" && p.AnnualizedRate.Percent != nil) {
				t.Error("unverified indicator", p.Name)
			}
			if p.ServiceFeePercent != nil {
				fee, ok := new(big.Rat).SetString(*p.ServiceFeePercent)
				if !ok || fee.Sign() < 0 || fee.Cmp(big.NewRat(100, 1)) > 0 {
					t.Error("invalid fee", p.Name, *p.ServiceFeePercent)
				}
			} else if p.Name != "PHX V1" {
				unavailable = append(unavailable, p.Name)
			}
			raw, _ := json.Marshal(p)
			t.Log(string(raw))
		}
		if len(unavailable) > 0 {
			t.Skipf("fees unavailable, not verified for %v", unavailable)
		}
	})
}

func TestPoSReadOnlyIntegration(t *testing.T) {
	bothNetworks(t, func(t *testing.T, r readOnlyRPC) {
		// Public participants with staked and unlocked votes when sampled.
		address := "0xd82d645b379cb32f9336bebf2a083a9cf18618e5"
		if r.id == 71 {
			address = "0x50144b330fe1bf5d1a3aecbbee8eebf85e5d2dbf"
		}
		pools := service.NewPoSService(r, nil)
		index := scan.NewClient(liveEndpoint("DEFI_MCP_SCAN_MAINNET_URL", "https://evmapi.confluxscan.org"), liveEndpoint("DEFI_MCP_SCAN_TESTNET_URL", "https://evmapi-testnet.confluxscan.org"), nil)
		session, _, closeSession := servicesMCPClient(t, newHandlerWithPoS(service.NewAssetService(index, pools), nil, nil, nil, service.NewTransactionService(r), pools))
		defer closeSession()
		actions := []string{"stake", "unstake", "withdraw_principal", "claim_rewards"}
		args := map[string]any{"chainId": r.id, "address": address}
		positions := liveTool[service.Positions](t, session, posPositions, args)
		if positions.ChainID != r.id || len(positions.Positions) != 2 {
			t.Fatal(positions)
		}
		checkLivePoS(t, r, address, positions, nil)
		t.Run("overview", func(t *testing.T) {
			overview := liveTool[service.AssetOverview](t, session, "get_asset_overview", args)
			checkLivePoS(t, r, address, positions, &overview)
		})
		t.Run("second_pool_withdraw", func(t *testing.T) {
			other := "0x072ea353930e39fd9385a8a3286294e96446ecdb"
			if r.id == 71 {
				other = "0xedd68f9db6afa9f0686083efb197a88013d775f3"
			}
			pool := common.HexToAddress(livePools[r.id][1].address).Hex()
			one := liveTool[service.Positions](t, session, posPositions, map[string]any{"chainId": r.id, "address": other, "pool": pool})
			if len(one.Positions) != 1 || one.Positions[0].Pool != pool {
				t.Fatal(one)
			}
			checkPoSRequest(t, r, session, other, one.Positions[0], "withdraw_principal")
		})
		for _, action := range actions {
			t.Run(action, func(t *testing.T) { checkPoSRequest(t, r, session, address, positions.Positions[0], action) })
		}
	})
}

// Check each snapshot at its own hash, without using the production multicall decoder.
func checkLivePoS(t *testing.T, r readOnlyRPC, address string, positions service.Positions, overview *service.AssetOverview) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	number, hash := positions.BlockNumber, positions.BlockHash
	if overview != nil {
		number, hash = overview.BlockNumber, overview.BlockHash
	}
	at := rpc.BlockNumberOrHashWithHash(common.HexToHash(hash), true)
	read := func(pool, sig string, size int) []byte {
		// Pace the independent reads. The actual tool uses one aggregate call.
		time.Sleep(250 * time.Millisecond)
		data := crypto.Keccak256([]byte(sig))[:4:4]
		if strings.Contains(sig, "address") {
			data = append(data, common.HexToHash(address).Bytes()...)
		}
		msg := map[string]string{"to": pool, "data": hexutil.Encode(data)}
		var raw hexutil.Bytes
		if err := r.Call(ctx, r.id, "eth_call", &raw, msg, at); err != nil || len(raw) != size*32 {
			if e, ok := err.(rpc.Error); ok {
				t.Fatalf("independent %s at %s (%s) returned RPC code %d", sig, number, hash, e.ErrorCode())
			}
			t.Fatalf("independent %s failed at %s (%T, %d bytes)", sig, number, err, len(raw))
		}
		return raw
	}
	unit := units(t, "1000000000000000000000")
	total, rewards := new(big.Int), new(big.Int)
	expected := livePools[r.id]
	for i, p := range positions.Positions {
		if !strings.EqualFold(p.Pool, expected[i].address) {
			t.Fatal(p)
		}
		raw := read(p.Pool, "userSummary(address)", 6)
		principal := func(i int) *big.Int { return new(big.Int).Mul(unit, new(big.Int).SetBytes(raw[32*i:32*(i+1)])) }
		reward := new(big.Int).SetBytes(read(p.Pool, "userInterest(address)", 1))
		total.Add(total, principal(0))
		rewards.Add(rewards, reward)
		if overview != nil {
			continue
		}
		staked, matured, unlocked := principal(1), principal(2), principal(3)
		pending := new(big.Int).Sub(principal(0), staked)
		pending.Sub(pending, unlocked)
		locked := new(big.Int).SetBytes(read(p.Pool, "userLockInfo(address)", 2)[:32])
		funds := new(big.Int).SetBytes(read(p.Pool, "withdrawableCfx()", 1))
		wholeLimit := func(a, b *big.Int) string {
			if a.Sign() <= 0 {
				return "0"
			}
			if b.Cmp(a) < 0 {
				a = b
			}
			return new(big.Int).Mul(unit, new(big.Int).Quo(a, unit)).String()
		}
		if p.Principal.Staked != staked.String() || p.Principal.Unstaking != pending.String() || p.Principal.Unlocked != unlocked.String() || p.ClaimableRewards != reward.String() ||
			p.Limits.Unstake != wholeLimit(new(big.Int).Sub(staked, locked), matured) || p.Limits.WithdrawPrincipal != wholeLimit(unlocked, funds) {
			t.Fatal("position mismatch", p)
		}
	}
	t.Logf("block=%s hash=%s address=%s principal=%s rewards=%s", number, hash, address, total, rewards)
	if overview == nil {
		return
	}
	var wallet hexutil.Big
	if err := r.Call(ctx, r.id, "eth_getBalance", &wallet, address, at); err != nil {
		t.Fatalf("independent balance read failed (%T)", err)
	}
	native := 0
	for _, a := range overview.Assets {
		if a.Kind == "native" {
			native++
			if a.RawBalance != wallet.ToInt().String() || a.BalanceSource != "espace.rpc" {
				t.Fatal(a)
			}
		}
	}
	if native != 1 || overview.ChainID != r.id || overview.BalanceSource != "mixed" {
		t.Fatal("invalid wallet snapshot")
	}
	want := map[string]*big.Int{"principal": total, "claimable_rewards": rewards}
	for _, a := range overview.ProtocolAssets {
		v := want[a.Role]
		if v == nil || v.Sign() == 0 || v.String() != a.RawBalance || a.Protocol != "pos_pool" {
			t.Fatal(a)
		}
		delete(want, a.Role)
	}
	for _, v := range want {
		if v.Sign() != 0 {
			t.Fatal("missing protocol asset", v)
		}
	}
	t.Logf("wallet=%s valuation=%s walletTotalQuote=%s totalQuote=%s", wallet.ToInt(), overview.ValuationStatus, overview.WalletTotalQuote, overview.TotalQuote)
}

func checkPoSRequest(t *testing.T, r readOnlyRPC, session *mcp.ClientSession, owner string, p service.PoolPosition, action string) {
	t.Helper()
	if action == "stake" {
		owner = publicOwner
	}
	if action == "withdraw_principal" && p.Limits.WithdrawPrincipal == "0" || action == "unstake" && p.Limits.Unstake == "0" || action == "claim_rewards" && p.ClaimableRewards == "0" {
		t.Skip("sample no longer eligible for", action)
	}
	args := map[string]any{"chainId": r.id, "from": owner, "pool": p.Pool, "action": action}
	const vote = "1000000000000000000000"
	if action != "claim_rewards" {
		args["amount"] = vote
	}
	got := liveTool[service.PoSPreparation](t, session, posPrepare, args)
	if got.ChainID != r.id || got.Action != action || got.Pool != p.Pool || got.WalletRequest.Method != "eth_sendTransaction" || len(got.WalletRequest.Params) != 1 || !got.BalanceCheck.Sufficient || units(t, got.FeeEstimate.ReservedFee).Sign() <= 0 {
		t.Fatal(got)
	}
	tx := got.WalletRequest.Params[0]
	data := map[string]string{"stake": "0x09fecf7f", "unstake": "0xbeb99c1e", "withdraw_principal": "0x2ce7777f", "claim_rewards": "0x8270512f"}[action]
	if action != "claim_rewards" {
		data += strings.Repeat("0", 63) + "1"
	}
	value := ""
	if action == "stake" {
		value = hexutil.EncodeBig(units(t, vote))
	}
	if tx.To != p.Pool || !strings.EqualFold(tx.From, owner) || tx.Data != data || tx.Value != value {
		t.Fatal(tx)
	}
	if action == "unstake" && (len(got.ExpectedAssetChanges) != 0 || got.EstimatedUnlockAt == "") {
		t.Fatal(got)
	}
	if action != "unstake" {
		if len(got.ExpectedAssetChanges) != 1 || got.ExpectedAssetChanges[0].Amount == nil {
			t.Fatal(got)
		}
		delta := *got.ExpectedAssetChanges[0].Amount
		if action == "stake" && delta != "-"+vote || action == "withdraw_principal" && delta != vote || action == "claim_rewards" && units(t, delta).Sign() <= 0 {
			t.Fatal(got)
		}
	}
	t.Logf("pool=%s from=%s gas=%s reserved=%s unlock=%s basis=%s", p.Pool, owner, got.FeeEstimate.Gas, got.FeeEstimate.ReservedFee, got.EstimatedUnlockAt, got.UnlockEstimateBasis)
}
