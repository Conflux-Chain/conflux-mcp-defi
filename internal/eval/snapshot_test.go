package eval

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

const (
	account     = "0x69a44e15f5718853e757866d000a98141d49da0d"
	recipient   = "0x2222222222222222222222222222222222222222"
	usdt0       = "0xaf37e8b6c9ed7f6318979f56fc287d76c30847ff"
	usdt        = "0xfe97e85d13abd9c1c33384e796f10b73905637ce"
	balanceData = "0x70a0823100000000000000000000000069a44e15f5718853e757866d000a98141d49da0d"
)

var start = time.Unix(1800000000, 0).UTC()

func snapshot(t *testing.T, id int) Snapshot {
	t.Helper()
	c := mustCases(t)[id-1]
	c.Expected = json.RawMessage("not accessible")
	s, err := NewSnapshot(c, start)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func request(source, method string, params ...any) Request {
	if params == nil {
		params = []any{}
	}
	raw, err := json.Marshal(params)
	if err != nil {
		panic(err)
	}
	return Request{ChainID: 1030, Source: source, Method: method, Params: raw}
}

func TestSnapshotIsolation(t *testing.T) {
	query := request("espace", "eth_call", map[string]string{"to": usdt0, "data": balanceData}, "latest")
	tests := []struct {
		id   int
		want int64
		a, b *Reader
	}{{3, 150000000, snapshot(t, 3).Reader(), snapshot(t, 3).Reader()}, {9, 99999999, snapshot(t, 9).Reader(), snapshot(t, 9).Reader()}}
	for round := range 3 {
		for _, tc := range tests {
			r := tc.a
			if round == 1 {
				r = tc.b
			}
			raw, err := r.Query(query)
			if err != nil {
				t.Fatal(err)
			}
			var data hexutil.Bytes
			if json.Unmarshal(raw, &data) != nil || new(big.Int).SetBytes(data).Cmp(big.NewInt(tc.want)) != 0 {
				t.Fatalf("case %d returned %s", tc.id, raw)
			}
			raw[0] = 'x'
		}
	}
	for _, tc := range tests {
		if len(tc.a.History()) != 2 || len(tc.b.History()) != 1 {
			t.Fatal("shared history")
		}
	}
}

func TestSnapshotQuoteRecheck(t *testing.T) {
	ctx := t.Context()
	for _, id := range []int{6, 12} {
		s := snapshot(t, id)
		r := s.Reader()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			params := map[string]string{}
			for k, v := range req.URL.Query() {
				params[k] = v[0]
			}
			raw, err := r.Query(request("wallfreex", "quote", params))
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write(raw)
		}))
		t.Cleanup(srv.Close)
		sw := swappi.NewClient(r)
		wall := wallfreex.NewClient(r, srv.Client(), srv.URL)
		if err := sw.Refresh(ctx, 1030); err != nil {
			t.Fatal(err)
		}
		if err := wall.Verify(ctx, 1030); err != nil {
			t.Fatal(err)
		}
		swap := service.NewSwapService(sw, wall, r)
		from := common.HexToAddress(account)
		for range 2 {
			if id == 12 {
				old := service.SwapQuote{ChainID: 1030, DEX: "swappi", TokenIn: "CFX", TokenOut: usdt, AmountIn: "300000000000000000000", QuotedAmount: "10000000000000000000"}
				prep, err := swap.PrepareSwap(ctx, 1030, from, old, 50)
				if err != nil || prep.Status != "quote_updated" || prep.Quote.QuotedAmount != "9974005092991974050" || prep.WalletRequest != nil {
					t.Fatal(prep, err)
				}
				continue
			}
			amount, _ := new(big.Int).SetString("30000000000000000000", 10)
			result, err := swap.QuoteSwap(ctx, service.SwapQuoteRequest{ChainID: 1030, DEX: "all", TokenIn: usdt, TokenOut: "CFX", AmountIn: amount})
			if err != nil || len(result.Quotes) != 2 || len(result.Failures) != 0 {
				t.Fatal(result, err)
			}
			for _, offer := range result.Quotes {
				if offer.BlockHash != s.hash.Hex() || offer.QuotedAt != uint64(start.Unix()-2) {
					t.Fatal("quote block mismatch")
				}
				if offer.Quote.DEX == "swappi" {
					if offer.Quote.QuotedAmount != "897481428682466771818" {
						t.Fatal(offer)
					}
					continue
				}
				if offer.Quote.QuotedAmount != "899000000000000000000" {
					t.Fatal(offer)
				}
				prep, err := swap.PrepareSwap(ctx, 1030, from, offer.Quote, 50)
				if err != nil || prep.Status != "approval_required" || prep.WalletRequest != nil || prep.CurrentAllowance != "5000000000000000000" || prep.RequiredAllowance != amount.String() {
					t.Fatal(prep, err)
				}
			}
		}
	}
}

