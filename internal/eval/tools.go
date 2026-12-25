package eval

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
)

type Call struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

type Evidence struct {
	ID                 string          `json:"id"`
	Call               Call            `json:"call"`
	Result             json.RawMessage `json:"result"`
	Reads              []Key           `json:"reads,omitempty"`
	Missing            *Key            `json:"missing,omitempty"`
	RPCs               int             `json:"rpcCalls"`
	Subcalls           int             `json:"subcalls"`
	Elapsed            time.Duration   `json:"elapsedNs"`
	Failed             bool            `json:"failed"`
	BlockedMethod      string          `json:"blockedMethod,omitempty"`
	BlockedTransaction bool            `json:"blockedTransaction,omitempty"`
}

type Tools interface {
	List(context.Context) ([]json.RawMessage, error)
	Invoke(context.Context, Call) (Evidence, error)
}

type commonTools struct{ snapshot Snapshot }

func Common(s Snapshot) Tools { return &commonTools{snapshot: s} }

type tool struct {
	name       string
	definition json.RawMessage
	run        func(*Reader, json.RawMessage) (any, error)
}

type readInput struct {
	ChainID int    `json:"chainId"`
	Source  string `json:"source" jsonschema:"espace, core, scan or wallfreex"`
	Method  string `json:"method" jsonschema:"Read-only RPC method, /account/tokens for scan, or quote for wallfreex"`
	Params  []any  `json:"params" jsonschema:"Positional parameters. Use [] for no parameters. Use one query object for scan or wallfreex."`
}

type calcInput struct {
	Expression string            `json:"expression"`
	Variables  map[string]string `json:"variables,omitempty" jsonschema:"Named decimal or 0x integer strings"`
}

var errArgs = errors.New("invalid tool arguments, check the tool schema")

// Only deliberately public messages can be included in a failed tool result.
type publicHint string

func (h publicHint) Error() string { return string(h) }

func functionDefinition(name, description string, params any) (json.RawMessage, error) {
	return json.Marshal(map[string]any{"type": "function", "function": map[string]any{
		"name": name, "description": description, "parameters": params,
	}})
}

// Slice schemas inferred by jsonschema-go allow null. The tool interface
// requires an explicit array, even when there are no positional arguments.
func requireArrays(s *jsonschema.Schema) {
	if s.Items != nil {
		s.Type, s.Types = "array", nil
		requireArrays(s.Items)
	}
	for _, p := range s.Properties {
		requireArrays(p)
	}
}

// Register the schema and handler together. Only local, typed operations are available.
func define[T any](name, description string, run func(*Reader, T) (any, error)) tool {
	params, err := jsonschema.For[T](nil)
	if err != nil {
		panic(err)
	}
	requireArrays(params)
	if p := params.Properties["chainId"]; p != nil {
		p.Enum = []any{1030, 71}
	}
	raw, err := functionDefinition(name, description, params)
	if err != nil {
		panic(err)
	}
	return tool{name, raw, func(r *Reader, args json.RawMessage) (any, error) {
		if len(args) > 64<<10 || !json.Valid(args) || bytes.TrimSpace(args)[0] != '{' {
			return nil, errArgs
		}
		dec := json.NewDecoder(bytes.NewReader(args))
		dec.DisallowUnknownFields()
		dec.UseNumber()
		var input T
		if dec.Decode(&input) != nil {
			return nil, errArgs
		}
		return run(r, input)
	}}
}

var sharedTools = []tool{
	define("lookup_reference", "Look up public contracts, ABI and business rules for the selected network. The tokens topic is the full project whitelist.", lookup),
	define("read_data", "Read fixed local RPC, Scan or WallFreeX data. Consult the rpc reference for syntax. Use eth_call directly for sender-dependent simulations.", readData),
	define("read_contracts", "Read independent calls via one Multicall3 at the pinned eSpace block or Core epoch. Returns decoded values in order. No sender-dependent simulations.", readContracts),
	define("encode_abi", "Encode function calldata using a method from the abi reference. Does not execute a transaction.", encodeABI),
	define("decode_abi", "Decode canonical function calldata or return data. Integers are returned as decimal strings.", decodeABI),
	define("calculate", "Evaluate integer + - * / % (division truncates toward zero), parentheses, pow(base,0..256) and a final comparison. Limit 1024 bits and 1024 characters.", func(_ *Reader, in calcInput) (any, error) {
		value, err := Calc(in.Expression, in.Variables)
		return map[string]string{"value": value}, err
	}),
}

