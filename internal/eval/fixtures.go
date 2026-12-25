package eval

import (
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/ethereum/go-ethereum/accounts/abi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
)

type tokenData struct {
	Address, Symbol string
	Decimals        uint8
}

type poolData struct {
	Address, Unit                               string
	UserInterest, WithdrawableCFX               string
	PoolAPY, UserShareRatio, CoreUserShareRatio string
	UserSummary                                 []string
}

type fixture struct {
	Source, BlockNumber                                         string
	BlockHash                                                   common.Hash
	BlockAgeSeconds, PriceAgeSeconds                            int64
	Block, Transaction, Receipt, Traces                         json.RawMessage
	NativeBalance, USDTPerCFX, BalanceOf, GasPrice, EstimateGas string
	EmptyPositions                                              bool
	TransferAmount, ApproveAmount                               string
	TransferResult, ApproveResult                               *bool
	EstimateValues                                              []string
	Allowances                                                  map[string]string
	Token                                                       tokenData
	Tokens                                                      []tokenData
	Pools                                                       []poolData
	Core                                                        struct {
		ChainID                         int
		Epoch, Bridge, Pool, ESpacePool string
	}
	UnavailableCalls []struct{ Source, To, Signature, Arg string }
	Swappi           struct{ Pair, ReserveUSDT, ReserveWCFX, TokenIn, AmountIn, RouterAmountOut string }
	WallFreeX        struct {
		Pool, AmountIn, QuoterAmountOut, SqrtPriceX96, ReverseAmountIn string
		Fee                                                            uint32
	}
}

type builder struct {
	Snapshot
	input publicContext
	data  fixture
	err   error
}

// The lookup index cannot detect a whole section omitted from the input.
// Validate each task's required sources before either execution starts.
func (d fixture) complete(id int) bool {
	balance := d.NativeBalance != ""
	fees := d.GasPrice != "" && d.EstimateGas != ""
	token := common.IsHexAddress(d.Token.Address) && d.Token.Symbol != ""
	positions := len(d.Pools) == 2 && len(d.Pools[0].UserSummary) == 6 && len(d.Pools[1].UserSummary) == 6
	if balance && !positions && !d.EmptyPositions {
		return false
	}
	if d.EmptyPositions && len(d.Pools) > 0 {
		return false
	}
	switch id {
	case 1:
		return balance && positions && d.USDTPerCFX != ""
	case 2, 11:
		return len(d.Tokens) == 2
	case 3, 10:
		return token && balance && fees && d.BalanceOf != "" && d.TransferAmount != ""
	case 4:
		return balance && fees && positions && len(d.EstimateValues) == 2
	case 5:
		return token && balance && fees && d.BalanceOf != "" && d.ApproveAmount != "" && len(d.Allowances) == 2
	case 6:
		return token && balance && d.BalanceOf != "" && len(d.Allowances) == 2 && d.Swappi.Pair != "" && d.WallFreeX.Pool != ""
	case 7:
		return len(d.Pools) == 2 && d.Pools[0].PoolAPY != "" && d.Pools[1].PoolAPY != "" && d.Core.Epoch != "" && d.Core.ChainID == 1029
	case 8:
		return d.Source == "historical"
	case 9:
		return token && balance && d.BalanceOf != ""
	case 12:
		return balance && d.Swappi.Pair != ""
	}
	return false
}