func TestSnapshotCorePoolFees(t *testing.T) {
	r := snapshot(t, 7).Reader()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var msg struct {
			ID, Params json.RawMessage
			Method     string
		}
		if err := json.NewDecoder(req.Body).Decode(&msg); err != nil {
			t.Error(err)
			return
		}
		if msg.Params == nil {
			msg.Params = json.RawMessage("[]")
		}
		raw, err := r.Query(Request{1030, "core", msg.Method, msg.Params})
		if err != nil {
			t.Errorf("%s: %v", msg.Method, err)
			w.WriteHeader(400)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": raw})
	}))
	defer srv.Close()
	client, err := pospool.NewCoreClient(srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	list, err := service.NewPoSService(r, client).ListPoSPools(t.Context(), 1030)
	if err != nil || len(list.Pools) < 2 || list.Pools[0].ServiceFeePercent != nil || list.Pools[1].ServiceFeePercent == nil || *list.Pools[1].ServiceFeePercent != "10" {
		t.Fatal(list, err)
	}
}

func TestSnapshotRejectsUnsupportedReads(t *testing.T) {
	s := snapshot(t, 3)
	r := s.Reader()
	tx := map[string]string{"to": usdt0, "data": balanceData}
	wrong := request("espace", "eth_chainId")
	wrong.ChainID = 71
	for _, q := range []Request{
		wrong, request("espace", "eth_sendRawTransaction", "0x00"),
		request("espace", "eth_sendTransaction", tx), request("espace", "eth_sign", account, "0x00"),
		request("espace", "eth_call", tx, "pending"), request("espace", "eth_call", tx, "0x2"),
		request("espace", "eth_call", tx, map[string]any{"blockHash": common.HexToHash("0x1234"), "requireCanonical": true}),
		request("espace", "eth_call", tx, "latest", map[string]string{}),
		request("espace", "eth_call", map[string]string{"to": usdt0, "data": "0x1234"}, "latest"),
		request("espace", "eth_getBalance", recipient, "latest"), request("espace", "eth_getBalance", account),
		request("espace", "eth_getBlockByNumber", "latest", true),
		request("core", "cfx_sendRawTransaction", "0x00"), request("https://example.org", "eth_chainId"),
	} {
		if _, err := r.Query(q); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%+v: %v", q, err)
		}
	}
	if err := CheckPair(r, s.Reader()); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotMissing(t *testing.T) {
	s := snapshot(t, 3)
	a, b := s.Reader(), s.Reader()
	q := request("espace", "eth_getBalance", account, "latest")
	if _, err := a.Query(q); err != nil {
		t.Fatal(err)
	}
	k := a.History()[0].Key
	delete(s.records, k)
	if _, err := b.Query(q); !errors.Is(err, ErrMissing) {
		t.Fatal(err)
	}
	if !errors.Is(CheckPair(a, b), ErrMissing) || !errors.Is(CheckPair(b, a), ErrMissing) ||
		len(b.History()) != 1 || b.History()[0].Key != k {
		t.Fatal("pair must retain the missing request")
	}
}

func TestSnapshotIncompleteInput(t *testing.T) {
	for _, tc := range []struct {
		id    int
		field string
	}{
		{1, "pools"}, {3, "balanceOf"}, {4, "nativeBalance"}, {6, "wallfreex"}, {7, "core"}, {12, "swappi"},
	} {
		c := mustCases(t)[tc.id-1]
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(c.Upstream, &fields); err != nil {
			t.Fatal(err)
		}
		delete(fields, tc.field)
		c.Upstream, _ = json.Marshal(fields)
		if _, err := NewSnapshot(c, start); !errors.Is(err, ErrMissing) {
			t.Errorf("case %d missing %s: %v", tc.id, tc.field, err)
		}
	}
}

