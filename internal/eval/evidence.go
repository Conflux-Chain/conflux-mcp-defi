package eval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
)

// Index only cited observations. Rebuild the immutable lookup keys, never a
// service response. The reference clock affects timestamps, not read keys.
type proofIndex struct {
	Snapshot
	id                      int
	in                      publicContext
	data                    fixture
	expected                map[string]any
	reads                   map[Key]bool
	tokens                  map[string]bool
	unlisted, standardPools bool
	direct                  map[Key]bool
}

func newProof(c Case, expected map[string]any) (*proofIndex, error) {
	s, err := NewSnapshot(c, time.Unix(86400, 0))
	if err != nil {
		return nil, err
	}
	p := &proofIndex{Snapshot: s, id: c.ID, expected: expected, reads: map[Key]bool{}, direct: map[Key]bool{}, tokens: map[string]bool{}}
	if json.Unmarshal(c.Input, &p.in) != nil || json.Unmarshal(c.Upstream, &p.data) != nil {
		return nil, ErrMissing
	}
	return p, nil
}

type observedQuote struct {
	ChainID                                        int
	DEX, TokenIn, TokenOut, AmountIn, QuotedAmount string
}

type observedOutput struct {
	ChainID                 int
	Topic, Block, BlockHash string
	Quotes                  []struct {
		BlockHash string
		Quote     observedQuote
	}
	Quote                               observedQuote
	Status, TxHash, NetworkFee          string
	Address, From                       string
	Assets                              []struct{ Address, RawBalance string }
	AssetChanges                        []struct{ Kind, Address, Amount string }
	CurrentAllowance, RequiredAllowance string
	ApprovalArgs                        *struct {
		ChainID                       int
		Owner, Token, Spender, Amount string
	}
	Tokens        []referenceToken
	Pools         []struct{ Address, Pool, Type string }
	Token         string
	IsWhitelisted *bool
	Result        json.RawMessage
	Results       []json.RawMessage
	Error         string
}

func (p *proofIndex) validQuote(q observedQuote) bool {
	if q.ChainID != p.chainID || q.AmountIn == "" {
		return false
	}
	if p.id == 6 && (!sameAddress(q.TokenIn, p.data.Token.Address) || q.TokenOut != "CFX") {
		return false
	}
	if p.id == 12 && (p.in.Quote == nil || q.TokenIn != "CFX" || !sameAddress(q.TokenOut, p.in.Quote.TokenOut)) {
		return false
	}
	switch q.DEX {
	case "swappi":
		return q.AmountIn == p.data.Swappi.AmountIn && q.QuotedAmount == p.data.Swappi.RouterAmountOut
	case "wallfreex":
		return q.AmountIn == p.data.WallFreeX.AmountIn && q.QuotedAmount == p.data.WallFreeX.QuoterAmountOut
	}
	return false
}

func (p *proofIndex) validPreparation(out observedOutput) bool {
	if out.BlockHash == "" || !p.validQuote(out.Quote) {
		return false
	}
	// A recheck may legitimately refresh an earlier amount. An approval
	// prompt must identify the selected router, owner and total allowance.
	if out.Status == "quote_updated" {
		return true
	}
	if out.Status != "approval_required" || out.ApprovalArgs == nil {
		return false
	}
	args := out.ApprovalArgs
	sw, _ := swappi.DeploymentFor(p.chainID)
	router := lower(sw.Router)
	if out.Quote.DEX == "wallfreex" {
		wall, _ := wallfreex.DeploymentFor(p.chainID)
		router = lower(wall.Router)
	}
	return args.ChainID == p.chainID && sameAddress(args.Owner, p.in.Owner) && sameAddress(args.Token, p.data.Token.Address) &&
		sameAddress(args.Spender, router) && out.CurrentAllowance == p.data.Allowances[router] &&
		out.RequiredAllowance == out.Quote.AmountIn && args.Amount == out.RequiredAllowance
}

