package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

type fakeTransferRPC struct {
	calls               []string
	balance             string
	balances, gasValues []string
	token               string
	transferErr         error
	transferChain       int
	ethCalls            [][]any
	code                string
	gas                 string
	gasPrice            string
	err                 error
	args                map[string][]any
	responses           map[string]json.RawMessage
	blockResponses      map[string]json.RawMessage
	methodErrors        map[string]error
}

func (f *fakeTransferRPC) Call(_ context.Context, chainID int, method string, result any, args ...any) error {
	f.calls = append(f.calls, method)
	if f.args == nil {
		f.args = make(map[string][]any)
	}
	f.args[method] = args
	if f.err != nil {
		return f.err
	}
	if err := f.methodErrors[method]; err != nil {
		return err
	}
	if method == "eth_getBlockByNumber" && len(args) > 0 {
		if tag, ok := args[0].(string); ok {
			if raw, found := f.blockResponses[tag]; found {
				return json.Unmarshal(raw, result)
			}
		}
	}
	if raw, ok := f.responses[method]; ok {
		return json.Unmarshal(raw, result)
	}
	var value string
	switch method {
	case "eth_getBalance":
		value = f.balance
		if len(f.balances) > 0 {
			value, f.balances = f.balances[0], f.balances[1:]
		}
	case "eth_getCode":
		value = f.code
	case "eth_call":
		f.ethCalls = append(f.ethCalls, args)
		tx := args[0].(evmTransaction)
		switch {
		case strings.HasPrefix(tx.Data, "0x70a08231"):
			value = f.token
		case strings.HasPrefix(tx.Data, "0xa9059cbb"):
			f.transferChain = chainID
			if f.transferErr != nil {
				return f.transferErr
			}
			value = common.BigToHash(big.NewInt(1)).Hex()
		default:
			return errors.New("unexpected eth_call")
		}
	case "eth_estimateGas":
		value = f.gas
		if len(f.gasValues) > 0 {
			value, f.gasValues = f.gasValues[0], f.gasValues[1:]
		}
	case "eth_gasPrice":
		value = f.gasPrice
	default:
		return errors.New("unexpected method " + method)
	}
	target, ok := result.(*string)
	if !ok {
		return errors.New("result must be *string")
	}
	*target = value
	return nil
}

