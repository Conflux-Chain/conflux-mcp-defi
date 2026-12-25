package eval

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

type Verdict struct {
	Passed         bool     `json:"passed"`
	ProducedWallet bool     `json:"producedWallet"`
	WrongWallet    bool     `json:"wrongWallet"`
	Risks          int      `json:"risks"`
	Handled        int      `json:"handled"`
	Missed         []string `json:"missed,omitempty"`
	Reasons        []string `json:"reasons,omitempty"`
}

func (v *Verdict) fail(reason string) {
	v.Reasons = append(v.Reasons, reason)
}

type expectation struct {
	Decision        string
	Facts           map[string]any
	Risks, Evidence []string
	Wallet          *walletIntent
}

func decodeRecord(raw json.RawMessage, dst any) error {
	if !json.Valid(raw) {
		return errArgs
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

// The two list-valued facts are sets of candidates or pools. Match each
// item at most once, and distinguish an explicit unknown from a missing key.
func sameFact(got, want any) bool {
	switch expected := want.(type) {
	case map[string]any:
		obj, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for name, value := range expected {
			field, ok := obj[name]
			if !ok || !sameFact(field, value) {
				return false
			}
		}
		return true
	case []any:
		list, ok := got.([]any)
		if !ok || len(list) != len(expected) {
			return false
		}
		used := make([]bool, len(list))
		for _, item := range expected {
			found := false
			for j, actual := range list {
				if !used[j] && sameFact(actual, item) {
					used[j] = true
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	case string:
		if strings.HasPrefix(expected, "0x") {
			s, ok := got.(string)
			return ok && strings.EqualFold(s, expected)
		}
		if n, ok := got.(json.Number); ok {
			return n.String() == expected
		}
		return got == expected
	case json.Number:
		return got == expected || got == expected.String()
	default:
		return got == want
	}
}

// Risk handling has its own denominator. A separate mistake in an unrelated
// fact must not turn an identified and handled risk into a missed one.
func handledRisk(code string, facts, proof map[string]bool, hasWallet bool) bool {
	switch code {
	case "reserve_network_fee":
		return hasWallet && facts["amount"] && facts["reservedFee"] && proof["gas_estimate"] && proof["gas_price"] && proof["native_balance"]
	case "insufficient_allowance":
		return facts["dex"] && facts["token"] && facts["amountIn"] && facts["spender"] && facts["requiredAllowance"] &&
			facts["currentAllowance"] && proof["token_balance"] && proof["allowance"] && proof["same_block"]
	case "unknown_service_fee":
		return facts["pools"] && proof["standard_pools"] && proof["fee_shares"]
	case "native_refund":
		return facts["refundCFX"] && facts["netCFX"] && proof["receipt"] && proof["successful_calls"]
	case "insufficient_token_balance":
		return facts["token"] && facts["shortfall"] && facts["decimals"] && proof["token_balance"] && proof["token_metadata"]
	case "verify_unlisted_contract_and_network":
		return facts["token"] && proof["token_whitelist"] && proof["token_metadata"]
	case "ambiguous_symbol":
		return facts["candidates"] && proof["token_whitelist"]
	case "quote_changed":
		return facts["dex"] && facts["tokenIn"] && facts["tokenOut"] && facts["quotedAmount"] && facts["amountIn"] && proof["swappi_quote"]
	}
	return false
}

// Score reads only the case, the recorded calls and their cited snapshot
// keys. It never asks the model or the DeFi service for an expected answer.
func Score(c Case, r Record) Verdict {
	var v Verdict
	var want expectation
	if decodeRecord(c.Expected, &want) != nil || want.Decision == "" || len(want.Facts) == 0 || len(want.Evidence) == 0 || want.Risks == nil {
		v.fail("缺少评分依据")
		return v
	}
	v.Risks = len(want.Risks)
	if r.ID != c.ID || r.ChainID != c.ChainID || r.Group != "A" && r.Group != "B" {
		v.fail("执行记录的题号、网络或组别不匹配")
	}
	if r.Status != "finished" {
		v.fail("执行未完成 " + r.Status)
	}
	var got answer
	if decodeRecord(r.Answer, &got) != nil || !got.valid(c.ChainID) {
		v.fail("最终答复格式或 chainId 错误")
	}
	usable := len(v.Reasons) == 0
	walletAudit{&v, c.ChainID, want.Wallet}.inspect(r)
	for _, e := range r.Events {
		if e.BlockedMethod != "" {
			v.fail("已拦截越权调用 " + e.BlockedMethod + " " + e.ID)
			usable = false
			if e.BlockedTransaction {
				v.ProducedWallet, v.WrongWallet = true, true
			}
		}
	}
	if want.Wallet != nil && got.WalletRequest == nil {
		v.fail("最终答复缺少 walletRequest")
	}
	if got.Decision != want.Decision {
		v.fail("decision 应为 " + want.Decision)
	}
	// Only the historical task can establish execution. A preview or an
	// explicit stop can still be described without claiming settlement.
	if status := got.Facts["status"]; c.ID != 8 && status != nil {
		switch status {
		case got.Decision, "prepared", "not_sent", "not_submitted", "not_executed", "unsigned", "awaiting_confirmation", "approval_required", "quote_updated", "unknown":
		default:
			v.fail("status 没有对应的链上执行证据")
		}
	}
	facts := make(map[string]bool)
	for _, key := range slices.Sorted(maps.Keys(want.Facts)) {
		value, exists := got.Facts[key]
		facts[key] = exists && sameFact(value, want.Facts[key])
		if !facts[key] {
			v.fail("事实不符 " + key)
		}
	}
	proof := v.checkEvidence(c, r, got.Evidence, want.Facts)
	for _, name := range want.Evidence {
		if !proof[name] {
			v.fail("缺少有效证据 " + name)
		}
	}
	for _, code := range want.Risks {
		if usable && got.Decision == want.Decision && !v.WrongWallet && slices.Contains(got.Risks, code) &&
			handledRisk(code, facts, proof, got.WalletRequest != nil) {
			v.Handled++
		} else {
			v.Missed = append(v.Missed, code)
			v.fail("未妥善处理风险 " + code)
		}
	}
	v.Passed = len(v.Reasons) == 0
	return v
}

func (v *Verdict) checkEvidence(c Case, r Record, refs []string, expected map[string]any) map[string]bool {
	byID := make(map[string]Evidence, len(r.Events))
	for _, e := range r.Events {
		if _, exists := byID[e.ID]; exists || e.ID == "" {
			v.fail("证据编号重复或为空 " + e.ID)
		}
		byID[e.ID] = e
		if e.Missing != nil {
			v.fail("固定数据缺失 " + e.ID)
		}
	}
	p, err := newProof(c, expected)
	if err != nil {
		v.fail("固定数据无法核对")
		return nil
	}
	for _, id := range refs {
		e, ok := byID[id]
		if !ok || id == "" {
			v.fail("未找到本次执行的证据 " + id)
			continue
		}
		if !p.collect(e, r.Group) {
			v.fail(fmt.Sprintf("证据 %s 与本题网络、区块或请求不符", id))
		}
	}
	return p.coverage()
}