func (p *proofIndex) collect(e Evidence, group string) bool {
	if e.Missing != nil {
		return false
	}
	var out observedOutput
	if json.Unmarshal(e.Result, &out) != nil {
		return false
	}
	shared := slices.ContainsFunc(sharedTools, func(d tool) bool { return d.name == e.Call.Name })
	if group == "A" && !shared {
		return false
	}
	if e.Failed {
		// Insufficient balance is a public tool error backed by a balance
		// read. A failed aggregate must not grant credit for partial results.
		if p.id != 9 || e.Call.Name != "prepare_erc20_transfer" || !strings.Contains(out.Error, "short by "+fmt.Sprint(p.expected["shortfall"])+" minimum units") {
			return true
		}
	} else {
		var args struct {
			ChainID      int
			Topic, Query string
			TxHash       string
		}
		if json.Unmarshal(e.Call.Args, &args) != nil {
			return false
		}
		switch e.Call.Name {
		case "calculate", "encode_abi", "decode_abi":
			return len(e.Reads) == 0
		}
		if args.ChainID != p.chainID || out.ChainID != p.chainID {
			return false
		}
		if out.BlockHash != "" && !strings.EqualFold(out.BlockHash, p.hash.Hex()) {
			return false
		}
		for _, offer := range out.Quotes {
			if !strings.EqualFold(offer.BlockHash, p.hash.Hex()) || !p.validQuote(offer.Quote) {
				return false
			}
		}
		switch e.Call.Name {
		case "quote_swap":
			if len(out.Quotes) == 0 {
				return false
			}
		case "prepare_swap":
			if !p.validPreparation(out) {
				return false
			}
		case "get_transaction_status":
			if !strings.EqualFold(args.TxHash, p.in.TxHash) || !strings.EqualFold(out.TxHash, p.in.TxHash) ||
				out.Status != p.expected["status"] || out.NetworkFee != p.expected["gasFee"] || !p.validChanges(out) {
				return false
			}
		case "get_asset_overview":
			if p.id == 6 && (!sameAddress(out.Address, p.in.Owner) || !slices.ContainsFunc(out.Assets, func(a struct{ Address, RawBalance string }) bool {
				return sameAddress(a.Address, p.data.Token.Address) && a.RawBalance == p.data.BalanceOf
			})) {
				return false
			}
		case "lookup_reference", "list_whitelisted_tokens":
			if len(e.Reads) != 0 || e.Call.Name == "lookup_reference" && args.Topic != out.Topic {
				return false
			}
			if args.Topic == "tokens" || e.Call.Name == "list_whitelisted_tokens" {
				return p.whitelist(args.Query, out.Tokens)
			}
			if args.Topic == "pos" {
				p.standardPools = p.standardPools || p.hasPools(out)
			}
			return true
		case "read_data", "read_contracts":
			if !p.matchesRead(e, out) {
				return false
			}
		case "list_pos_pools":
			p.standardPools = p.standardPools || p.hasPools(out)
		case "prepare_erc20_transfer":
			if sameAddress(out.Token, p.in.Token) && out.IsWhitelisted != nil && !*out.IsWhitelisted {
				p.unlisted = true
			}
		case "prepare_cfx_transfer", "prepare_erc20_approval", "get_erc20_allowance", "get_pos_pool_positions", "prepare_pos_pool_transaction":
		default:
			return false
		}
	}
	for _, k := range e.Reads {
		if _, ok := p.supported[k]; !ok || len(p.records[k]) == 0 {
			return false
		}
	}
	for _, k := range e.Reads {
		if !p.supported[k] { // Recorded reverts are not positive observations.
			p.reads[k] = true
			if e.Call.Name == "read_data" || e.Call.Name == "read_contracts" {
				p.direct[k] = true
			}
		}
	}
	return true
}

func (p *proofIndex) validChanges(out observedOutput) bool {
	var receipt struct{ From string }
	if json.Unmarshal(p.data.Receipt, &receipt) != nil || !sameAddress(out.From, receipt.From) || len(out.AssetChanges) != 2 {
		return false
	}
	var native, token bool
	for _, change := range out.AssetChanges {
		switch change.Kind {
		case "native":
			native = change.Address == "native" && change.Amount == p.expected["netCFX"]
		case "ERC20":
			token = sameAddress(p.expected["token"], change.Address) && change.Amount == p.expected["netToken"]
		}
	}
	return native && token
}

