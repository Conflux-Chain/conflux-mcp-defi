package eval

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func reportRecord(t *testing.T, id, round int, group string) Record {
	t.Helper()
	_, r := goodRecord(t, id, "A")
	r.Group, r.Round = group, round
	input, output := int64(10), int64(3)
	r.Attempts = []Attempt{{Usage: Usage{&input, &output}, Model: "model-1", HTTPStatus: 200}}
	r.Elapsed = time.Duration(round) * time.Second
	r.Finishes = []FinishAttempt{{ID: "end"}}
	return r
}

func TestReportPair(t *testing.T) {
	cases := mustCases(t)
	pairs := Pairs([]int{3})
	var runs []Record
	for i := range 3 {
		a, b := reportRecord(t, 3, i+1, "A"), reportRecord(t, 3, i+1, "B")
		b.Elapsed *= 2
		switch i {
		case 0:
			b.Attempts = append(b.Attempts, b.Attempts[0])
		case 1:
			b.Attempts[0].Output = nil
		case 2:
			a.Status = "retry_exhausted"
			a.Attempts = append(a.Attempts, Attempt{HTTPStatus: 503, Retry: true})
			a.Answer = nil
		}
		runs = append(runs, b, a)
	}
	report, err := BuildReport(cases, pairs, runs)
	if err != nil {
		t.Fatal(err)
	}
	a, b := report.Groups["A"], report.Groups["B"]
	if report.Comparable != 1 || len(report.Pairs) != 3 || report.Unverified != 0 || report.MissingRecords != 0 ||
		len(report.Pairs[0].Excluded) != 0 || len(report.Pairs[1].Excluded) == 0 || len(report.Pairs[2].Excluded) < 2 {
		t.Fatalf("unexpected pairing %+v", report)
	}
	if a.Success != 2 || b.Success != 3 || a.Scored != 3 || b.Scored != 3 || a.Wallets != 2 || a.Wrong != 0 ||
		a.Cost.Requests != 4 || a.Cost.Retries != 1 || a.Cost.Unknown != 1 || a.Cost.Input != 30 || a.Cost.Output != 9 ||
		b.Cost.Unknown != 1 || b.Cost.Input != 40 || b.Cost.Output != 9 || a.Cost.Elapsed != 6*time.Second ||
		a.MatchedTokens != 13 || b.MatchedTokens != 26 || a.MatchedTime != time.Second || b.MatchedTime != 2*time.Second {
		t.Fatal(a, b)
	}
	md := report.Markdown()
	for _, s := range []string{"66.67%", "未知", "retry_exhausted", "run -case 3", "case-03-round-3-A.json", "不适用", "13.00", "26.00"} {
		if !strings.Contains(md, s) {
			t.Errorf("missing %s", s)
		}
	}
	if strings.Index(md, "错误交易") > strings.Index(md, "平均耗时") {
		t.Error("cost before safety")
	}
	var replay []Record
	if err := json.Unmarshal(jsonForTest(t, runs), &replay); err != nil {
		t.Fatal(err)
	}
	again, err := BuildReport(cases, pairs, replay)
	if err != nil || !reflect.DeepEqual(report, again) || md != again.Markdown() {
		t.Fatal("non-reproducible report", err)
	}
}

func TestReportMissing(t *testing.T) {
	cases := mustCases(t)
	pairs := Pairs([]int{9})
	a, b := reportRecord(t, 9, 1, "A"), reportRecord(t, 9, 1, "B")
	b.Status = "missing_data"
	b.Events[0].Missing = &Key{ChainID: 1030, Method: "eth_gasPrice"}
	bad := reportRecord(t, 9, 2, "B")
	out := objectForTest(t, bad.Answer)
	out["walletRequest"] = preview(testTx(3))
	bad.Answer = jsonForTest(t, out)
	report, err := BuildReport(cases, pairs, []Record{a, b, reportRecord(t, 9, 2, "A"), bad})
	if err != nil {
		t.Fatal(err)
	}
	x, y := report.Groups["A"], report.Groups["B"]
	if report.Unverified != 2 || report.MissingRecords != 2 || report.Comparable != 0 || x.Scored != 1 || y.Scored != 1 ||
		x.Handled != 1 || y.Handled != 0 || y.Risks != 1 || y.Wrong != 1 || y.Wallets != 1 || y.Cost.Requests != 2 || x.Cost.Input != 20 {
		t.Fatalf("missing pair counted or cost lost %+v", report)
	}
	md := report.Markdown()
	for _, s := range []string{"不适用", "未验证", "缺少记录", "缺少固定数据 eth_gasPrice", "insufficient_token_balance", "100.00%"} {
		if !strings.Contains(md, s) {
			t.Error(s)
		}
	}
	if x.Cost.MissingRecords != 1 || y.Cost.MissingRecords != 1 || tokenTotal(x.Cost) != "未知" || tokenTotal(y.Cost) != "未知" {
		t.Error("reported an exact total when a record is missing")
	}
	if strings.Contains(md, "NaN") || strings.Contains(md, "Inf") {
		t.Error("zero denominator")
	}
}

func TestReportInvalidPair(t *testing.T) {
	cases := mustCases(t)
	pairs := Pairs([]int{2})[:1]
	a, b := reportRecord(t, 2, 1, "A"), reportRecord(t, 2, 1, "B")
	b.Attempts[0].Model = "model-2"
	r, err := BuildReport(cases, pairs, []Record{a, b})
	if err != nil || r.Comparable != 0 || len(r.Pairs[0].Excluded) == 0 {
		t.Fatal("different models compared", err)
	}
	for _, invalid := range [][]Record{{a, a}, {a, reportRecord(t, 2, 2, "B")}, {a, reportRecord(t, 3, 1, "B")}} {
		if _, err := BuildReport(cases, pairs, invalid); err == nil {
			t.Error("accepted duplicate or unrelated execution")
		}
	}
}

func TestReportAnswers(t *testing.T) {
	for _, tc := range []struct {
		id   int
		want []string
	}{
		{4, []string{"等待钱包确认", "预留网络费", "9999496000000000000"}},
		{7, []string{"服务费 未知", "PHX V1", "年化收益率 734"}},
		{11, []string{"请先选择代币合约", "同名代币", "USDC"}},
	} {
		r := reportRecord(t, tc.id, 1, "A")
		got := answerText(r.Answer)
		for _, want := range tc.want {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in %s", want, got)
			}
		}
	}
	a := reportRecord(t, 2, 1, "A")
	v := objectForTest(t, a.Answer)
	v["decision"] = "unrecognized\x60\n\n# heading"
	a.Answer = jsonForTest(t, v)
	r, err := BuildReport(mustCases(t), Pairs([]int{2})[:1], []Record{a})
	if err != nil || strings.Contains(r.Markdown(), "\n# heading") {
		t.Fatal("model output changed document structure", err)
	}
}

func TestReportModelAcrossPairs(t *testing.T) {
	var runs []Record
	for i, model := range []string{"model-1", "model-2", ""} {
		for _, group := range []string{"A", "B"} {
			r := reportRecord(t, 2, i+1, group)
			r.Attempts[0].Model = model
			runs = append(runs, r)
		}
	}
	r, err := BuildReport(mustCases(t), Pairs([]int{2}), runs)
	if err != nil || r.Comparable != 1 || r.Unverified != 2 || !r.Pairs[0].Verified || r.Groups["B"].Cost.Requests != 3 ||
		!strings.Contains(r.Markdown(), "版本不一致") || !strings.Contains(r.Markdown(), "未返回模型版本") {
		t.Error("mixed versions", err, r.Comparable, r.Unverified)
	}
}