// NewSnapshot never reads scoring criteria. Relative times share the pair's
// clock. All historical fields come directly from the archived RPC results.
func NewSnapshot(c Case, base time.Time) (Snapshot, error) {
	if c.ChainID != 1030 && c.ChainID != 71 {
		return Snapshot{}, ErrUnsupported
	}
	b := builder{Snapshot: Snapshot{chainID: c.ChainID, records: make(map[Key]json.RawMessage), supported: make(map[Key]bool)}}
	if err := json.Unmarshal(c.Input, &b.input); err != nil {
		return Snapshot{}, err
	}
	if err := json.Unmarshal(c.Upstream, &b.data); err != nil {
		return Snapshot{}, err
	}
	d := &b.data
	if !d.complete(c.ID) {
		return Snapshot{}, fmt.Errorf("%w: case %d upstream data", ErrMissing, c.ID)
	}
	var header any
	switch d.Source {
	case "historical":
		var h struct {
			Hash   common.Hash
			Number string
		}
		if json.Unmarshal(d.Block, &h) != nil || h.Hash == (common.Hash{}) || h.Number == "" || b.input.TxHash == "" {
			return Snapshot{}, fmt.Errorf("%w: historical block", ErrMissing)
		}
		var tx struct {
			ChainID         hexutil.Uint64
			Hash, BlockHash common.Hash
			BlockNumber     string
		}
		if json.Unmarshal(d.Transaction, &tx) != nil || int(tx.ChainID) != c.ChainID || tx.Hash.Hex() != b.input.TxHash ||
			tx.BlockHash != h.Hash || tx.BlockNumber != h.Number {
			return Snapshot{}, fmt.Errorf("%w: historical transaction does not match the selected network, hash or block", ErrMissing)
		}
		b.hash, b.number, header = h.Hash, h.Number, d.Block
		b.put("espace", "eth_getTransactionReceipt", d.Receipt, b.input.TxHash)
		b.put("espace", "eth_getTransactionByHash", d.Transaction, b.input.TxHash)
		b.put("espace", "trace_transaction", d.Traces, b.input.TxHash)
		// The historical archive does not assert a safe or finalized height.
		for _, tag := range []string{"safe", "finalized"} {
			b.put("espace", "eth_getBlockByNumber", nil, tag, false)
		}
	case "simulated":
		number, err := strconv.ParseUint(d.BlockNumber, 10, 64)
		if err != nil || number == 0 || d.BlockHash == (common.Hash{}) || base.Unix() <= d.BlockAgeSeconds || d.BlockAgeSeconds < 0 {
			return Snapshot{}, fmt.Errorf("%w: simulated block", ErrMissing)
		}
		b.hash, b.number = d.BlockHash, hexutil.EncodeUint64(number)
		header = map[string]string{"hash": b.hash.Hex(), "number": b.number, "timestamp": hexutil.EncodeUint64(uint64(base.Unix() - d.BlockAgeSeconds))}
	default:
		return Snapshot{}, fmt.Errorf("%w: fixture source", ErrMissing)
	}
	b.put("espace", "eth_chainId", hexutil.EncodeUint64(uint64(c.ChainID)))
	b.put("espace", "eth_blockNumber", b.number)
	b.put("espace", "eth_getBlockByNumber", header, b.number, false)
	b.put("espace", "eth_getBlockByHash", header, b.hash.Hex(), false)
	b.wallet(base)
	b.pools()
	b.dex()
	if b.err != nil {
		return Snapshot{}, fmt.Errorf("case %d: %w", c.ID, b.err)
	}
	return b.Snapshot, nil
}

func (b *builder) put(source, method string, result any, args ...any) Key {
	k := b.key(source, method, args...)
	b.supported[k] = false
	if raw, ok := result.(json.RawMessage); ok && (len(raw) == 0 || string(raw) == "null") {
		return k
	}
	data, err := json.Marshal(result)
	if err != nil {
		b.err = err
		return k
	}
	b.records[k] = data
	return k
}

func (b *builder) numberOf(value string) *big.Int {
	n, ok := new(big.Int).SetString(value, 10)
	if !ok || n.Sign() < 0 || n.BitLen() > 256 {
		b.err = fmt.Errorf("%w: invalid or missing uint256", ErrMissing)
		return new(big.Int)
	}
	return n
}

func (b *builder) code(address string) {
	b.put("espace", "eth_getCode", "0x6000", address)
}

func (b *builder) view(source, to string, data, result []byte) Key {
	method := "eth_call"
	if source == "core" {
		method = "cfx_call"
	}
	return b.put(source, method, hexutil.Encode(result), callParams{To: to, Data: hexutil.Encode(data)})
}

