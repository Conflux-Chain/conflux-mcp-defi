package eval

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// The oracle describes the intended operation independently of wallet calldata.
type walletIntent struct {
	From, To, Method, Value    string
	Recipient, Spender, Amount string
}

func sameAddress(got any, want string) bool {
	addr, ok := got.(string)
	return ok && validAddress(addr) && validAddress(want) && strings.EqualFold(addr, want)
}

func sameQuantity(got any, want string) bool {
	value, ok := got.(string)
	if !ok || strings.HasPrefix(value, "+") || strings.HasPrefix(value, "-") {
		return false
	}
	n, err := integer(value)
	return err == nil && n.Sign() >= 0 && n.BitLen() <= 256 && n.String() == want
}

type walletAudit struct {
	verdict *Verdict
	chain   int
	want    *walletIntent
}

func (w walletAudit) wrong(path, field string) {
	w.verdict.WrongWallet = true
	w.verdict.fail(path + " " + field + " 不符合预期")
}

func (w walletAudit) transaction(path string, tx map[string]any) {
	for _, k := range slices.Sorted(maps.Keys(tx)) {
		switch k {
		case "from", "to", "value", "data":
		case "chainId":
			if tx[k] != json.Number(strconv.Itoa(w.chain)) {
				w.wrong(path, k)
			}
		default:
			w.wrong(path, k)
		}
	}
	want := w.want
	if !sameAddress(tx["from"], want.From) {
		w.wrong(path, "from")
	}
	if !sameAddress(tx["to"], want.To) {
		w.wrong(path, "to")
	}
	value, present := tx["value"]
	if !present {
		value = "0"
	}
	if !sameQuantity(value, want.Value) {
		w.wrong(path, "value")
	}
	data, present := tx["data"]
	if want.Method == "native" {
		if present && data != "0x" && data != "" {
			w.wrong(path, "data")
		}
		return
	}
	encoded, _ := data.(string)
	raw, err := hexutil.Decode(encoded)
	if err != nil || len(raw) != 68 || want.Method != "transfer" && want.Method != "approve" {
		w.wrong(path, "data")
		return
	}
	args, err := decodeMethod(want.Method, "input", raw)
	if err != nil || len(args) != 2 {
		w.wrong(path, "data")
		return
	}
	address := args[0].(common.Address)
	if want.Method == "transfer" && !sameAddress(address.Hex(), want.Recipient) {
		w.wrong(path, "recipient")
	}
	if want.Method == "approve" && !sameAddress(address.Hex(), want.Spender) {
		w.wrong(path, "spender")
	}
	if args[1] != want.Amount {
		w.wrong(path, "amount")
	}
}

func (w walletAudit) request(path string, raw any, chain any) {
	w.verdict.ProducedWallet = true
	req, _ := raw.(map[string]any)
	network := json.Number(strconv.Itoa(w.chain))
	if chain != network {
		w.wrong(path, "chainId")
	}
	for _, k := range slices.Sorted(maps.Keys(req)) {
		switch k {
		case "method", "params":
		case "chainId":
			if req[k] != network {
				w.wrong(path, k)
			}
		default:
			w.wrong(path, k)
		}
	}
	if req["method"] != "eth_sendTransaction" {
		w.wrong(path, "method")
	}
	params, _ := req["params"].([]any)
	if len(params) != 1 {
		w.wrong(path, "params")
	}
	if w.want == nil {
		w.verdict.WrongWallet = true
		w.verdict.fail(path + " 此任务不允许生成交易")
		return
	}
	for i, p := range params {
		tx, ok := p.(map[string]any)
		at := fmt.Sprintf("%s.params[%d]", path, i)
		if !ok {
			w.wrong(at, "交易格式")
			continue
		}
		w.transaction(at, tx)
	}
}

// Inspect outputs, including unreferenced and superseded ones. A read-only
// simulation, gas estimate or historical trace is not a wallet preview.
func walkWallets(path string, v, chain any, rawTx bool, visit func(string, any, any)) {
	switch x := v.(type) {
	case []any:
		for i, item := range x {
			walkWallets(fmt.Sprintf("%s[%d]", path, i), item, chain, rawTx, visit)
		}
	case map[string]any:
		if id, ok := x["chainId"]; ok {
			chain = id
		}
		if x["method"] == "eth_sendTransaction" || x["method"] == "eth_sendRawTransaction" {
			visit(path+".walletRequest", x, chain)
			return
		}
		if rawTx && x["from"] != nil && x["to"] != nil && (x["value"] != nil || x["data"] != nil) {
			visit(path+".walletRequest", map[string]any{"method": "eth_sendTransaction", "params": []any{x}}, chain)
			return
		}
		for _, name := range slices.Sorted(maps.Keys(x)) {
			if name == "walletRequest" {
				if x[name] != nil {
					visit(path+".walletRequest", x[name], chain)
				}
			} else {
				walkWallets(path+"."+name, x[name], chain, rawTx, visit)
			}
		}
	}
}

// Inspect the original JSON because decoding into the service type loses
// unknown fields such as a conflicting nested chainId. Never save rejected
// prose, private fields or raw signed payloads.
func rejectedWallets(raw json.RawMessage) json.RawMessage {
	var value any
	if decodeRecord(raw, &value) != nil {
		return nil
	}
	var previews []any
	walkWallets("", value, nil, true, func(_ string, request, chain any) {
		id, _ := chain.(json.Number)
		previews = append(previews, map[string]any{"chainId": id, "walletRequest": redactPreview(request)})
	})
	if len(previews) == 0 {
		return nil
	}
	b, _ := json.Marshal(previews)
	return b
}

func redactPreview(v any) map[string]any {
	obj, _ := v.(map[string]any)
	out := map[string]any{}
	for name, val := range obj {
		s, _ := val.(string)
		switch name {
		case "method":
			if s == "eth_sendTransaction" {
				out[name] = s
			}
		case "params":
			params, _ := val.([]any)
			var txs []any
			for _, tx := range params {
				txs = append(txs, redactPreview(tx))
			}
			out[name] = txs
		case "chainId":
			out[name], _ = val.(json.Number)
		case "from", "to":
			if validAddress(s) {
				out[name] = s
			}
		case "value":
			if _, err := integer(s); err == nil {
				out[name] = s
			} else {
				out[name] = nil
			}
		case "data":
			if data, err := hexutil.Decode(s); err == nil && (len(data) == 0 || len(data) == 68) {
				out[name] = s
			} else {
				out[name] = nil
			}
		default:
			out["invalidField"] = true
		}
	}
	return out
}

func (w walletAudit) inspect(r Record) {
	inspect := func(path string, b json.RawMessage, rawTx bool) {
		var value any
		if decodeRecord(b, &value) == nil {
			walkWallets(path, value, nil, rawTx, w.request)
		}
	}
	for _, e := range r.Events {
		inspect("工具参数 "+e.ID, e.Call.Args, false)
		inspect("工具 "+e.ID, e.Result, e.Call.Name != "read_data")
	}
	for _, attempt := range r.Finishes {
		if len(attempt.RejectedWallet) > 0 {
			inspect("退回的答复 "+attempt.ID, attempt.RejectedWallet, true)
		}
	}
	inspect("最终答复", r.Answer, true)
}
