package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	infrarpc "github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

type fakeApprovalRPC struct {
	calls        []string
	code         string
	allowance    string
	gas          string
	gasPrice     string
	balance      string
	methodErrors map[string]error
	target       string
	targetErr    error
	targetChain  int
	probe        string
	probeErr     error
	probeChain   int
	args         map[string][][]any
}

func (f *fakeApprovalRPC) Call(_ context.Context, chainID int, method string, result any, args ...any) error {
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
	value := ""
	switch method {
	case "eth_getCode":
		value = f.code
	case "eth_call":
		tx := args[0].(evmTransaction)
		switch {
		case strings.HasPrefix(tx.Data, "0xdd62ed3e"):
			value = f.allowance
		case strings.HasPrefix(tx.Data, "0x095ea7b3"):
			if len(f.args[method]) == 2 {
				f.targetChain = chainID
				if f.targetErr != nil {
					return f.targetErr
				}
				value = f.target
				break
			}
			f.probeChain = chainID
			if f.probeErr != nil {
				return f.probeErr
			}
			value = f.probe
		default:
			return errors.New("unexpected eth_call")
		}
	case "eth_estimateGas":
		value = f.gas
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
	return &fakeApprovalRPC{code: "0x6000", allowance: common.BigToHash(big.NewInt(42)).Hex(), target: common.BigToHash(big.NewInt(1)).Hex(), gas: "0xea60", gasPrice: "0x2", balance: "0x100000"},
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
	if strings.Join(source.calls, ",") != "eth_getCode,eth_call,eth_call,eth_estimateGas,eth_gasPrice,eth_getBalance" {
		t.Fatalf("unexpected RPC call order: %v", source.calls)
	}
	if got.WalletRequest.Method != "eth_sendTransaction" || len(got.WalletRequest.Params) != 1 {
		t.Fatalf("unexpected wallet request: %+v", got.WalletRequest)
	}
	tx := got.WalletRequest.Params[0]
	simulation := source.args["eth_call"][1]
	if source.targetChain != 1030 || simulation[1] != "latest" || simulation[0] != evmTransaction(tx) || source.args["eth_estimateGas"][0][0] != evmTransaction(tx) {
		t.Fatal("simulation, estimate and wallet must use the same approval", source.args, tx)
	}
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
	if calls := source.args["eth_call"]; len(calls) != 2 || calls[1][0] != evmTransaction(got.WalletRequest.Params[0]) {
		t.Fatal("expected allowance and simulated zero approval", calls)
	}
}

func TestApprovalRequiresSuccessfulTargetSimulation(t *testing.T) {
	for _, amounts := range []struct{ current, target int64 }{{0, 10}, {42, 42}, {42, 100}, {42, 0}} {
		for _, tc := range []struct {
			raw   string
			fault error
			hint  string
		}{
			{common.Hash{}.Hex(), nil, "returned false"},
			{"0x", nil, "Cannot verify"},
			{"0x01", nil, "Cannot verify"},
			{fmt.Sprintf("0x%064x", 2), nil, "Cannot verify"},
			{"", context.DeadlineExceeded, "retry"},
			{"", errors.New("sensitive execution reverted"), "retry"},
		} {
			s, owner, token, spender := approvalFixture()
			s.allowance = fmt.Sprintf("0x%064x", amounts.current)
			s.target, s.targetErr = tc.raw, tc.fault
			s.probe = fmt.Sprintf("0x%064x", 1)
			out, err := NewApprovalService(s).PrepareERC20Approval(t.Context(), 71, owner, token, spender, big.NewInt(amounts.target))
			if err == nil || len(out.WalletRequest.Params) != 0 || len(s.calls) != 3 || s.targetChain != 71 {
				t.Fatalf("%v result=%q calls=%v err=%v", amounts, tc.raw, s.calls, err)
			}
			msg := PublicPreparationError(err).Error()
			if !strings.Contains(msg, tc.hint) || strings.Contains(msg, "revok") || strings.Contains(msg, "sensitive") {
				t.Fatal(amounts, tc, msg)
			}
		}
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

// Synthetic Error(string) data. No deployed token is assumed to require a reset.
func approvalRevertReason(reason string) error {
	padding := (32 - len(reason)%32) % 32
	data := fmt.Sprintf("08c379a0%064x%064x%s%s", 32, len(reason), hex.EncodeToString([]byte(reason)), strings.Repeat("00", padding))
	return &infrarpc.RevertError{Data: common.FromHex(data)}
}

func TestApprovalAdjustmentEvidence(t *testing.T) {
	const explicit = "ERC20: reset allowance to zero first"
	unknown := &infrarpc.RevertError{}
	word := common.BigToHash(big.NewInt(1)).Hex()
	revert := func(data string) error { return &infrarpc.RevertError{Data: common.FromHex(data)} }
	for _, tc := range []struct {
		name     string
		fault    error
		probe    string
		probeErr error
		hint     string
	}{
		{"explicit", approvalRevertReason(explicit), "", nil, "must revoke"},
		{"unknown", unknown, word, nil, "may need"},
		{"near match", approvalRevertReason(explicit + "?"), word, nil, "may need"},
		{"unknown custom", revert("deadbeef"), word, nil, "may need"},
		{"false", unknown, common.Hash{}.Hex(), nil, "retry"},
		{"empty", unknown, "0x", nil, "retry"},
		{"short", unknown, "0x01", nil, "retry"},
		{"not bool", unknown, common.BigToHash(big.NewInt(2)).Hex(), nil, "retry"},
		{"trailing bytes", unknown, word + "00", nil, "retry"},
		{"probe timeout", unknown, word, context.DeadlineExceeded, "retry"},
		{"probe reverted", unknown, word, unknown, "retry"},
		{"node message", errors.New(explicit), "", nil, "retry"},
		{"timeout", context.DeadlineExceeded, "", nil, "retry"},
		{"gas invalid", nil, "", nil, "retry"},
		{"malformed revert", revert("08c379a0"), "", nil, "retry"},
		{"panic", revert("4e487b71" + word[2:]), "", nil, "failed"},
		{"bad spender", revert("94280d62" + word[2:]), "", nil, "spender"},
		{"paused", approvalRevertReason("Pausable: paused"), "", nil, "paused"},
	} {
		for _, phase := range []string{"simulation", "estimate"} {
			if phase == "simulation" && tc.fault == nil {
				continue // Malformed gas applies only to the estimate.
			}
			t.Run(phase+"/"+tc.name, func(t *testing.T) {
				s, owner, token, spender := approvalFixture()
				want := "eth_getCode,eth_call,eth_call"
				if phase == "simulation" {
					s.targetErr = tc.fault
				} else {
					want += ",eth_estimateGas"
					s.methodErrors = map[string]error{"eth_estimateGas": tc.fault}
				}
				if tc.fault == nil {
					s.gas = "0x"
				}
				s.probe, s.probeErr = tc.probe, tc.probeErr
				out, err := NewApprovalService(s).PrepareERC20Approval(t.Context(), 71, owner, token, spender, big.NewInt(43))
				if err == nil || out.WalletRequest.Method != "" {
					t.Fatal(err, out)
				}
				msg := PublicPreparationError(err).Error()
				if !strings.Contains(msg, tc.hint) || strings.Contains(msg, explicit) || (tc.hint != "must revoke" && tc.hint != "may need" && strings.Contains(msg, "revok")) {
					t.Errorf("wrong hint: %s", msg)
				}
				if tc.probe != "" {
					want += ",eth_call"
				}
				if strings.Join(s.calls, ",") != want {
					t.Fatalf("calls=%v, want %s", s.calls, want)
				}
				if tc.probe != "" {
					args := s.args["eth_call"][2]
					tx := args[0].(evmTransaction)
					expected := "0x095ea7b3" + strings.Repeat("0", 24) + spender.Hex()[2:] + strings.Repeat("0", 64)
					if s.probeChain != 71 || tx.From != owner.Hex() || tx.To != token.Hex() || tx.Data != expected || tx.Value != "" || args[1] != "latest" {
						t.Fatal("wrong probe", args)
					}
				}
			})
		}
	}
}

func TestApprovalProbeOnlyForNonzeroChanges(t *testing.T) {
	for _, tc := range []struct{ from, to int64 }{{0, 10}, {10, 10}, {10, 0}} {
		for _, at := range []int{3, 4} {
			s, owner, token, spender := approvalFixture()
			s.allowance = common.BigToHash(big.NewInt(tc.from)).Hex()
			if at == 3 {
				s.targetErr = &infrarpc.RevertError{}
			}
			s.methodErrors = map[string]error{"eth_estimateGas": &infrarpc.RevertError{}}
			_, err := NewApprovalService(s).PrepareERC20Approval(t.Context(), 1030, owner, token, spender, big.NewInt(tc.to))
			if err == nil || !strings.Contains(PublicPreparationError(err).Error(), "rejected") || strings.Contains(err.Error(), "revok") || len(s.calls) != at {
				t.Errorf("%v calls=%v err=%v", tc, s.calls, err)
			}
		}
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
		if len(calls) != 2 || !strings.HasPrefix(calls[0][0].(evmTransaction).Data, "0xdd62ed3e") || !strings.HasPrefix(calls[1][0].(evmTransaction).Data, "0x095ea7b3") {
			t.Fatal("expected allowance and target approval", calls)
		}
	}
}
