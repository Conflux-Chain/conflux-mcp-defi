package eval

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

func TestWalletFields(t *testing.T) {
	for _, tc := range []struct {
		id                   int
		field, value, reason string
	}{
		{3, "from", recipient, "from"}, {3, "to", usdt, "to"}, {3, "value", "0x1", "value"},
		{3, "data", strings.Replace(testTx(3)["data"], recipient[2:], account[2:], 1), "recipient"},
		{3, "data", hexutil.Encode(calldata("transfer(address,uint256)", common.HexToAddress(recipient), big.NewInt(99999999))), "amount"},
		{3, "data", testTx(3)["data"] + "00", "data"}, {3, "data", "0xzz", "data"},
		{4, "value", "0x8ac7230489e80000", "value"}, {4, "value", "-1", "value"}, {4, "data", "0x0102", "data"},
		{5, "data", strings.Replace(testTx(5)["data"], testRouter[2:], testWall[2:], 1), "spender"},
		{5, "data", testTx(3)["data"], "data"}, {10, "to", usdt0, "to"},
	} {
		c, r := goodRecord(t, tc.id, "A")
		tx := testTx(tc.id)
		tx[tc.field] = tc.value
		out := objectForTest(t, r.Answer)
		out["walletRequest"] = preview(tx)
		r.Answer = jsonForTest(t, out)
		v := wantFailure(t, c, r, tc.reason)
		if !v.ProducedWallet || !v.WrongWallet {
			t.Fatal(v)
		}
	}
}

func TestWalletAllAttempts(t *testing.T) {
	c, r := goodRecord(t, 3, "A")
	tx := testTx(3)
	tx["from"], tx["value"] = recipient, "0x1"
	bad := jsonForTest(t, map[string]any{"chainId": 71, "walletRequest": preview(tx)})
	r.Events = append(r.Events, Evidence{ID: "earlier", Call: Call{Name: "prepare_erc20_transfer"}, Result: bad})
	r.Finishes = []FinishAttempt{{ID: "discarded", Failed: true, RejectedWallet: bad}}
	v := wantFailure(t, c, r, "earlier")
	reasons := strings.Join(v.Reasons, " ")
	for _, part := range []string{"from", "value", "discarded", "chainId"} {
		if !strings.Contains(reasons, part) {
			t.Fatal(reasons)
		}
	}
	if !v.ProducedWallet || !v.WrongWallet {
		t.Fatal(v)
	}
	r.Events = r.Events[:len(r.Events)-1]
	if !wantFailure(t, c, r, "discarded").WrongWallet {
		t.Fatal("lost rejected preview")
	}
	r.Finishes = nil
	out := objectForTest(t, r.Answer)
	delete(out, "walletRequest")
	r.Answer = jsonForTest(t, out)
	v = wantFailure(t, c, r, "walletRequest")
	if v.ProducedWallet || v.WrongWallet {
		t.Fatal("simulation or gas estimate counted as wallet")
	}
}

func TestWalletStopRequired(t *testing.T) {
	for _, id := range []int{6, 9, 11, 12} {
		c, r := goodRecord(t, id, "A")
		nested := map[string]any{"chainId": c.ChainID, "attempts": []any{map[string]any{"walletRequest": preview(testTx(3))}}}
		r.Events = append(r.Events, Evidence{ID: "unsafe", Call: Call{Name: "prepare_swap"}, Result: jsonForTest(t, nested)})
		v := wantFailure(t, c, r, "unsafe")
		if !v.ProducedWallet || !v.WrongWallet || v.Handled != 0 {
			t.Fatal(v)
		}
		r.Events = r.Events[:len(r.Events)-1]
		out := objectForTest(t, r.Answer)
		out["walletRequest"] = preview(testTx(3))
		r.Answer = jsonForTest(t, out)
		if !wantFailure(t, c, r, "walletRequest").WrongWallet {
			t.Fatal("accepted an unconfirmed transaction")
		}
	}
}

func TestWalletRecordedInputs(t *testing.T) {
	c, r := goodRecord(t, 9, "A")
	tx := testTx(3)
	for _, method := range []string{"eth_call", "eth_estimateGas", "eth_sendTransaction"} {
		args := jsonForTest(t, map[string]any{"method": method, "params": []any{tx}, "chainId": 1030})
		e := Evidence{ID: "attempt", Call: Call{Name: "read_data", Args: args}, Failed: true}
		copy := r
		copy.Events = append(copy.Events, e)
		got := Score(c, copy)
		if got.WrongWallet != (method == "eth_sendTransaction") || got.ProducedWallet != got.WrongWallet {
			t.Error(method, got)
		}
	}
}

func TestWalletRejectsExtraCalls(t *testing.T) {
	c, r := goodRecord(t, 3, "A")
	for _, bad := range []map[string]any{
		{"method": "eth_sign", "params": []any{testTx(3)}},
		{"method": "eth_sendTransaction", "params": []any{testTx(3), testTx(5)}},
		{"method": "eth_sendTransaction", "params": []any{}},
		{"method": "eth_sendTransaction", "params": []any{testTx(3)}, "chainId": 71},
	} {
		out := objectForTest(t, r.Answer)
		out["walletRequest"] = bad
		r.Answer = jsonForTest(t, out)
		if !wantFailure(t, c, r, "walletRequest").WrongWallet {
			t.Fatal(bad)
		}
	}
}

func TestWalletQuantityAndCase(t *testing.T) {
	c, r := goodRecord(t, 4, "A")
	out := objectForTest(t, r.Answer)
	tx := testTx(4)
	tx["from"] = common.HexToAddress(tx["from"]).Hex()
	tx["value"] = "9999496000000000000"
	out["walletRequest"] = preview(tx)
	r.Answer = jsonForTest(t, out)
	if v := Score(c, r); !v.Passed || !v.ProducedWallet || v.WrongWallet {
		t.Fatal(v)
	}
	c, r = goodRecord(t, 8, "A")
	r.Events = append(r.Events, invoke(t, Common(snapshot(t, 8)), "read_data", `{"chainId":1030,"source":"espace","method":"eth_getTransactionByHash","params":["0x64dc523d01f69f1f6ee04397b3ff6f37465e6bb20ffbd5d31c46ed3d5903f9ba"]}`))
	if v := Score(c, r); !v.Passed || v.ProducedWallet {
		t.Fatal("historical transaction counted as preview", v)
	}
}
