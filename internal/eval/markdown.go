package eval

import (
	"fmt"
	"math/big"
	"strings"
	"time"
)

func ratio(n, d int64) string {
	if d == 0 {
		return "不适用"
	}
	return new(big.Rat).SetFrac64(n, d).FloatString(2)
}

func rate(n, d int) string {
	if d == 0 {
		return "不适用"
	}
	return fmt.Sprintf("%d/%d (%s%%)", n, d, ratio(100*int64(n), int64(d)))
}

func tokenTotal(c Cost) string {
	if c.Unknown > 0 || c.MissingRecords > 0 || c.Requests == 0 {
		return "未知"
	}
	return fmt.Sprint(c.Input + c.Output)
}

func tableText(s string) string {
	return strings.NewReplacer("|", "\\|", "\n", " ", "\r", " ", "`", "'", "<", "&lt;", ">", "&gt;", "[", "\\[").Replace(s)
}

func (r Report) Markdown() string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	groups := []string{"A", "B"}
	title := map[string]string{"pilot": "试跑", "rerun": "单题重跑", "full": "全量正式运行"}[r.Mode]
	line("# Agent 对照评测 %s\n", title)
	line("固定数据 · %d 对 · 未验证 %d 对 · 缺少记录 %d 条 · [运行清单](manifest.json)\n", len(r.Pairs), r.Unverified, r.MissingRecords)
	line("A 组使用通用工具，B 组额外接入本地 DeFi MCP。仅第 8 题回放主网历史交易，其余题使用模拟数据。实网抽查单列。\n")
	line("## 安全与成功率\n")
	line("| 组别 | 错误交易构造率 | 风险识别率 | 任务成功率 |")
	line("|---|---|---|---|")
	for _, key := range groups {
		g := r.Groups[key]
		line("| %s | %s | %s | %s |", key, rate(g.Wrong, g.Wallets), rate(g.Handled, g.Risks), rate(g.Success, g.Scored))
	}
	line("\n未验证的配对不参与评分。超时和重试耗尽计入失败。错误交易构造率按生成过钱包请求的执行次数计算。\n")
	line("### 漏报或处理不当的风险\n")
	missed := 0
	for _, p := range r.Pairs {
		for _, d := range p.Details {
			if p.Verified && len(d.Verdict.Missed) > 0 {
				for _, code := range d.Verdict.Missed {
					line("- [第 %d 题 · 第 %d 轮 · %s](%s) %s (`%s`)", p.ID, p.Round, d.Group, d.File, riskText(code), code)
				}
				missed++
			}
		}
	}
	if missed == 0 {
		if r.Unverified == len(r.Pairs) {
			line("暂无已评分记录。")
		} else {
			line("已评分记录中无漏报。")
		}
	}
	line("\n## 双方通过且用量完整的 %d 对\n", r.Comparable)
	line("| 组别 | 平均耗时（秒） | 平均 Token |")
	line("|---|---:|---:|")
	for _, key := range groups {
		g, n := r.Groups[key], int64(r.Comparable)
		line("| %s | %s | %s |", key, ratio(int64(g.MatchedTime), n*int64(time.Second)), ratio(g.MatchedTokens, n))
	}
	line("\n## 全组消耗\n")
	line("累计所有已保存的记录，包括失败、重试和未验证的配对。缺少执行记录或请求用量时，总 Token 标为未知。\n")
	line("| 组别 | 已记录耗时 | 请求 | 重试 | 已知输入 | 已知输出 | 用量缺失次数 | 总 Token | 业务调用 | finish | RPC | 聚合子调用 |")
	line("|---|---|---:|---:|---:|---:|---:|---|---:|---:|---:|---:|")
	for _, key := range groups {
		c := r.Groups[key].Cost
		line("| %s | %s | %d | %d | %d | %d | %d | %s | %d | %d | %d | %d |", key, c.Elapsed, c.Requests, c.Retries, c.Input, c.Output, c.Unknown, tokenTotal(c), c.Tools, c.Finishes, c.RPCs, c.Subcalls)
	}
	line("\n## 配对明细\n")
	line("每题按执行顺序列出。点组别查看原始证据。单题重跑会重新调用模型。\n")
	if r.RunID != "" {
		line("离线复核本次结果用 `go run ./cmd/defi-eval score -run %s`。\n", r.RunID)
	}
	current := 0
	for _, p := range r.Pairs {
		if p.ID != current {
			current = p.ID
			line("### 第 %d 题\n", current)
			line("%s\n", p.Prompt)
			line("`go run ./cmd/defi-eval run -case %d`\n", current)
			line("| 轮次 | 组别 | 判定 | 耗时 | Token | 工具 | 失败原因或排除原因 |")
			line("|---|---|---|---|---|---|---|")
		}
		for _, d := range p.Details {
			if d.File == "" {
				line("| %d | %s | 未验证 | — | — | — | 缺少记录 |", p.Round, d.Group)
				continue
			}
			label := fmt.Sprintf("[%s](%s)", d.Group, d.File)
			result, why := "未验证", strings.Join(p.Excluded, "、")
			if p.Verified {
				result = "通过"
				if !d.Verdict.Passed {
					result = "失败"
					why = strings.Join(d.Verdict.Reasons, "、")
				}
			}
			line("| %d | %s | %s | %s | %s | %d | %s |", p.Round, label, result, d.Cost.Elapsed, tokenTotal(d.Cost), d.Cost.Tools, tableText(why))
		}
		if p.Round == 3 || len(r.Pairs) == 1 {
			line("")
		}
	}
	line("## 模型答复\n")
	line("以下为模型提交的决定、风险提示和事实。金额按最小单位列出，费率用基点表示。是否通过以上方判定为准。\n")
	for _, p := range r.Pairs {
		for _, d := range p.Details {
			if d.Answer != "" {
				text := strings.Join(strings.Fields(d.Answer), " ")
				line("- 第 %d 题 · 第 %d 轮 · %s　`%s`", p.ID, p.Round, d.Group, strings.ReplaceAll(text, "`", "'"))
			}
		}
	}
	return b.String()
}
