// Package eval runs paired Agent evaluations against fixed data.
package eval

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

const caseCount = 12

//go:embed cases/inputs.json
var inputsJSON []byte

//go:embed cases/upstreams.json
var upstreamsJSON []byte

//go:embed cases/expected.json
var expectedJSON []byte

// Case marshals to the model's public input only.
type Case struct {
	ID       int             `json:"-"`
	Version  string          `json:"-"`
	ChainID  int             `json:"chainId"`
	Prompt   string          `json:"prompt"`
	Input    json.RawMessage `json:"context"`
	Upstream json.RawMessage `json:"-"`
	Expected json.RawMessage `json:"-"`
}

// Clone gives each execution its own copy, including retries in a new session.
func (c Case) Clone() Case {
	c.Input = bytes.Clone(c.Input)
	c.Upstream = bytes.Clone(c.Upstream)
	c.Expected = bytes.Clone(c.Expected)
	return c
}

type caseFile struct {
	Version string      `json:"version"`
	Cases   []caseEntry `json:"cases"`
}

type caseEntry struct {
	ID      int             `json:"id"`
	ChainID int             `json:"chainId"`
	Data    json.RawMessage `json:"data"`
}

// Only these user-supplied fields may enter the conversation.
type publicContext struct {
	Owner       string `json:"owner,omitempty"`
	Recipient   string `json:"recipient,omitempty"`
	Spender     string `json:"spender,omitempty"`
	Token       string `json:"token,omitempty"`
	TxHash      string `json:"txHash,omitempty"`
	SlippageBps *int   `json:"slippageBps,omitempty"`
	Quote       *struct {
		ChainID      int    `json:"chainId"`
		DEX          string `json:"dex"`
		TokenIn      string `json:"tokenIn"`
		TokenOut     string `json:"tokenOut"`
		AmountIn     string `json:"amountIn"`
		QuotedAmount string `json:"quotedAmount"`
	} `json:"quote,omitempty"`
}

func LoadCases() ([]Case, error) {
	return loadCases(inputsJSON, upstreamsJSON, expectedJSON)
}

func loadCases(inputs, upstreams, expected []byte) ([]Case, error) {
	in, err := parseCaseFile("inputs", inputs)
	if err != nil {
		return nil, err
	}
	up, err := parseCaseFile("upstreams", upstreams)
	if err != nil {
		return nil, err
	}
	want, err := parseCaseFile("expected", expected)
	if err != nil {
		return nil, err
	}
	if in.Version != up.Version || in.Version != want.Version {
		return nil, fmt.Errorf("case version mismatch: inputs=%q upstreams=%q expected=%q", in.Version, up.Version, want.Version)
	}

	cases := make([]Case, caseCount)
	for i, row := range in.Cases {
		if row.ChainID != up.Cases[i].ChainID || row.ChainID != want.Cases[i].ChainID {
			return nil, fmt.Errorf("case %d: chainId mismatch", row.ID)
		}
		cases[i] = Case{
			ID: row.ID, ChainID: row.ChainID, Version: in.Version,
			Upstream: up.Cases[i].Data, Expected: want.Cases[i].Data,
		}
		if err := cases[i].readInput(row.Data); err != nil {
			return nil, fmt.Errorf("inputs case %d: %w", row.ID, err)
		}
	}
	return cases, nil
}

// Index each file independently so row order never determines the match.
func parseCaseFile(name string, raw []byte) (caseFile, error) {
	var f caseFile
	if err := json.Unmarshal(raw, &f); err != nil {
		return caseFile{}, fmt.Errorf("%s: %w", name, err)
	}
	if strings.TrimSpace(f.Version) == "" || len(f.Cases) != caseCount {
		return caseFile{}, fmt.Errorf("%s: require a version and %d cases", name, caseCount)
	}
	ordered := make([]caseEntry, caseCount)
	for _, row := range f.Cases {
		if row.ID < 1 || row.ID > caseCount || ordered[row.ID-1].ID != 0 {
			return caseFile{}, fmt.Errorf("%s: invalid or duplicate ID %d", name, row.ID)
		}
		if row.ChainID != 1030 && row.ChainID != 71 {
			return caseFile{}, fmt.Errorf("%s case %d: unsupported chainId %d", name, row.ID, row.ChainID)
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(row.Data, &fields) != nil || len(fields) == 0 {
			return caseFile{}, fmt.Errorf("%s case %d: require a nonempty object", name, row.ID)
		}
		ordered[row.ID-1] = row
	}
	f.Cases = ordered
	return f, nil
}

func (c *Case) readInput(data []byte) error {
	var in struct {
		Prompt  string         `json:"prompt"`
		Context *publicContext `json:"context"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		return err
	}
	if strings.TrimSpace(in.Prompt) == "" || in.Context == nil {
		return fmt.Errorf("missing prompt or context")
	}
	if q := in.Context.Quote; q != nil && q.ChainID != c.ChainID {
		return fmt.Errorf("quote chainId mismatch")
	}
	c.Prompt = in.Prompt
	var err error
	c.Input, err = json.Marshal(in.Context)
	return err
}

type Pair struct {
	ID, Round     int
	First, Second string
}

// SelectPairs uses ID zero for a full run. A pilot needs a specific case.
func SelectPairs(id int, pilot bool) ([]Pair, error) {
	if id == 0 && !pilot {
		ids := make([]int, caseCount)
		for i := range ids {
			ids[i] = i + 1
		}
		return Pairs(ids), nil
	}
	if id < 1 || id > caseCount {
		return nil, fmt.Errorf("select a case from 1 to %d", caseCount)
	}
	pairs := Pairs([]int{id})
	if pilot {
		return pairs[:1], nil
	}
	return pairs, nil
}

// Pairs alternates the starting group across case boundaries.
func Pairs(ids []int) []Pair {
	out := make([]Pair, 0, len(ids)*3)
	for _, id := range ids {
		for round := 1; round <= 3; round++ {
			a, b := "A", "B"
			if len(out)%2 == 1 {
				a, b = b, a
			}
			out = append(out, Pair{id, round, a, b})
		}
	}
	return out
}