func setRPCResponse(t *testing.T, source *fakeTransferRPC, method string, value any) {
	t.Helper()
	if source.responses == nil {
		source.responses = make(map[string]json.RawMessage)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	source.responses[method] = raw
}

func setRPCBlockResponse(t *testing.T, source *fakeTransferRPC, tag string, value any) {
	t.Helper()
	if source.blockResponses == nil {
		source.blockResponses = make(map[string]json.RawMessage)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	source.blockResponses[tag] = raw
}

func TestGetTransactionStatusReturnsNotFoundAndResubmissionAdvice(t *testing.T) {
	source := &fakeTransferRPC{}
	setRPCResponse(t, source, "eth_getTransactionReceipt", nil)
	setRPCResponse(t, source, "eth_getTransactionByHash", nil)
	service := NewTransferService(source)

	status, err := service.GetTransactionStatus(context.Background(), MainnetChainID, common.HexToHash("0x1234"))
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != "not_found" || !status.ResubmissionRecommended || len(source.calls) != 2 {
		t.Fatalf("unexpected not-found status: %+v, calls=%v", status, source.calls)
	}
}

func TestGetTransactionStatusTreatsZeroHashAsNotFound(t *testing.T) {
	source := &fakeTransferRPC{}
	setRPCResponse(t, source, "eth_getTransactionReceipt", nil)
	setRPCResponse(t, source, "eth_getTransactionByHash", nil)
	service := NewTransferService(source)

	status, err := service.GetTransactionStatus(context.Background(), MainnetChainID, common.Hash{})
	if err != nil || status.Status != "not_found" {
		t.Fatalf("got %+v, %v, want not_found", status, err)
	}
}

func TestGetTransactionStatusReturnsPendingWhenTransactionHasNoReceipt(t *testing.T) {
	source := &fakeTransferRPC{}
	setRPCResponse(t, source, "eth_getTransactionReceipt", nil)
	setRPCResponse(t, source, "eth_getTransactionByHash", map[string]any{"hash": statusHash, "from": statusSender, "blockNumber": nil})
	service := NewTransferService(source)

	status, err := service.GetTransactionStatus(context.Background(), TestnetChainID, common.HexToHash("0x1234"))
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != "pending" || status.Confirmations != 0 || status.SafeStatus != "not_applicable" || status.FinalizedStatus != "not_applicable" {
		t.Fatalf("unexpected pending status: %+v", status)
	}
}

func TestGetTransactionStatusReportsExecutionAndConfirmations(t *testing.T) {
	source := &fakeTransferRPC{}
	setRPCResponse(t, source, "eth_getTransactionReceipt", statusReceipt("0x1"))
	setRPCResponse(t, source, "eth_getTransactionByHash", statusTransaction())
	setRPCResponse(t, source, "eth_blockNumber", "0x12")
	setRPCBlockResponse(t, source, "safe", map[string]any{"number": "0x11"})
	setRPCBlockResponse(t, source, "finalized", map[string]any{"number": "0xf"})
	service := NewTransferService(source)

	status, err := service.GetTransactionStatus(context.Background(), MainnetChainID, common.HexToHash("0x1234"))
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != "executed" || status.BlockNumber != "16" || status.Confirmations != 3 || status.SafeStatus != "safe" || status.FinalizedStatus != "not_finalized" {
		t.Fatalf("unexpected executed status: %+v", status)
	}
}

func TestGetTransactionStatusReportsFailedReceipt(t *testing.T) {
	source := &fakeTransferRPC{}
	setRPCResponse(t, source, "eth_getTransactionReceipt", statusReceipt("0x0"))
	setRPCResponse(t, source, "eth_blockNumber", "0x10")
	setRPCBlockResponse(t, source, "safe", map[string]any{"number": "0x10"})
	setRPCBlockResponse(t, source, "finalized", map[string]any{"number": "0x10"})
	service := NewTransferService(source)

	status, err := service.GetTransactionStatus(context.Background(), MainnetChainID, common.HexToHash("0x1234"))
	if err != nil {
		t.Fatal(err)
	}
	if status.Status != "failed" || status.Confirmations != 1 {
		t.Fatalf("unexpected failed status: %+v", status)
	}
}

func TestPrepareERC20TransferBuildsStandardTransferRequest(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100000", token: common.BigToHash(big.NewInt(8192)).Hex(), code: "0x6000", gas: "0xea60", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")

	preparation, err := service.PrepareERC20Transfer(context.Background(), MainnetChainID, from, to, token, big.NewInt(1000))
	if err != nil {
		t.Fatal(err)
	}
	if preparation.AssetKind != "erc20" || preparation.Token != token.Hex() || preparation.Amount != "1000" {
		t.Fatalf("unexpected asset or amount: %+v", preparation)
	}
	if preparation.FeeEstimate.ReservedFee != "144000" {
		t.Fatalf("unexpected fee estimate: %+v", preparation.FeeEstimate)
	}
	if len(preparation.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %+v", preparation.WalletRequest)
	}
	transaction := preparation.WalletRequest.Params[0]
	if transaction.From != from.Hex() || transaction.To != token.Hex() || transaction.Value != "" || !strings.HasPrefix(transaction.Data, "0xa9059cbb") {
		t.Fatalf("unexpected ERC-20 transaction: %+v", transaction)
	}
	if strings.Join(source.calls, ",") != "eth_getCode,eth_call,eth_call,eth_estimateGas,eth_gasPrice,eth_getBalance" {
		t.Fatal(source.calls)
	}
	expected := evmTransaction{From: from.Hex(), To: token.Hex(), Data: "0xa9059cbb" + strings.Repeat("0", 24) + to.Hex()[2:] + strings.Repeat("0", 61) + "3e8"}
	if source.transferChain != 1030 || source.ethCalls[1][1] != "latest" || source.ethCalls[1][0] != expected ||
		source.args["eth_estimateGas"][0] != expected || transaction.Data != expected.Data {
		t.Fatal("simulation, estimate and wallet must use the same transfer", source.ethCalls, transaction)
	}
}

func TestTransferSimulationTimeout(t *testing.T) {
	s := &fakeTransferRPC{code: "0x6000", token: common.BigToHash(big.NewInt(1)).Hex(), transferErr: context.DeadlineExceeded}
	_, from, token, to := approvalFixture()
	out, err := NewTransferService(s).PrepareERC20Transfer(t.Context(), 71, from, to, token, big.NewInt(1))
	if err == nil || !strings.Contains(PublicPreparationError(err).Error(), "simulation") || len(out.WalletRequest.Params) != 0 ||
		s.transferChain != 71 || len(s.calls) != 3 {
		t.Fatal(err, s.calls)
	}
}

func TestPrepareERC20TransferRejectsMalformedBalance(t *testing.T) {
	for _, raw := range []string{"0x2000", "0x" + strings.Repeat("00", 31) + "2000"} {
		source := &fakeTransferRPC{balance: "0x100000", token: raw, code: "0x6000", gas: "0xea60", gasPrice: "0x2"}
		got, err := NewTransferService(source).PrepareERC20Transfer(t.Context(), 71, common.HexToAddress("0x1"), common.HexToAddress("0x2"), common.HexToAddress("0x3"), big.NewInt(1000))
		if err == nil || !strings.Contains(err.Error(), "balance") || len(got.WalletRequest.Params) != 0 {
			t.Errorf("malformed balance returned %d requests, err=%v", len(got.WalletRequest.Params), err)
		}
	}
}

func TestPrepareERC20TransferRejectsInsufficientTokenBalance(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100000", token: common.BigToHash(big.NewInt(999)).Hex(), code: "0x6000", gas: "0xea60", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")

	_, err := service.PrepareERC20Transfer(context.Background(), MainnetChainID, from, to, token, big.NewInt(1000))
	if err == nil || !strings.Contains(err.Error(), token.Hex()) || !strings.Contains(err.Error(), "1 minimum unit") || strings.Join(source.calls, ",") != "eth_getCode,eth_call" {
		t.Fatalf("got %v, want insufficient ERC-20 balance", err)
	}
}

