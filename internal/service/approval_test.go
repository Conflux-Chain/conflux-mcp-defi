package service

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

type fakeApprovalRPC struct {
	calls          []string
	code           string
	allowance      string
	gas            string
	gasPrice       string
	balance        string
	methodErrors   map[string]error
	responses      map[string]json.RawMessage
	estimateCalls  int
	estimateErrors []error
	estimateValues []string
	args           map[string][][]any
}

func (f *fakeApprovalRPC) Call(_ context.Context, _ int, method string, result any, args ...any) error {
	f.calls = append(f.calls, method)
	if f.args == nil {
		f.args = make(map[string][][]any)
	}
	f.args[method] = append(f.args[method], args)
	if f.methodErrors != nil {
		if err := f.methodErrors[method]; err != nil {
			return err
		}
	}
	if method == "eth_estimateGas" {
		index := f.estimateCalls
		f.estimateCalls++
		if index < len(f.estimateErrors) && f.estimateErrors[index] != nil {
			return f.estimateErrors[index]
		}
	}
	if f.responses != nil {
		if raw, ok := f.responses[method]; ok {
			return json.Unmarshal(raw, result)
		}
	}
	value := ""
	switch method {
	case "eth_getCode":
		value = f.code
	case "eth_call":
		value = f.allowance
	case "eth_estimateGas":
		value = f.gas
		if index := f.estimateCalls - 1; index < len(f.estimateValues) && f.estimateValues[index] != "" {
			value = f.estimateValues[index]
		}
	case "eth_gasPrice":
		value = f.gasPrice
	case "eth_getBalance":
		value = f.balance
	default:
		return errors.New("unexpected RPC method " + method)
	}
	target, ok := result.(*string)
	if !ok {
		return errors.New("result must be *string")
	}
	*target = value
	return nil
}

func approvalFixture() (*fakeApprovalRPC, common.Address, common.Address, common.Address) {
	return &fakeApprovalRPC{code: "0x6000", allowance: common.BigToHash(big.NewInt(42)).Hex(), gas: "0xea60", gasPrice: "0x2", balance: "0x100000"},
		common.HexToAddress("0x1111111111111111111111111111111111111111"),
		common.HexToAddress("0x2222222222222222222222222222222222222222"),
		common.HexToAddress("0x3333333333333333333333333333333333333333")
}

func TestGetERC20AllowanceReadsAllowance(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	got, err := NewApprovalService(source).GetERC20Allowance(context.Background(), MainnetChainID, owner, token, spender)
	if err != nil {
		t.Fatal(err)
	}
	if got.Allowance != "42" || got.Owner != owner.Hex() || got.Token != token.Hex() || got.Spender != spender.Hex() || got.QueriedAt == "" {
		t.Fatalf("unexpected allowance: %+v", got)
	}
	if strings.Join(source.calls, ",") != "eth_getCode,eth_call" {
		t.Fatalf("unexpected RPC call order: %v", source.calls)
	}
	call := source.args["eth_call"][0][0].(evmTransaction)
	decoded, err := hexutil.Decode(call.Data)
	if err != nil {
		t.Fatal(err)
	}
	values, err := erc20ABI.Methods["allowance"].Inputs.Unpack(decoded[4:])
	if err != nil || len(values) != 2 || values[0].(common.Address) != owner || values[1].(common.Address) != spender {
		t.Fatalf("allowance calldata does not contain owner/spender: %v, %v", values, err)
	}
}

func TestPrepareERC20ApprovalBuildsApproveRequest(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	got, err := NewApprovalService(source).PrepareERC20Approval(context.Background(), MainnetChainID, owner, token, spender, big.NewInt(1000))
	if err != nil {
		t.Fatal(err)
	}
	if got.CurrentAllowance != "42" || got.TargetAllowance != "1000" || got.FeeEstimate.ReservedFee != "144000" {
		t.Fatalf("unexpected preparation: %+v", got)
	}
	if strings.Join(source.calls, ",") != "eth_getCode,eth_call,eth_estimateGas,eth_gasPrice,eth_getBalance" {
		t.Fatalf("unexpected RPC call order: %v", source.calls)
	}
	if got.WalletRequest.Method != "eth_sendTransaction" || len(got.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %+v", got.WalletRequest)
	}
	tx := got.WalletRequest.Params[0]
	if tx.From != owner.Hex() || tx.To != token.Hex() || tx.Value != "" || !strings.HasPrefix(tx.Data, "0x095ea7b3") {
		t.Fatalf("unexpected approval transaction: %+v", tx)
	}
	decoded, err := hexutil.Decode(tx.Data)
	if err != nil {
		t.Fatal(err)
	}
	values, err := erc20ABI.Methods["approve"].Inputs.Unpack(decoded[4:])
	if err != nil || len(values) != 2 || values[0].(common.Address) != spender || values[1].(*big.Int).Cmp(big.NewInt(1000)) != 0 {
		t.Fatalf("approve calldata does not contain spender/amount: %v, %v", values, err)
	}
}