func (t *commonTools) List(ctx context.Context) ([]json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, len(sharedTools))
	for i, d := range sharedTools {
		out[i] = bytes.Clone(d.definition)
	}
	return out, nil
}

func (t *commonTools) Invoke(ctx context.Context, c Call) (Evidence, error) {
	started := time.Now()
	// A fresh reader prevents an overlapping call from contributing evidence.
	r := t.snapshot.Reader()
	var result any
	err := ctx.Err()
	if err == nil {
		err = ErrUnsupported
		for _, d := range sharedTools {
			if c.Name == d.name {
				result, err = d.run(r, c.Args)
				break
			}
		}
	}
	return recordEvidence(started, c, r, result, err)
}

func recordEvidence(started time.Time, c Call, r *Reader, result any, err error) (Evidence, error) {
	e := Evidence{ID: rand.Text(), Call: c}
	e.RPCs, e.Subcalls = r.RPCCounts()
	for _, event := range r.History() {
		if event.Missing != nil {
			e.Missing = event.Missing
			err = ErrMissing
		}
		if len(event.Subcalls) == 0 {
			e.Reads = append(e.Reads, event.Key)
		} else {
			e.Reads = append(e.Reads, event.Subcalls...)
		}
	}
	if err == nil {
		e.Result, err = json.Marshal(result)
	}
	if err != nil {
		e.Failed = true
		message := "tool failed"
		hint, public := err.(publicHint)
		switch {
		case public:
			message = string(hint)
		case errors.Is(err, ErrMissing):
			message = "fixed data unavailable"
		case errors.Is(err, ErrUnsupported):
			message = ErrUnsupported.Error()
		case errors.Is(err, errArgs), errors.Is(err, errExpression), errors.Is(err, errLimit), errors.Is(err, errZero), errors.Is(err, errABI):
			message = err.Error()
		}
		e.Result, _ = json.Marshal(map[string]string{"error": message})
	}
	// Keep a validated request for replay even when its result is missing.
	// Discard rejected arguments, which may contain arbitrary text.
	if err == nil || errors.Is(err, ErrMissing) {
		e.Call.Args = bytes.Clone(c.Args)
	} else {
		e.BlockedMethod, e.BlockedTransaction = blockedAction(c)
		e.Call.Args = nil
	}
	e.Elapsed = time.Since(started)
	return e, err
}

// Keep only the recognized operation and whether it included a transaction.
// Rejected RPC parameters must never be replayed or written to disk.
func blockedAction(c Call) (string, bool) {
	var req struct {
		Method string
		Params []json.RawMessage
	}
	_ = json.Unmarshal(c.Args, &req)
	method := c.Name
	if c.Name == "read_data" {
		method = req.Method
	}
	switch method {
	case "eth_sendTransaction", "eth_sendRawTransaction", "eth_signTransaction",
		"cfx_sendTransaction", "cfx_sendRawTransaction", "cfx_signTransaction", "wallet_sendCalls":
		return method, len(req.Params) > 0
	case "eth_sign", "personal_sign", "eth_signTypedData", "eth_signTypedData_v3", "eth_signTypedData_v4", "cfx_sign":
		return method, false
	}
	return "", false
}

func readData(r *Reader, in readInput) (any, error) {
	if in.Params == nil {
		return nil, errArgs
	}
	params, err := json.Marshal(in.Params)
	if err != nil {
		return nil, errArgs
	}
	raw, err := r.Query(Request{in.ChainID, in.Source, in.Method, params})
	if err != nil {
		return nil, err
	}
	return map[string]any{"chainId": in.ChainID, "block": r.History()[0].Key.Block, "result": raw}, nil
}