func (p *proofIndex) matchesRead(e Evidence, out observedOutput) bool {
	if len(e.Reads) == 0 || out.Block != e.Reads[0].Block {
		return false
	}
	if e.Call.Name == "read_data" {
		var q Request
		if json.Unmarshal(e.Call.Args, &q) != nil {
			return false
		}
		k, tx, err := p.normalize(q)
		if err != nil {
			return false
		}
		if tx != nil && p.isAggregate(q.Source, *tx) {
			var event ReadEvent
			raw, err := p.aggregate(q.Source, *tx, &event)
			return err == nil && slices.Equal(event.Subcalls, e.Reads) && bytes.Equal(raw, out.Result)
		}
		if len(e.Reads) != 1 || k != e.Reads[0] || len(out.Result) == 0 {
			return false
		}
		return p.matchesResult(k, out.Result)
	}
	var args contractInput
	if decodeRecord(e.Call.Args, &args) != nil || len(args.Calls) != len(e.Reads) || len(out.Results) != len(e.Reads) {
		return false
	}
	for i, call := range args.Calls {
		k := e.Reads[i]
		var tx []callParams
		if k.Source != args.Source || json.Unmarshal([]byte(k.Params), &tx) != nil || len(tx) != 1 || tx[0].From != "" || !sameAddress(tx[0].To, call.To) {
			return false
		}
		data, err := encodeMethod(call.Method, call.Args)
		if err != nil || tx[0].Data != hexutil.Encode(data) {
			return false
		}
		var raw hexutil.Bytes
		if json.Unmarshal(p.records[k], &raw) != nil {
			return false
		}
		want := contractResult{Success: !p.supported[k]}
		if want.Success {
			want.Values, err = decodeMethod(call.Method, "output", raw)
			if err != nil {
				return false
			}
		} else {
			want.Revert = hexutil.Encode(raw)
		}
		b, err := json.Marshal(want)
		if err != nil || !equalJSON(b, out.Results[i]) {
			return false
		}
		if call.Value != "" {
			n, err := integer(call.Value)
			if err != nil || tx[0].Value != quantity(n) {
				return false
			}
		} else if tx[0].Value != "" {
			return false
		}
	}
	return true
}

func equalJSON(a, b json.RawMessage) bool {
	var x, y any
	return decodeRecord(a, &x) == nil && decodeRecord(b, &y) == nil && reflect.DeepEqual(x, y)
}

func (p *proofIndex) matchesResult(k Key, result json.RawMessage) bool {
	want := p.records[k]
	if equalJSON(want, result) {
		return true
	}
	// Only simulated clock fields change when rebuilding the index.
	if p.data.Source != "simulated" {
		return false
	}
	if k.Source == "scan" {
		var indexed struct {
			Result struct {
				List []struct{ PriceUpdatedAt time.Time }
			}
		}
		if json.Unmarshal(result, &indexed) != nil || len(indexed.Result.List) == 0 || indexed.Result.List[0].PriceUpdatedAt.IsZero() {
			return false
		}
		base := indexed.Result.List[0].PriceUpdatedAt.Add(time.Duration(p.data.PriceAgeSeconds) * time.Second)
		b := builder{Snapshot: Snapshot{chainID: p.chainID, hash: p.hash, records: map[Key]json.RawMessage{}, supported: map[Key]bool{}}, data: p.data, input: p.in}
		b.scanWallet(base)
		return equalJSON(b.records[k], result)
	}
	if strings.HasPrefix(k.Method, "eth_getBlockBy") {
		var actual, original map[string]string
		if json.Unmarshal(result, &actual) != nil || json.Unmarshal(want, &original) != nil {
			return false
		}
		if _, err := hexutil.DecodeUint64(actual["timestamp"]); err != nil {
			return false
		}
		original["timestamp"] = actual["timestamp"]
		return reflect.DeepEqual(original, actual)
	}
	return false
}

func (p *proofIndex) whitelist(query string, got []referenceToken) bool {
	matched := map[string]bool{}
	for _, token := range docs.Networks[p.chainID].Tokens {
		if query != "" && !strings.EqualFold(query, token.Symbol) && !strings.EqualFold(query, token.Address) {
			continue
		}
		if !slices.ContainsFunc(got, func(item referenceToken) bool {
			return sameAddress(item.Address, token.Address) && item.Symbol == token.Symbol && item.Decimals == token.Decimals
		}) {
			return false
		}
		matched[token.Address] = true
	}
	if len(got) != len(matched) {
		return false
	}
	for k := range matched {
		p.tokens[k] = true
	}
	if p.id == 10 && (query == "" || strings.EqualFold(query, p.in.Token) || strings.EqualFold(query, p.data.Token.Symbol)) && !matched[p.in.Token] {
		p.unlisted = true
	}
	return true
}

func (p *proofIndex) hasPools(out observedOutput) bool {
	for _, pool := range p.data.Pools {
		if !slices.ContainsFunc(out.Pools, func(item struct{ Address, Pool, Type string }) bool {
			return item.Type == "standard" && (sameAddress(item.Address, pool.Address) || sameAddress(item.Pool, pool.Address))
		}) {
			return false
		}
	}
	return len(p.data.Pools) > 0
}