func TestPrepareERC20ApprovalAllowsZeroWithoutTokenBalance(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	source.allowance = common.Hash{}.Hex()
	got, err := NewApprovalService(source).PrepareERC20Approval(context.Background(), MainnetChainID, owner, token, spender, big.NewInt(0))
	if err != nil {
		t.Fatal(err)
	}
	if got.TargetAllowance != "0" || !strings.HasPrefix(got.WalletRequest.Params[0].Data, "0x095ea7b3") || !strings.HasSuffix(got.WalletRequest.Params[0].Data, strings.Repeat("0", 64)) {
		t.Fatalf("unexpected zero approval: %+v", got)
	}
	if calls := source.args["eth_call"]; len(calls) != 1 || !strings.HasPrefix(calls[0][0].(evmTransaction).Data, "0xdd62ed3e") {
		t.Fatal("expected only allowance", calls)
	}
}

func TestPrepareERC20ApprovalRejectsMalformedAllowance(t *testing.T) {
	for _, raw := range []string{"0x2a", "0x" + strings.Repeat("00", 32) + "2a"} {
		source, owner, token, spender := approvalFixture()
		source.allowance = raw
		got, err := NewApprovalService(source).PrepareERC20Approval(t.Context(), 71, owner, token, spender, big.NewInt(1000))
		if err == nil || !strings.Contains(err.Error(), "allowance") || len(got.WalletRequest.Params) != 0 {
			t.Errorf("malformed allowance returned %d requests, err=%v", len(got.WalletRequest.Params), err)
		}
	}
}

func TestPrepareERC20ApprovalReportsResetRequired(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	source.estimateErrors = []error{errors.New("execution reverted"), nil}
	_, err := NewApprovalService(source).PrepareERC20Approval(context.Background(), MainnetChainID, owner, token, spender, big.NewInt(1000))
	if err == nil || err.Error() != "allowance must be reset to zero before setting a new non-zero amount" {
		t.Fatalf("got %v, want reset-required error", err)
	}
	if strings.Join(source.calls, ",") != "eth_getCode,eth_call,eth_estimateGas,eth_estimateGas" {
		t.Fatalf("unexpected reset probe sequence: %v", source.calls)
	}
}

func TestPrepareERC20ApprovalProbesZeroAfterMalformedTargetGas(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	source.estimateValues = []string{"0x", "0x5208"}
	_, err := NewApprovalService(source).PrepareERC20Approval(context.Background(), MainnetChainID, owner, token, spender, big.NewInt(1000))
	if err == nil || err.Error() != "allowance must be reset to zero before setting a new non-zero amount" {
		t.Fatalf("got %v, want reset-required error", err)
	}
	if len(source.args["eth_estimateGas"]) != 2 {
		t.Fatalf("expected target and zero gas estimates, got %d", len(source.args["eth_estimateGas"]))
	}
	first := source.args["eth_estimateGas"][0][0].(evmTransaction)
	second := source.args["eth_estimateGas"][1][0].(evmTransaction)
	if first.Data == second.Data || !strings.HasSuffix(second.Data, strings.Repeat("0", 64)) {
		t.Fatalf("zero probe did not use approve(0): first=%s second=%s", first.Data, second.Data)
	}
}

func TestApprovalRejectsMalformedTokenCode(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	source.code = "not-bytecode"
	_, err := NewApprovalService(source).GetERC20Allowance(context.Background(), MainnetChainID, owner, token, spender)
	if err == nil || !strings.Contains(err.Error(), "read token contract") {
		t.Fatalf("got %v, want sanitized malformed code error", err)
	}
}

func TestApprovalRejectsZeroAddressesAndNegativeAmount(t *testing.T) {
	source, owner, token, spender := approvalFixture()
	service := NewApprovalService(source)
	cases := []struct {
		name                  string
		owner, token, spender common.Address
		amount                *big.Int
		want                  string
	}{
		{"zero owner", common.Address{}, token, spender, big.NewInt(1), "owner address"},
		{"zero token", owner, common.Address{}, spender, big.NewInt(1), "token address"},
		{"zero spender", owner, token, common.Address{}, big.NewInt(1), "spender address"},
		{"negative amount", owner, token, spender, big.NewInt(-1), "non-negative integer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := service.PrepareERC20Approval(context.Background(), MainnetChainID, tc.owner, tc.token, tc.spender, tc.amount)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestERC20ApprovalEncodingUsesStandardSelector(t *testing.T) {
	spender := common.HexToAddress("0x3333333333333333333333333333333333333333")
	data, err := encodeERC20Approve(spender, big.NewInt(1))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(data, "0x095ea7b3") {
		t.Fatalf("unexpected approve selector: %s", data)
	}
	allowance, err := encodeERC20Allowance(common.Address{}, spender)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(allowance, "0xdd62ed3e") {
		t.Fatalf("unexpected allowance selector: %s", allowance)
	}
}

func TestApprovalFeeWithoutTokenBalance(t *testing.T) {
	for _, tc := range []struct{ current, target int64 }{{0, 30}, {42, 100}, {42, 0}} {
		s, owner, token, spender := approvalFixture()
		s.allowance = common.BigToHash(big.NewInt(tc.current)).Hex()
		s.balance = "0x1"
		out, err := NewApprovalService(s).PrepareERC20Approval(t.Context(), 71, owner, token, spender, big.NewInt(tc.target))
		if err == nil || !strings.Contains(err.Error(), "143999 Drip") || out.WalletRequest.Method != "" {
			t.Errorf("%v: %v", tc, err)
		}
		calls := s.args["eth_call"]
		if len(calls) != 1 || !strings.HasPrefix(calls[0][0].(evmTransaction).Data, "0xdd62ed3e") {
			t.Fatal("expected only allowance", calls)
		}
	}
}
