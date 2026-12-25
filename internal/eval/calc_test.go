package eval

import (
	"math/big"
	"strings"
	"testing"
)

func TestCalc(t *testing.T) {
	vars := map[string]string{"balance": "1000000000000000001", "gas": "0x5208", "price": "20000000000"}
	for expr, want := range map[string]string{
		"balance * 30 / 100":                       "300000000000000000",
		"balance - (gas * price * 120 + 99) / 100": "999496000000000001",
		"100 * pow(10, 6)":                         "100000000",
		"0x10 + 10":                                "26",
		"-7 / 3":                                   "-2", "-7 % 3": "-1", "+5 % 3": "2",
		"balance > pow(10,18)": "true", "(2*3) == 5": "false", "-1 <= 0": "true",
		"1 != 1": "false", "2 >= 3": "false", "4 < 5": "true",
		"pow(2,256)-1": new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1)).String(),
	} {
		got, err := Calc(expr, vars)
		if err != nil || got != want {
			t.Errorf("%s: got %q, %v, want %q", expr, got, err, want)
		}
	}
	if vars["balance"] != "1000000000000000001" {
		t.Fatal("changed caller input")
	}
}

func TestCalcLimits(t *testing.T) {
	deep := "1"
	for range 40 {
		deep = "(" + deep + ")"
	}
	wide := "1"
	for range 7 {
		wide = "(" + wide + "+" + wide + ")"
	}
	for _, expr := range []string{
		"", "missing", "3 / 0", "2 % 0", "1.25", "1e18", "1 << 64", "2 ^ 3", "true", "(1<2)+1",
		"pow(2,-1)", "pow(1,257)", "pow(2, pow(10,30))", "pow(2)", "pow(2,3...)", "pow(pow(2,256),256)",
		"1; exit()", "f(1)", "os.Getenv(\"HOME\")", "readFile(\"expected.json\")", "1 /* comment */", "s[0]",
		strings.Repeat(" ", 1025) + "1", deep, wide, strings.Repeat("9", 310),
	} {
		if got, err := Calc(expr, nil); err == nil {
			t.Errorf("accepted %.48q: %s", expr, got)
		}
	}
	for _, vars := range []map[string]string{{"x": "1.2"}, {"x": strings.Repeat("8", 400)}, {"x.y": "5"}, {"x": "2+3"}} {
		if _, err := Calc("x", vars); err == nil {
			t.Fatal("invalid variables accepted")
		}
	}
}