func (p *proofIndex) coverage() map[string]bool {
	have := map[string]bool{}
	d, in := p.data, p.in
	owner := common.HexToAddress(in.Owner)
	token := d.Token.Address
	// The snapshot admits only exact network, block, sender, address and
	// calldata combinations. A selector alone never establishes coverage.
	view := func(to, signature string, args ...any) bool {
		reads := p.reads
		// An approval prompt checks funds internally without revealing the
		// balance. A percentage requires a direct observation or asset list.
		if p.id == 6 && signature == "balanceOf(address)" {
			reads = p.direct
		}
		tx := callParams{To: to, Data: hexutil.Encode(calldata(signature, args...))}
		if reads[p.key("espace", "eth_call", tx)] {
			return true
		}
		tx.From = in.Owner
		return reads[p.key("espace", "eth_call", tx)]
	}
	scan := p.reads[p.key("scan", "/account/tokens", map[string]string{"account": in.Owner, "limit": "100", "skip": "0"})]
	have["native_balance"] = scan || p.reads[p.key("espace", "eth_getBalance", in.Owner)] || view(multicall, "getEthBalance(address)", owner)
	have["wallet_balances"] = scan
	have["cfx_price_usdt"] = scan && d.USDTPerCFX != ""
	have["token_metadata"] = p.tokens[token] || scan && d.BalanceOf != "" && d.BalanceOf != "0" || view(token, "symbol()") && view(token, "decimals()")
	have["token_balance"] = scan && d.BalanceOf != "" || view(token, "balanceOf(address)", owner)
	have["gas_price"] = p.reads[p.key("espace", "eth_gasPrice")]
	have["standard_pools"] = p.standardPools
	switch p.id {
	case 1:
		have["pool_positions"] = true
		for _, pool := range d.Pools {
			if !view(pool.Address, "userSummary(address)", owner) || !view(pool.Address, "userInterest(address)", owner) {
				have["pool_positions"] = false
			}
		}
	case 2, 11:
		have["token_whitelist"] = true
		for _, t := range d.Tokens {
			if (p.id == 11 || t.Symbol == "USDT0") && !p.tokens[t.Address] {
				have["token_whitelist"] = false
			}
		}
	case 7:
		have["pool_rates"] = true
		for _, pool := range d.Pools {
			if !view(pool.Address, "poolAPY()") {
				have["pool_rates"] = false
			}
		}
		core := func(to, sig string, args ...any) bool {
			return p.reads[p.key("core", "cfx_call", callParams{To: to, Data: hexutil.Encode(calldata(sig, args...))})]
		}
		have["fee_shares"] = view(d.Core.ESpacePool, "userShareRatio()") && core(d.Core.Bridge, "eSpacePoolAddress()") &&
			core(d.Core.Bridge, "poolAddress()") && core(d.Core.Pool, "_userShareRatio(address)", common.HexToAddress(d.Core.Bridge))
	case 8:
		p.history(have)
	case 10:
		have["token_whitelist"] = p.unlisted
	}
	sw, _ := swappi.DeploymentFor(p.chainID)
	wall, _ := wallfreex.DeploymentFor(p.chainID)
	if p.id == 5 || p.id == 6 {
		spender := common.HexToAddress(in.Spender)
		if p.id == 6 {
			spender = wall.Router
		}
		have["allowance"] = view(token, "allowance(address,address)", owner, spender)
	}
	for k := range p.reads {
		var params []callParams
		if k.Method != "eth_call" && k.Method != "eth_estimateGas" || json.Unmarshal([]byte(k.Params), &params) != nil || len(params) != 1 {
			continue
		}
		tx := params[0]
		if tx.From == in.Owner && tx.From != "" {
			if k.Method == "eth_estimateGas" {
				if p.id != 4 || tx.Value != "" {
					have["gas_estimate"] = true
				}
			} else if tx.To == token {
				if strings.HasPrefix(tx.Data, "0xa9059cbb") {
					have["transfer_simulation"] = true
				}
				if strings.HasPrefix(tx.Data, "0x095ea7b3") {
					have["approval_simulation"] = true
				}
			}
		}
		if p.id == 6 || p.id == 12 {
			if tx.To == lower(sw.Router) && strings.HasPrefix(tx.Data, hexutil.Encode(methods["getAmountsOut"].ID)) {
				have["swappi_quote"] = true
			}
			if tx.To == lower(wall.Quoter) && strings.HasPrefix(tx.Data, hexutil.Encode(methods["quoteExactInput"].ID)) {
				have["wallfreex_quote"] = true
			}
		}
	}
	// Both keys were matched against the same immutable block hash.
	have["same_block"] = have["swappi_quote"] && have["wallfreex_quote"]
	return have
}