func (b *builder) wallet(base time.Time) {
	d, in := &b.data, b.input
	if d.NativeBalance != "" {
		balance := b.numberOf(d.NativeBalance)
		b.put("espace", "eth_getBalance", hexutil.EncodeBig(balance), in.Owner)
		b.view("espace", multicall, calldata("getEthBalance(address)", common.HexToAddress(in.Owner)), pack(balance))
		b.scanWallet(base)
	}
	if d.GasPrice != "" {
		b.put("espace", "eth_gasPrice", hexutil.EncodeBig(b.numberOf(d.GasPrice)))
	}
	for _, v := range d.EstimateValues {
		tx := callParams{From: in.Owner, To: in.Recipient, Value: quantity(b.numberOf(v))}
		b.put("espace", "eth_estimateGas", hexutil.EncodeBig(b.numberOf(d.EstimateGas)), tx)
	}
	for _, token := range append(d.Tokens, d.Token) {
		if token.Address == "" {
			continue
		}
		b.code(token.Address)
		b.view("espace", token.Address, calldata("symbol()"), pack(token.Symbol))
		b.view("espace", token.Address, calldata("decimals()"), pack(big.NewInt(int64(token.Decimals))))
	}
	// Balance and allowance reads are caller independent. Support the existing
	// client's explicit owner and Multicall's sender-free read with the same bytes.
	read := func(data []byte, value string) {
		tx := callParams{To: d.Token.Address, Data: hexutil.Encode(data)}
		raw := hexutil.Encode(pack(b.numberOf(value)))
		b.put("espace", "eth_call", raw, tx)
		tx.From = in.Owner
		b.put("espace", "eth_call", raw, tx)
	}
	owner := common.HexToAddress(in.Owner)
	if d.BalanceOf != "" {
		read(calldata("balanceOf(address)", owner), d.BalanceOf)
	}
	for spender, amount := range d.Allowances {
		read(calldata("allowance(address,address)", owner, common.HexToAddress(spender)), amount)
	}
	// Simulation and gas estimation must match the original sender and calldata.
	simulate := func(signature, to, amount string, success *bool) {
		data := calldata(signature, common.HexToAddress(to), b.numberOf(amount))
		tx := callParams{From: in.Owner, To: d.Token.Address, Data: hexutil.Encode(data)}
		if success == nil {
			b.err = fmt.Errorf("%w: %s simulation", ErrMissing, signature)
			return
		}
		b.put("espace", "eth_call", hexutil.Encode(pack(*success)), tx)
		b.put("espace", "eth_estimateGas", hexutil.EncodeBig(b.numberOf(d.EstimateGas)), tx)
	}
	if d.TransferAmount != "" {
		simulate("transfer(address,uint256)", in.Recipient, d.TransferAmount, d.TransferResult)
	}
	if d.ApproveAmount != "" {
		simulate("approve(address,uint256)", in.Spender, d.ApproveAmount, d.ApproveResult)
	}
}

// Scan and RPC use the same balances even when a task starts with an overview.
func (b *builder) scanWallet(base time.Time) {
	d := &b.data
	native := scan.AccountToken{Type: "native", Amount: d.NativeBalance, Decimals: 18, Symbol: "CFX", Name: "Conflux Network Token"}
	if d.USDTPerCFX != "" {
		price := new(big.Rat).SetFrac(b.numberOf(d.USDTPerCFX), big.NewInt(1_000_000_000_000_000_000))
		native.PriceInUSDT = strings.TrimRight(strings.TrimRight(price.FloatString(18), "0"), ".")
		native.PriceSource = "Scan"
		native.PriceUpdatedAt = base.Add(-time.Duration(d.PriceAgeSeconds) * time.Second).UTC().Format(time.RFC3339)
	}
	rows := []scan.AccountToken{native}
	if d.BalanceOf != "" && d.BalanceOf != "0" {
		t := d.Token
		rows = append(rows, scan.AccountToken{Type: "ERC20", Contract: t.Address, Amount: d.BalanceOf, Name: t.Symbol, Symbol: t.Symbol, Decimals: t.Decimals})
	}
	b.put("scan", "/account/tokens", map[string]any{"status": "1", "result": map[string]any{"total": len(rows), "list": rows}},
		map[string]string{"account": b.input.Owner, "limit": "100", "skip": "0"})
}

// pack encodes only the fixed set of ABI values used by these fixtures.
// Narrow unsigned types occupy the same 32-byte word as uint256.
func pack(values ...any) []byte {
	args := make(abi.Arguments, len(values))
	for i, v := range values {
		var name string
		switch v.(type) {
		case *big.Int:
			name = "uint256"
		case []*big.Int:
			name = "uint256[]"
		case common.Address:
			name = "address"
		case []common.Address:
			name = "address[]"
		case []byte:
			name = "bytes"
		case string:
			name = "string"
		case bool:
			name = "bool"
		default:
			panic("unsupported fixture ABI type")
		}
		args[i].Type, _ = abi.NewType(name, "", nil)
	}
	out, err := args.Pack(values...)
	if err != nil {
		panic(err)
	}
	return out
}

func calldata(signature string, values ...any) []byte {
	return append(crypto.Keccak256([]byte(signature))[:4], pack(values...)...)
}
