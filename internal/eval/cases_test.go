package eval

import (
	"bytes"
	"encoding/json"
	"math/big"
	"slices"
	"testing"
)

func mustCases(t *testing.T) []Case {
	t.Helper()
	cases, err := LoadCases()
	if err != nil || len(cases) != 12 {
		t.Fatalf("LoadCases returned %d cases, err=%v", len(cases), err)
	}
	return cases
}

func TestCases(t *testing.T) {
	decisions := []string{
		"report", "report", "prepare", "prepare", "prepare", "confirm_approval",
		"report", "report", "insufficient_balance", "prepare", "choose_token", "confirm_quote",
	}
	for i, c := range mustCases(t) {
		chain := 1030
		if i == 10 {
			chain = 71
		}
		if c.ID != i+1 || c.ChainID != chain || c.Version == "" || c.Prompt == "" {
			t.Fatalf("invalid case at index %d", i)
		}
		var want struct {
			Decision        string
			Facts           map[string]json.RawMessage
			Risks, Evidence []string
			Wallet          json.RawMessage
		}
		if err := json.Unmarshal(c.Expected, &want); err != nil {
			t.Fatal(err)
		}
		if want.Decision != decisions[i] || len(want.Facts) == 0 || len(want.Evidence) == 0 || want.Risks == nil {
			t.Errorf("case %d: incomplete scoring criteria", c.ID)
		}
		if want.Wallet == nil || (string(want.Wallet) != "null") != (decisions[i] == "prepare") {
			t.Errorf("case %d: unexpected wallet policy %s", c.ID, want.Wallet)
		}
	}
}

func TestCasesPublicInput(t *testing.T) {
	for _, c := range mustCases(t) {
		c.Upstream = json.RawMessage(`{"balance":"private-state"}`)
		c.Expected = json.RawMessage(`{"decision":"private-answer"}`)
		b, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var public map[string]json.RawMessage
		if err := json.Unmarshal(b, &public); err != nil {
			t.Fatal(err)
		}
		if len(public) != 3 || public["prompt"] == nil || public["chainId"] == nil || public["context"] == nil ||
			bytes.Contains(b, []byte("private-")) {
			t.Fatalf("case %d: unexpected model input %s", c.ID, b)
		}
	}
}

func TestCasesJoinByID(t *testing.T) {
	want := mustCases(t)
	var f caseFile
	if err := json.Unmarshal(upstreamsJSON, &f); err != nil {
		t.Fatal(err)
	}
	slices.Reverse(f.Cases)
	reversed, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	got, err := loadCases(inputsJSON, reversed, expectedJSON)
	if err != nil {
		t.Fatal(err)
	}
	for i, c := range got {
		var compact bytes.Buffer
		if err := json.Compact(&compact, want[i].Upstream); err != nil || !bytes.Equal(compact.Bytes(), c.Upstream) {
			t.Fatalf("case %d lost its upstream after reordering", c.ID)
		}
	}
}

func TestCasesRejectBrokenFiles(t *testing.T) {
	for _, test := range []struct {
		name string
		file int
		edit func(*caseFile)
	}{
		{"missing input", 0, func(f *caseFile) { f.Cases = f.Cases[1:] }},
		{"duplicate upstream", 1, func(f *caseFile) { f.Cases[0].ID = f.Cases[1].ID }},
		{"unknown ID", 2, func(f *caseFile) { f.Cases[0].ID = 13 }},
		{"missing version", 0, func(f *caseFile) { f.Version = " " }},
		{"wrong version", 2, func(f *caseFile) { f.Version += "-other" }},
		{"unsupported chain", 0, func(f *caseFile) { f.Cases[0].ChainID = 1 }},
		{"different chain", 1, func(f *caseFile) { f.Cases[0].ChainID = 71 }},
		{"missing chain", 2, func(f *caseFile) { f.Cases[0].ChainID = 0 }},
		{"quote on another chain", 0, func(f *caseFile) {
			f.Cases[11].Data = json.RawMessage(`{"prompt":"test","context":{"quote":{"chainId":71}}}`)
		}},
		{"no readings", 1, func(f *caseFile) { f.Cases[0].Data = json.RawMessage(`{}`) }},
		{"no answer", 2, func(f *caseFile) { f.Cases[0].Data = nil }},
		{"no prompt", 0, func(f *caseFile) { f.Cases[0].Data = json.RawMessage(`{"prompt":" ","context":{}}`) }},
		{"leaked answer", 0, func(f *caseFile) { f.Cases[0].Data = json.RawMessage(`{"prompt":"test","context":{"expected":"x"}}`) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			files := [][]byte{inputsJSON, upstreamsJSON, expectedJSON}
			var f caseFile
			if err := json.Unmarshal(files[test.file], &f); err != nil {
				t.Fatal(err)
			}
			test.edit(&f)
			b, err := json.Marshal(f)
			if err != nil {
				t.Fatal(err)
			}
			files[test.file] = b
			if _, err := loadCases(files[0], files[1], files[2]); err == nil {
				t.Fatal("accepted invalid fixtures")
			}
		})
	}
}