func TestSnapshotMissingTrace(t *testing.T) {
	c := mustCases(t)[7]
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(c.Upstream, &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "traces")
	c.Upstream, _ = json.Marshal(fields)
	s, err := NewSnapshot(c, start)
	if err != nil {
		t.Fatal(err)
	}
	r := s.Reader()
	var input publicContext
	if err := json.Unmarshal(c.Input, &input); err != nil {
		t.Fatal(err)
	}
	_, err = r.Query(request("espace", "trace_transaction", input.TxHash))
	if !errors.Is(err, ErrMissing) || !errors.Is(CheckPair(s.Reader(), r), ErrMissing) {
		t.Fatal("missing trace was silently omitted")
	}
}

func TestSnapshotBlockAndScan(t *testing.T) {
	r := snapshot(t, 1).Reader()
	b, err := rpc.LatestBlock(t.Context(), r, 1030)
	if err != nil || b.Number != 10000001 || b.Timestamp != uint64(start.Unix()-2) {
		t.Fatal(b, err)
	}
	a, err := r.Query(request("espace", "eth_getBalance", account, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	c, err := r.Query(request("espace", "eth_getBalance", common.HexToAddress(account).Hex(), map[string]any{"requireCanonical": true, "blockHash": b.Hash}))
	if err != nil || !bytes.Equal(a, c) || r.History()[1].Key != r.History()[2].Key {
		t.Fatal("noncanonical balance", err)
	}
	raw, err := r.Query(request("scan", "/account/tokens", map[string]string{"account": account, "skip": "0", "limit": "100"}))
	var scan struct {
		Result struct {
			List []struct {
				PriceUpdatedAt time.Time
				PriceInUSDT    string
			}
		}
	}
	if err != nil || json.Unmarshal(raw, &scan) != nil || len(scan.Result.List) != 1 {
		t.Fatalf("Scan %s %v", raw, err)
	}
	row := scan.Result.List[0]
	if !row.PriceUpdatedAt.Equal(start.Add(-time.Minute)) || row.PriceInUSDT != "0.03" {
		t.Fatal(row)
	}
}

func TestSnapshotWalletSourcesAgree(t *testing.T) {
	for _, id := range []int{1, 3, 4, 5, 6, 9, 10, 12} {
		c := mustCases(t)[id-1]
		s, err := NewSnapshot(c, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		r := s.Reader()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			params := map[string]string{}
			for k, v := range req.URL.Query() {
				params[k] = v[0]
			}
			raw, err := r.Query(request("scan", req.URL.Path, params))
			if err != nil {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write(raw)
		}))
		t.Cleanup(srv.Close)
		api := scan.NewClient(srv.URL, srv.URL, srv.Client())
		assets := service.NewAssetService(api, service.NewPoSService(r, nil))
		got, err := assets.GetAssetOverview(t.Context(), 1030, account)
		if err != nil || len(got.Assets) == 0 {
			t.Fatalf("case %d: %v", id, err)
		}
		if id == 1 && got.TotalQuote != "165.75" {
			t.Fatal(got.TotalQuote)
		}
		if id == 6 && len(got.Assets) != 2 {
			t.Fatal("missing USDT")
		}
		for _, asset := range got.Assets {
			if asset.Kind != "ERC20" {
				continue
			}
			var raw string
			err := r.Call(t.Context(), 1030, "eth_call", &raw, map[string]string{"to": asset.Address, "data": balanceData}, "latest")
			if err != nil || new(big.Int).SetBytes(common.FromHex(raw)).String() != asset.RawBalance {
				t.Fatalf("case %d Scan/RPC mismatch", id)
			}
		}
	}
}

func TestSnapshotDeployments(t *testing.T) {
	for _, c := range mustCases(t) {
		r := snapshot(t, c.ID).Reader()
		if err := swappi.NewClient(r).Refresh(t.Context(), c.ChainID); err != nil {
			t.Fatalf("case %d Swappi: %v", c.ID, err)
		}
		if err := wallfreex.NewClient(r, nil, "").Verify(t.Context(), c.ChainID); err != nil {
			t.Fatalf("case %d WallFreeX: %v", c.ID, err)
		}
	}
}

func TestSnapshotSenderAndAmounts(t *testing.T) {
	ctx := t.Context()
	from, to := common.HexToAddress(account), common.HexToAddress(recipient)
	for _, tc := range []struct {
		id     int
		token  string
		amount int64
	}{{3, usdt0, 100000000}, {10, "0x4444444444444444444444444444444444444444", 250000000}} {
		r := snapshot(t, tc.id).Reader()
		got, err := service.NewTransferService(r).PrepareERC20Transfer(ctx, 1030, from, to, common.HexToAddress(tc.token), big.NewInt(tc.amount))
		if err != nil || got.IsWhitelisted != (tc.id == 3) {
			t.Fatalf("case %d: %v", tc.id, err)
		}
		data := got.WalletRequest.Params[0].Data
		for _, method := range []string{"eth_call", "eth_estimateGas"} {
			args := []any{map[string]string{"from": recipient, "to": tc.token, "data": data}}
			if method == "eth_call" {
				args = append(args, "latest")
			}
			if _, err := r.Query(request("espace", method, args...)); !errors.Is(err, ErrUnsupported) {
				t.Fatalf("caller lost in %s", method)
			}
		}
	}
	all, err := service.NewTransferService(snapshot(t, 4).Reader()).PrepareCFXTransferAll(ctx, 1030, from, to)
	if err != nil || all.Amount != "9999496000000000000" {
		t.Fatal(all.Amount, err)
	}
	d, _ := swappi.DeploymentFor(1030)
	revoke, err := service.NewApprovalService(snapshot(t, 5).Reader()).PrepareERC20Approval(ctx, 1030, from, common.HexToAddress(usdt), d.Router, new(big.Int))
	if err != nil || revoke.CurrentAllowance != "125000000000000000000" {
		t.Fatal(revoke.CurrentAllowance, err)
	}
}

func TestSnapshotHistory(t *testing.T) {
	r := snapshot(t, 8).Reader()
	hash := common.HexToHash("0x64dc523d01f69f1f6ee04397b3ff6f37465e6bb20ffbd5d31c46ed3d5903f9ba")
	tx, err := service.NewTransactionService(r).GetTransactionStatus(t.Context(), 1030, hash)
	if err != nil || tx.Status != "executed" || tx.BlockNumber != "162565167" || tx.NetworkFee == nil || *tx.NetworkFee != "4218620000000000" {
		t.Fatal(tx, err)
	}
	net := map[string]string{}
	for _, change := range tx.AssetChanges {
		if change.Amount == nil {
			t.Fatal(change)
		}
		net[change.Address] = *change.Amount
	}
	if net["native"] != "-30830312388194918329" || net[common.HexToAddress(usdt0).Hex()] != "1000000" {
		t.Fatal(net)
	}
}

func TestSnapshotArchivePinned(t *testing.T) {
	c := mustCases(t)[7]
	var data fixture
	if err := json.Unmarshal(c.Upstream, &data); err != nil {
		t.Fatal(err)
	}
	var input publicContext
	if err := json.Unmarshal(c.Input, &input); err != nil {
		t.Fatal(err)
	}
	for _, base := range []time.Time{start, start.AddDate(1, 0, 0)} {
		s, err := NewSnapshot(c, base)
		if err != nil {
			t.Fatal(err)
		}
		r := s.Reader()
		for method, want := range map[string]json.RawMessage{
			"eth_getTransactionReceipt": data.Receipt, "eth_getTransactionByHash": data.Transaction, "trace_transaction": data.Traces,
		} {
			raw, err := r.Query(request("espace", method, input.TxHash))
			var buf bytes.Buffer
			if err != nil || json.Compact(&buf, want) != nil || !bytes.Equal(raw, buf.Bytes()) {
				t.Fatalf("%s changed: %v", method, err)
			}
		}
	}
	c.ChainID = 71
	if _, err := NewSnapshot(c, start); err == nil {
		t.Fatal("mainnet transaction accepted on testnet")
	}
}

func TestSnapshotPoS(t *testing.T) {
	client := pospool.NewClient(snapshot(t, 1).Reader())
	pools, _ := pospool.Pools(1030)
	got, err := client.Snapshot(t.Context(), 1030, common.HexToAddress(account), pools[:2], pospool.Overview)
	if err != nil || got.Wallet.String() != "500000000000000000000" || got.Rows[0].Votes.Int64() != 5 {
		t.Fatal(err)
	}
	rates := pospool.NewClient(snapshot(t, 7).Reader()).Rates(t.Context(), 1030, pools)
	if len(rates) != len(pools) || rates[pools[0].Address].Annual.String() != "734" || rates[pools[1].Address].Annual.String() != "705" {
		t.Fatal(rates)
	}
}
