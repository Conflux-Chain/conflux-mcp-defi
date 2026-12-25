package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/rpc"
)

var (
	ErrUnsupported = errors.New("request outside the read-only fixture")
	ErrMissing     = errors.New("missing fixture")
)

type Key struct {
	ChainID                       int
	Source, Block, Method, Params string
}

// A snapshot is immutable after construction. The supported keys are independent
// of the results so missing data cannot look like a bad request or a revert.
type Snapshot struct {
	chainID       int
	hash          common.Hash
	number, epoch string
	records       map[Key]json.RawMessage
	supported     map[Key]bool // true for a recorded EVM revert
}

func (s Snapshot) Read(k Key) (json.RawMessage, error) {
	v := s.records[k]
	if len(v) == 0 {
		return nil, ErrMissing
	}
	return bytes.Clone(v), nil
}

type Request struct {
	ChainID        int
	Source, Method string
	Params         json.RawMessage
}

type Response struct {
	Data json.RawMessage
	Err  error
}

type ReadEvent struct {
	Key      Key
	Subcalls []Key
	Missing  *Key
}

// Each execution has its own evidence, including concurrent DEX reads.
type Reader struct {
	s               Snapshot
	mu              sync.Mutex
	history         []ReadEvent
	calls, subcalls int
}

func (s Snapshot) Reader() *Reader { return &Reader{s: s} }

// RPCCounts includes rejected attempts without retaining invalid parameters.
// Scan and route HTTP requests are separate from the RPC budget.
func (r *Reader) RPCCounts() (calls, subcalls int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls, r.subcalls
}

func (r *Reader) History() []ReadEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := slices.Clone(r.history)
	for i, e := range out {
		out[i].Subcalls = slices.Clone(e.Subcalls)
		if e.Missing != nil {
			k := *e.Missing
			out[i].Missing = &k
		}
	}
	return out
}

// CheckPair also sees errors swallowed by an upstream client or a fallback.
func CheckPair(a, b *Reader) error {
	for _, r := range []*Reader{a, b} {
		for _, e := range r.History() {
			if k := e.Missing; k != nil {
				return fmt.Errorf("%w: %s %s at %s", ErrMissing, k.Source, k.Method, k.Block)
			}
		}
	}
	return nil
}

// Call implements the existing eSpace RPC interface without a network client.
func (r *Reader) Call(ctx context.Context, id int, method string, result any, args ...any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if args == nil {
		args = []any{}
	}
	params, err := json.Marshal(args)
	if err != nil {
		return err
	}
	data, err := r.Query(Request{id, "espace", method, params})
	if err != nil {
		return err
	}
	return json.Unmarshal(data, result)
}

func (r *Reader) Batch(batch []Request) []Response {
	out := make([]Response, len(batch))
	for i, q := range batch {
		out[i].Data, out[i].Err = r.Query(q)
	}
	return out
}

func (r *Reader) Query(q Request) (json.RawMessage, error) {
	var e ReadEvent
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		if q.Source == "espace" || q.Source == "core" {
			r.calls++
			r.subcalls += len(e.Subcalls)
		}
		if e.Key.Method != "" {
			r.history = append(r.history, e)
		}
	}()
	key, tx, err := r.s.normalize(q)
	if err != nil {
		return nil, err
	}
	aggregate := tx != nil && key.Method != "eth_estimateGas" && r.s.isAggregate(key.Source, *tx)
	if _, ok := r.s.supported[key]; !ok && !aggregate {
		return nil, ErrUnsupported
	}
	e.Key = key
	if aggregate {
		return r.s.aggregate(key.Source, *tx, &e)
	}
	return r.s.lookup(key, &e)
}

func (s Snapshot) lookup(k Key, e *ReadEvent) (json.RawMessage, error) {
	reverted, ok := s.supported[k]
	if !ok {
		return nil, ErrUnsupported
	}
	raw, err := s.Read(k)
	if err != nil {
		e.Missing = &k
		return nil, err
	}
	if reverted {
		var data hexutil.Bytes
		if err := json.Unmarshal(raw, &data); err != nil {
			return nil, err
		}
		return nil, &rpc.RevertError{Data: data}
	}
	return raw, nil
}

type callParams struct {
	From  string `json:"from,omitempty"`
	To    string `json:"to"`
	Data  string `json:"data,omitempty"`
	Value string `json:"value,omitempty"`
}

// Canonical encoding for keys constructed from typed parameters or decoded JSON.
func (s Snapshot) key(source, method string, args ...any) Key {
	block := s.hash.Hex()
	if source == "core" {
		block = s.epoch
	}
	if args == nil {
		args = []any{}
	}
	b, _ := json.Marshal(args)
	return Key{s.chainID, source, block, method, string(b)}
}

func (s Snapshot) pinned(source string, v any) bool {
	if source == "core" {
		return s.epoch != "" && (v == s.epoch || v == "latest_state")
	}
	switch tag := v.(type) {
	case string:
		return tag == "latest" || strings.EqualFold(tag, s.number)
	case map[string]any:
		hash, ok := tag["blockHash"].(string)
		return ok && strings.EqualFold(hash, s.hash.Hex()) && (len(tag) == 1 || len(tag) == 2 && tag["requireCanonical"] == true)
	}
	return false
}

func (s Snapshot) normalize(q Request) (Key, *callParams, error) {
	if q.ChainID != s.chainID || len(q.Params) > 1<<20 || !json.Valid(q.Params) {
		return Key{}, nil, ErrUnsupported
	}
	var args []any
	dec := json.NewDecoder(bytes.NewReader(q.Params))
	dec.UseNumber()
	if dec.Decode(&args) != nil || args == nil {
		return Key{}, nil, ErrUnsupported
	}
	switch q.Method {
	case "eth_call", "eth_estimateGas", "cfx_call":
		want := 2
		if q.Method == "eth_estimateGas" {
			want = 1
		}
		if len(args) != want || want == 2 && !s.pinned(q.Source, args[1]) {
			return Key{}, nil, ErrUnsupported
		}
		if q.Source != "espace" && q.Source != "core" || (q.Source == "core") != (q.Method == "cfx_call") {
			return Key{}, nil, ErrUnsupported
		}
		fields, ok := args[0].(map[string]any)
		if !ok {
			return Key{}, nil, ErrUnsupported
		}
		var tx callParams
		for name, v := range fields {
			str, ok := v.(string)
			if !ok || str == "" {
				return Key{}, nil, ErrUnsupported
			}
			str = strings.ToLower(str)
			switch name {
			case "from":
				tx.From = str
			case "to":
				tx.To = str
			case "value":
				if str != "0x0" {
					tx.Value = str
				}
			case "data":
				if str != "0x" {
					tx.Data = str
				}
			default:
				return Key{}, nil, ErrUnsupported
			}
		}
		return s.key(q.Source, q.Method, tx), &tx, nil
	case "eth_getBalance", "eth_getCode":
		if len(args) != 2 || !s.pinned(q.Source, args[1]) {
			return Key{}, nil, ErrUnsupported
		}
		args = args[:1]
	case "eth_getBlockByNumber":
		if len(args) == 2 && args[0] == "latest" {
			args[0] = s.number
		}
	}
	for i, v := range args {
		switch x := v.(type) {
		case string:
			if strings.HasPrefix(x, "0x") {
				args[i] = strings.ToLower(x)
			}
		case map[string]any:
			for k, v := range x {
				if str, ok := v.(string); ok && strings.HasPrefix(str, "0x") {
					x[k] = strings.ToLower(str)
				}
			}
		}
	}
	return s.key(q.Source, q.Method, args...), nil, nil
}