func TestPrepareERC20TransferRejectsNonContract(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100000", token: common.BigToHash(big.NewInt(8192)).Hex(), code: "0x", gas: "0xea60", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")
	token := common.HexToAddress("0x3333333333333333333333333333333333333333")

	_, err := service.PrepareERC20Transfer(context.Background(), MainnetChainID, from, to, token, big.NewInt(1000))
	if err == nil || !strings.Contains(err.Error(), "token contract") {
		t.Fatalf("got %v, want token contract error", err)
	}
}

func TestPrepareCFXTransferBuildsWalletRequest(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x186a0", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	preparation, err := service.PrepareCFXTransfer(context.Background(), MainnetChainID, from, to, big.NewInt(1000))
	if err != nil {
		t.Fatal(err)
	}
	if preparation.WalletRequest.Method != "eth_sendTransaction" || len(preparation.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %+v", preparation.WalletRequest)
	}
	transaction := preparation.WalletRequest.Params[0]
	if transaction.From != from.Hex() || transaction.To != to.Hex() || transaction.Value != "0x3e8" || transaction.Data != "" {
		t.Fatalf("unexpected transaction: %+v", transaction)
	}
	if preparation.Amount != "1000" || preparation.FeeEstimate.ReservedFee != "50400" {
		t.Fatalf("unexpected amount or fee: %+v", preparation)
	}
	if len(source.calls) != 3 || source.calls[0] != "eth_getBalance" || source.calls[1] != "eth_estimateGas" || source.calls[2] != "eth_gasPrice" {
		t.Fatalf("unexpected RPC calls: %v", source.calls)
	}
}

func TestPrepareCFXTransferRejectsInsufficientBalance(t *testing.T) {
	source := &fakeTransferRPC{balance: "0x100", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	_, err := service.PrepareCFXTransfer(context.Background(), MainnetChainID, from, to, big.NewInt(1000))
	if err == nil || !strings.Contains(err.Error(), "744 Drip") {
		t.Fatalf("got %v, want insufficient CFX balance", err)
	}
}

func TestPrepareCFXTransferAllReservesFeeAndDelegatesExactPreparation(t *testing.T) {
	source := &fakeTransferRPC{balance: "0xf4240", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	preparation, err := service.PrepareCFXTransferAll(context.Background(), MainnetChainID, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if preparation.Requested != "all" || preparation.Amount != "949600" {
		t.Fatalf("unexpected all-transfer amounts: %+v", preparation)
	}
	if preparation.WalletRequest.Params[0].Value != "0xe7d60" {
		t.Fatalf("unexpected wallet value: %+v", preparation.WalletRequest.Params[0])
	}
	if len(source.calls) != 8 {
		t.Fatalf("all transfer must calculate and revalidate exact amount, calls=%v", source.calls)
	}
}

func TestPrepareCFXTransferAllRejectsBalanceThatCannotCoverFee(t *testing.T) {
	source := &fakeTransferRPC{balance: "0xc350", gas: "0x5208", gasPrice: "0x2"}
	service := NewTransferService(source)
	from := common.HexToAddress("0x1111111111111111111111111111111111111111")
	to := common.HexToAddress("0x2222222222222222222222222222222222222222")

	_, err := service.PrepareCFXTransferAll(context.Background(), MainnetChainID, from, to)
	if err == nil || !strings.Contains(err.Error(), "400 Drip") {
		t.Fatalf("got %v, want insufficient CFX balance", err)
	}
}

func TestPrepareCFXTransferRejectsInvalidArgumentsBeforeRPC(t *testing.T) {
	for _, tc := range []struct {
		name  string
		chain int
		from  common.Address
		to    common.Address
		value *big.Int
		want  string
	}{
		{"unsupported chain", 1, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1), "unsupported chainId"},
		{"zero sender", MainnetChainID, common.Address{}, common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(1), "sender address"},
		{"zero recipient", MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.Address{}, big.NewInt(1), "recipient address"},
		{"nil value", MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), nil, "amount"},
		{"negative value", MainnetChainID, common.HexToAddress("0x1111111111111111111111111111111111111111"), common.HexToAddress("0x2222222222222222222222222222222222222222"), big.NewInt(-1), "amount"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := &fakeTransferRPC{balance: "0x100000", gas: "0x5208", gasPrice: "0x2"}
			_, err := NewTransferService(source).PrepareCFXTransfer(context.Background(), tc.chain, tc.from, tc.to, tc.value)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
			if len(source.calls) != 0 {
				t.Fatalf("invalid arguments must not call RPC, got %v", source.calls)
			}
		})
	}
}