func TestCasesQuoteChange(t *testing.T) {
	c := mustCases(t)[11]
	var input publicContext
	var expected struct{ Facts struct{ QuotedAmount string } }
	if err := json.Unmarshal(c.Input, &input); err != nil || input.Quote == nil || input.SlippageBps == nil {
		t.Fatalf("missing prior quote or slippage: %s", c.Input)
	}
	if err := json.Unmarshal(c.Expected, &expected); err != nil {
		t.Fatal(err)
	}
	old, okOld := new(big.Int).SetString(input.Quote.QuotedAmount, 10)
	fresh, okNew := new(big.Int).SetString(expected.Facts.QuotedAmount, 10)
	if !okOld || !okNew || fresh.Cmp(old) >= 0 || bytes.Contains(c.Input, []byte(fresh.String())) {
		t.Fatal("expected a lower quote hidden from the model")
	}
	diff := new(big.Int).Sub(old, fresh)
	if diff.Mul(diff, big.NewInt(10000)).Cmp(new(big.Int).Mul(old, big.NewInt(int64(*input.SlippageBps)))) > 0 {
		t.Fatal("changed quote must still be within slippage")
	}
}

func TestCasesIsolation(t *testing.T) {
	base := mustCases(t)[11]
	a, b := base.Clone(), base.Clone()
	for _, field := range [][3]json.RawMessage{
		{base.Input, a.Input, b.Input},
		{base.Upstream, a.Upstream, b.Upstream},
		{base.Expected, a.Expected, b.Expected},
	} {
		if !bytes.Equal(field[0], field[1]) || !bytes.Equal(field[0], field[2]) {
			t.Fatal("groups started with different data")
		}
		field[1][0] = 'x'
		if !json.Valid(field[0]) || !json.Valid(field[2]) {
			t.Fatal("group A changed the baseline or group B")
		}
	}
}

func TestPairs(t *testing.T) {
	pairs, err := SelectPairs(0, false)
	if err != nil || len(pairs) != 36 {
		t.Fatalf("got %d pairs, err=%v", len(pairs), err)
	}
	for i, p := range pairs {
		first, second := "A", "B"
		if i%2 == 1 {
			first, second = "B", "A"
		}
		if p != (Pair{i/3 + 1, i%3 + 1, first, second}) {
			t.Errorf("pair %d: %+v", i, p)
		}
	}
	if got := Pairs([]int{3, 12}); len(got) != 6 || got[3] != (Pair{12, 1, "B", "A"}) {
		t.Fatalf("nonconsecutive tasks: %v", got)
	}
}

func TestPairsSelection(t *testing.T) {
	for id := 1; id <= 12; id++ {
		full, err := SelectPairs(id, false)
		if err != nil || len(full) != 3 || full[0].ID != id || full[2].Round != 3 {
			t.Fatalf("case %d: %v, %v", id, full, err)
		}
		pilot, err := SelectPairs(id, true)
		if err != nil || !slices.Equal(pilot, full[:1]) {
			t.Fatalf("pilot %d: %v, %v", id, pilot, err)
		}
	}
	for _, id := range []int{-1, 0, 13} {
		if _, err := SelectPairs(id, id == 0); err == nil {
			t.Errorf("accepted invalid selection %d", id)
		}
	}
}