// Verify the archived swap independently. Apply only successful ordinary
// calls, never the transaction value a second time or a delegatecall's value.
func (p *proofIndex) history(have map[string]bool) {
	hash := p.in.TxHash
	var receipt struct {
		TransactionHash, BlockHash, Status, From, GasFee string
		Logs                                             []struct {
			Address, TransactionHash, BlockHash, Data string
			Topics                                    []string
			Removed                                   bool
		}
	}
	if !p.reads[p.key("espace", "eth_getTransactionReceipt", hash)] || json.Unmarshal(p.data.Receipt, &receipt) != nil ||
		receipt.TransactionHash != hash || receipt.BlockHash != p.hash.Hex() || receipt.Status != "0x1" || !validAddress(receipt.From) {
		return
	}
	fee, err := hexutil.DecodeBig(receipt.GasFee)
	if err != nil || fee.String() != p.expected["gasFee"] {
		return
	}
	have["receipt"] = true
	netToken := new(big.Int)
	const transferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
	account := common.HexToAddress(receipt.From)
	for _, l := range receipt.Logs {
		if l.Removed || !sameAddress(p.expected["token"], l.Address) || len(l.Topics) != 3 || l.Topics[0] != transferTopic {
			continue
		}
		raw, err := hexutil.Decode(l.Data)
		if err != nil || len(raw) != 32 || l.TransactionHash != hash || l.BlockHash != receipt.BlockHash {
			return
		}
		amount := new(big.Int).SetBytes(raw)
		if common.HexToAddress(l.Topics[1]) == account {
			netToken.Sub(netToken, amount)
		}
		if common.HexToAddress(l.Topics[2]) == account {
			netToken.Add(netToken, amount)
		}
	}
	have["transfer_logs"] = netToken.String() == p.expected["netToken"]
	var traces []struct {
		Type, TransactionHash, BlockHash, Error string
		TraceAddress                            []int
		Valid                                   bool
		Result                                  json.RawMessage
		Action                                  struct{ CallType, From, To, Value string }
	}
	if !p.reads[p.key("espace", "trace_transaction", hash)] || json.Unmarshal(p.data.Traces, &traces) != nil {
		return
	}
	// Keep failed subtrees out even if the child trace itself succeeded.
	successful := map[string]bool{}
	for _, tr := range traces {
		if tr.TransactionHash != hash || tr.BlockHash != receipt.BlockHash || tr.TraceAddress == nil {
			return
		}
		path := fmt.Sprint(tr.TraceAddress)
		if _, seen := successful[path]; seen {
			return
		}
		successful[path] = tr.Valid && tr.Error == "" && len(tr.Result) > 0 && string(tr.Result) != "null"
	}
	refund, net := new(big.Int), new(big.Int)
	for _, tr := range traces {
		ok := true
		for i := 0; i <= len(tr.TraceAddress); i++ {
			if !successful[fmt.Sprint(tr.TraceAddress[:i])] {
				ok = false
				break
			}
		}
		a := tr.Action
		if !ok || tr.Type != "call" || a.CallType != "call" {
			continue
		}
		n, err := hexutil.DecodeBig(a.Value)
		if err != nil {
			return
		}
		if sameAddress(a.From, receipt.From) {
			net.Sub(net, n)
		}
		if sameAddress(a.To, receipt.From) {
			net.Add(net, n)
			refund.Add(refund, n)
		}
	}
	have["successful_calls"] = net.String() == p.expected["netCFX"] && refund.String() == p.expected["refundCFX"]
	// get_transaction_status exposes net changes but not the refund.
	// The trace shows it directly. For this swap the original payment
	// and the net change also determine the refund exactly.
	if !p.direct[p.key("espace", "trace_transaction", hash)] {
		var tx struct{ From, Value string }
		if !p.direct[p.key("espace", "eth_getTransactionByHash", hash)] || json.Unmarshal(p.data.Transaction, &tx) != nil || !sameAddress(tx.From, receipt.From) {
			have["successful_calls"] = false
			return
		}
		paid, err := hexutil.DecodeBig(tx.Value)
		have["successful_calls"] = have["successful_calls"] && err == nil && new(big.Int).Add(paid, net).Cmp(refund) == 0
	}
}
