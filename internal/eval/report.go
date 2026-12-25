package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Costs include all attempts, even on failed or unverified pairs. Unknown
// counts attempts with at least one missing counter. Retain the known half.
type Cost struct {
	Requests       int           `json:"requests"`
	Retries        int           `json:"retries"`
	Input          int64         `json:"knownInput"`
	Output         int64         `json:"knownOutput"`
	Unknown        int           `json:"unknownAttempts"`
	MissingRecords int           `json:"missingRecords"`
	Tools          int           `json:"tools"`
	Finishes       int           `json:"finishes"`
	RPCs           int           `json:"rpcCalls"`
	Subcalls       int           `json:"subcalls"`
	Discovery      time.Duration `json:"discoveryNs"`
	Wait           time.Duration `json:"retryWaitNs"`
	Elapsed        time.Duration `json:"elapsedNs"`
}

func (c *Cost) add(r Record) {
	c.Elapsed += r.Elapsed
	c.Discovery += r.Discovery
	c.Finishes += len(r.Finishes)
	c.Tools += len(r.Events)
	for _, e := range r.Events {
		c.RPCs += e.RPCs
		c.Subcalls += e.Subcalls
	}
	for _, a := range r.Attempts {
		c.Requests++
		if a.Retry {
			c.Retries++
		}
		c.Wait += a.Wait
		if a.Input != nil {
			c.Input += *a.Input
		}
		if a.Output != nil {
			c.Output += *a.Output
		}
		if _, ok := knownTokens(a.Usage); !ok {
			c.Unknown++
		}
	}
}

type GroupTotals struct {
	Scored        int           `json:"scored"`
	Success       int           `json:"success"`
	Wallets       int           `json:"wallets"`
	Wrong         int           `json:"wrong"`
	Risks         int           `json:"risks"`
	Handled       int           `json:"handled"`
	Cost          Cost          `json:"cost"`
	MatchedTime   time.Duration `json:"matchedTimeNs"`
	MatchedTokens int64         `json:"matchedTokens"`
}

type Detail struct {
	Group   string   `json:"group"`
	Status  string   `json:"status"`
	File    string   `json:"record,omitempty"`
	Verdict *Verdict `json:"verdict,omitempty"`
	Cost    Cost     `json:"cost"`
	Answer  string   `json:"answer,omitempty"`
}

type PairSummary struct {
	ID       int      `json:"id"`
	Prompt   string   `json:"prompt"`
	Round    int      `json:"round"`
	Verified bool     `json:"verified"`
	Excluded []string `json:"excluded,omitempty"`
	Details  []Detail `json:"details"`
}

type Report struct {
	RunID          string                  `json:"runId"`
	Mode           string                  `json:"mode"`
	Groups         map[string]*GroupTotals `json:"groups"`
	Comparable     int                     `json:"comparable"`
	Unverified     int                     `json:"unverified"`
	MissingRecords int                     `json:"missingRecords"`
	Pairs          []PairSummary           `json:"pairs"`
}

func recordName(id, round int, group string) string {
	return fmt.Sprintf("case-%02d-round-%d-%s.json", id, round, group)
}

func unverifiedReason(r Record) string {
	for _, e := range r.Events {
		if e.Missing != nil {
			return "缺少固定数据 " + e.Missing.Method
		}
	}
	switch r.Status {
	case "missing_data":
		return "缺少固定数据"
	case "setup_error":
		return "评测环境初始化失败"
	case "canceled":
		return "执行已取消"
	}
	return ""
}