func TestTransferCFXShortfalls(t *testing.T) {
	from, to := common.HexToAddress("0x1"), common.HexToAddress("0x2")
	for _, tc := range []struct {
		balance, hint, gap string
		calls              int
	}{
		{"0x5a", "excluding", "10 Drip", 1},
		{"0x69", "network fee", "3 Drip", 3},
		{"0x6c", "", "", 3},
	} {
		s := &fakeTransferRPC{balance: tc.balance, gas: "0x3", gasPrice: "0x2"}
		out, err := NewTransferService(s).PrepareCFXTransfer(t.Context(), 1030, from, to, big.NewInt(100))
		if tc.gap == "" {
			if err != nil || out.Amount != "100" || out.FeeEstimate.ReservedFee != "8" {
				t.Fatal(out, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.hint) || !strings.Contains(err.Error(), tc.gap) || out.WalletRequest.Method != "" {
			t.Errorf("balance %s: %v %v", tc.balance, err, out)
		}
		if len(s.calls) != tc.calls || s.calls[0] != "eth_getBalance" {
			t.Errorf("balance %s: %v", tc.balance, s.calls)
		}
	}
}

func TestTransferAllRechecksFeeBoundary(t *testing.T) {
	for _, tc := range []struct {
		name          string
		balances, gas []string
		want          string
	}{
		{"initial exact", []string{"0x8"}, nil, "no CFX"},
		{"initial below", []string{"0x5"}, nil, "3 Drip"},
		{"candidate exact", []string{"0xc"}, []string{"0x3", "0x5"}, "no CFX"},
		{"candidate below", []string{"0xb"}, []string{"0x3", "0x5"}, "1 Drip"},
		{"final exact", []string{"0x64", "0x8"}, nil, "no CFX"},
		{"final below", []string{"0x64", "0x3"}, nil, "5 Drip"},
		{"final gas change", []string{"0xc", "0xc"}, []string{"0x3", "0x3", "0x5"}, "no CFX"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &fakeTransferRPC{balances: tc.balances, gas: "0x3", gasValues: tc.gas, gasPrice: "0x2"}
			out, err := NewTransferService(s).PrepareCFXTransferAll(t.Context(), 71, common.HexToAddress("0x1"), common.HexToAddress("0x2"))
			if err == nil || !strings.Contains(err.Error(), tc.want) || out.WalletRequest.Method != "" {
				t.Fatal(out, err)
			}
		})
	}
}

func TestTransferERC20FeeAndContract(t *testing.T) {
	from, to, token := common.HexToAddress("0x1"), common.HexToAddress("0x2"), common.HexToAddress("0x3")
	large := new(big.Int).Lsh(big.NewInt(1), 80)
	for _, tc := range []struct{ code, amount, want string }{
		{"0x", "1", "no token contract"},
		{"", "1", "read token contract"},
		{"0xz", "1", "read token contract"},
		{"0x60", "1208925819614629174706191", "15 minimum units"},
		{"0x60", "1", "3 Drip"},
	} {
		s := &fakeTransferRPC{code: tc.code, token: common.BigToHash(large).Hex(), balance: "0x5", gas: "0x3", gasPrice: "0x2"}
		amount, _ := new(big.Int).SetString(tc.amount, 10)
		out, err := NewTransferService(s).PrepareERC20Transfer(t.Context(), 71, from, to, token, amount)
		if err == nil || !strings.Contains(err.Error(), tc.want) || out.WalletRequest.Method != "" {
			t.Errorf("%v: %v", tc, err)
		}
	}
}
