package service

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestWhitelistMatchesSpec(t *testing.T) {
	doc, err := os.ReadFile("../../docs/iterations/001-token-whitelist/whitelist.md")
	if err != nil {
		t.Fatal(err)
	}
	// Match the approved table in order, independently of the compiled list.
	row := regexp.MustCompile(`(?m)^\| ([^|]+) \| ([^|]+) \| ([0-9]+) \| \[.(0x[0-9A-Fa-f]{40}).\]\(https://[^ ]+\) \| .+https://`)
	for _, tc := range []struct {
		chainID, count int
	}{
		{1030, 17},
		{71, 12},
	} {
		t.Run(strconv.Itoa(tc.chainID), func(t *testing.T) {
			_, section, ok := strings.Cut(string(doc), "（"+strconv.Itoa(tc.chainID)+"）")
			section, _, _ = strings.Cut(section, "## ")
			rows := row.FindAllStringSubmatch(section, -1)
			if !ok || len(rows) != tc.count {
				t.Fatalf("expected %d documented contracts with sources, got %d", tc.count, len(rows))
			}
			tokens, err := ListWhitelistedTokens(tc.chainID)
			if err != nil || len(tokens) != len(rows) {
				t.Fatalf("got %d tokens, err %v, want %d", len(tokens), err, len(rows))
			}
			seen := make(map[string]bool)
			for i, tok := range tokens {
				r := rows[i]
				if tok.Symbol != r[1] || tok.Name != r[2] || strconv.Itoa(int(tok.Decimals)) != r[3] || tok.Address != r[4] {
					t.Errorf("token %d: %+v does not match %v", i, tok, r[1:])
				}
				addr := strings.ToLower(tok.Address)
				if seen[addr] {
					t.Errorf("duplicate address %s", addr)
				}
				seen[addr] = true
			}
		})
	}
}

func TestWhitelistRejectsUnsupportedNetwork(t *testing.T) {
	for _, id := range []int{-1, 0, 1} {
		if tokens, err := ListWhitelistedTokens(id); err == nil || tokens != nil {
			t.Errorf("chain %d: got %v, %v", id, tokens, err)
		}
	}
}

func TestWhitelistReturnsIndependentResults(t *testing.T) {
	for _, id := range []int{71, 1030} {
		tokens, err := ListWhitelistedTokens(id)
		if err != nil || len(tokens) == 0 {
			t.Fatalf("chain %d: empty result or error %v", id, err)
		}
		first := tokens[0]
		tokens[0] = Token{}
		next, err := ListWhitelistedTokens(id)
		if err != nil || len(next) == 0 || next[0] != first {
			t.Errorf("chain %d: query changed subsequent results", id)
		}
	}
}