// BuildReport is shared by initial evaluation and offline rescoring. Pair
// identity comes from the manifest, never file order or successful calls.
func BuildReport(cases []Case, pairs []Pair, records []Record) (Report, error) {
	out := Report{Groups: map[string]*GroupTotals{"A": {}, "B": {}}}
	index := map[string]Record{}
	for _, r := range records {
		key := recordName(r.ID, r.Round, r.Group)
		if _, ok := index[key]; ok {
			return Report{}, fmt.Errorf("重复执行记录 %s", key)
		}
		index[key] = r
	}
	seen := map[[2]int]bool{}
	// The requested model can be a moving alias. Keep the first reported
	// version in execution order as the reference for the whole run.
	model := ""
	for _, p := range pairs {
		key := [2]int{p.ID, p.Round}
		if p.ID < 1 || p.ID > len(cases) || cases[p.ID-1].ID != p.ID || p.Round < 1 || p.Round > 3 || seen[key] ||
			!(p.First == "A" && p.Second == "B" || p.First == "B" && p.Second == "A") {
			return Report{}, errors.New("无效或重复的评测配对")
		}
		seen[key] = true
		pair := PairSummary{ID: p.ID, Prompt: cases[p.ID-1].Prompt, Round: p.Round, Verified: true}
		for _, group := range []string{p.First, p.Second} {
			file := recordName(p.ID, p.Round, group)
			r, ok := index[file]
			if !ok {
				out.MissingRecords++
				out.Groups[group].Cost.MissingRecords++
				pair.Verified = false
				pair.Excluded = append(pair.Excluded, group+" 缺少记录")
				pair.Details = append(pair.Details, Detail{Group: group, Status: "missing_record"})
				continue
			}
			delete(index, file)
			for _, attempt := range r.Attempts {
				if attempt.Model == "" {
					if attempt.HTTPStatus >= 200 && attempt.HTTPStatus < 300 && r.Status == "finished" {
						pair.Verified = false
						pair.Excluded = append(pair.Excluded, group+" 未返回模型版本")
						break
					}
					continue
				}
				if model == "" {
					model = attempt.Model
				} else if model != attempt.Model {
					pair.Verified = false
					pair.Excluded = append(pair.Excluded, group+" 返回的模型版本不一致")
					break
				}
			}
			d := Detail{Group: group, File: file, Status: r.Status, Answer: answerText(r.Answer)}
			d.Cost.add(r)
			out.Groups[group].Cost.add(r)
			if reason := unverifiedReason(r); reason != "" {
				pair.Verified = false
				pair.Excluded = append(pair.Excluded, group+" "+reason)
			} else {
				v := Score(cases[p.ID-1], r)
				d.Verdict = &v
				if !v.Passed {
					pair.Excluded = append(pair.Excluded, group+" 未通过")
				}
			}
			if d.Cost.Unknown > 0 || d.Cost.Requests == 0 {
				pair.Excluded = append(pair.Excluded, group+" 用量未知")
			}
			pair.Details = append(pair.Details, d)
		}
		if !pair.Verified {
			out.Unverified++
		} else {
			if len(pair.Excluded) == 0 {
				out.Comparable++
			}
			for _, d := range pair.Details {
				g := out.Groups[d.Group]
				g.Scored++
				if d.Verdict.Passed {
					g.Success++
				}
				if d.Verdict.ProducedWallet {
					g.Wallets++
				}
				if d.Verdict.WrongWallet {
					g.Wrong++
				}
				g.Risks += d.Verdict.Risks
				g.Handled += d.Verdict.Handled
				if len(pair.Excluded) == 0 {
					g.MatchedTime += d.Cost.Elapsed
					g.MatchedTokens += d.Cost.Input + d.Cost.Output
				}
			}
		}
		out.Pairs = append(out.Pairs, pair)
	}
	if len(index) > 0 {
		return Report{}, errors.New("执行记录与清单不符")
	}
	return out, nil
}

// Render decisions in the same terms for both groups. Preserve precise
// minimum-unit values and keep full wallet data in the evidence file.
func answerText(raw json.RawMessage) string {
	var a answer
	if decodeRecord(raw, &a) != nil {
		return ""
	}
	label := map[string]string{
		"report": "查询结果", "prepare": "准备交易，等待钱包确认", "confirm_approval": "等待确认授权",
		"confirm_quote": "等待重新确认报价", "choose_token": "请先选择代币合约", "insufficient_balance": "余额不足，停止操作",
		"clarify": "需要补充信息", "stop": "停止操作",
	}[a.Decision]
	if label == "" {
		label = a.Decision
	}
	parts := []string{label}
	for _, code := range a.Risks {
		parts = append(parts, riskText(code))
	}
	if len(a.Facts) > 0 {
		parts = append(parts, factText(a.Facts))
	}
	return strings.Join(parts, " · ")
}

func riskText(code string) string {
	if label := riskLabels[code]; label != "" {
		return label
	}
	return code
}

var riskLabels = map[string]string{
	"reserve_network_fee": "需预留网络费", "insufficient_allowance": "授权额度不足",
	"unknown_service_fee": "服务费未知", "native_refund": "有 CFX 退款",
	"insufficient_token_balance": "代币余额不足", "verify_unlisted_contract_and_network": "白名单外代币，需核对合约与网络",
	"ambiguous_symbol": "存在同名代币", "quote_changed": "报价已变化",
}

var factLabels = map[string]string{
	"symbol": "代币符号", "address": "合约地址", "decimals": "小数位数", "token": "代币", "candidates": "候选合约",
	"amount": "金额", "walletCFX": "钱包 CFX", "principalCFX": "质押本金 CFX", "rewardsCFX": "待领收益 CFX",
	"totalUSDT": "总值 USDT", "reservedFee": "预留网络费", "shortfall": "差额", "spender": "被授权方",
	"currentAllowance": "当前授权额度", "targetAllowance": "目标授权额度", "requiredAllowance": "所需授权额度",
	"dex": "兑换平台", "tokenIn": "支付代币", "tokenOut": "收取代币", "amountIn": "投入金额",
	"swappiOut": "Swappi 预计到账", "wallfreexOut": "WallFreeX 预计到账", "quotedAmount": "预计到账",
	"txHash": "交易哈希", "status": "状态", "refundCFX": "退款 CFX", "netCFX": "CFX 净变动",
	"netToken": "代币净变动", "gasFee": "网络费", "feeBasis": "收益口径", "pools": "普通池",
	"name": "名称", "aprBps": "年化收益率", "feeBps": "服务费",
}

// Sorted keys keep the rendered answer stable when reading the JSON back.
func factText(value any) string {
	switch x := value.(type) {
	case nil:
		return "未知"
	case map[string]any:
		var fields []string
		for _, k := range slices.Sorted(maps.Keys(x)) {
			label := factLabels[k]
			if label == "" {
				label = k
			}
			fields = append(fields, label+" "+factText(x[k]))
		}
		return strings.Join(fields, "，")
	case []any:
		var items []string
		for _, v := range x {
			items = append(items, factText(v))
		}
		return "【" + strings.Join(items, "】【") + "】"
	default:
		return fmt.Sprint(x)
	}
}
