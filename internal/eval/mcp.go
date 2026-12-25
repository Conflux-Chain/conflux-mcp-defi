package eval

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/pospool"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/scan"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/swappi"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/infra/wallfreex"
	defi "github.com/Conflux-Chain/conflux-mcp-defi/internal/mcp"
	"github.com/Conflux-Chain/conflux-mcp-defi/internal/service"
)

type mcpTools struct {
	common Tools
	reader *Reader
	addr   string
	client *http.Client
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// One tool call at a time. A tool can still issue parallel reads internally.
	mu          sync.Mutex
	session     *mcp.ClientSession
	definitions []json.RawMessage
	outputs     map[string]*jsonschema.Resolved
}

// WithMCP prepares one isolated execution. Only List connects the MCP client,
// so discovery is part of the timed work and DEX initialization is not.
func WithMCP(ctx context.Context, s Snapshot, common Tools) (Tools, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if common == nil || (s.chainID != 1030 && s.chainID != 71) {
		return nil, nil, ErrUnsupported
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	addr := listener.Addr().String()
	base := "http://" + addr
	client := &http.Client{
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	reader := s.Reader()
	sw := swappi.NewClient(reader)
	wall := wallfreex.NewClient(reader, client, base+"/quote")
	err = sw.Refresh(ctx, s.chainID)
	if err == nil {
		err = wall.Verify(ctx, s.chainID)
	}
	for _, e := range reader.take().history {
		if e.Missing != nil {
			err = ErrMissing
			break
		}
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		listener.Close()
		return nil, nil, err
	}
	core, err := pospool.NewCoreClient(base+"/core", base+"/core")
	if err != nil {
		listener.Close()
		return nil, nil, err
	}
	pools := service.NewPoSService(reader, core)
	assets := service.NewAssetService(scan.NewClient(base, base, client), pools)
	mux := http.NewServeMux()
	reader.upstreams(mux)
	mux.Handle("/mcp", defi.NewHandlerWithPoS(assets, service.NewTransferService(reader), service.NewApprovalService(reader),
		service.NewSwapService(sw, wall, reader), service.NewTransactionService(reader), pools))

	life, cancel := context.WithCancel(ctx)
	t := &mcpTools{common: common, reader: reader, addr: addr, client: client, ctx: life, cancel: cancel, done: make(chan struct{})}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	served := make(chan struct{})
	go func() {
		_ = srv.Serve(listener)
		close(served)
		cancel()
	}()
	context.AfterFunc(life, func() {
		_ = srv.Close()
		<-served
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.session != nil {
			_ = t.session.Close()
		}
		core.Close()
		client.CloseIdleConnections()
		close(t.done)
	})
	return t, func() {
		cancel()
		<-t.done
	}, nil
}

// Detach the completed call's history and counters together, including
// failed RPC attempts. Clients keep their DEX caches and the same Reader.
func (r *Reader) take() *Reader {
	r.mu.Lock()
	defer r.mu.Unlock()
	batch := &Reader{s: r.s, history: r.history, calls: r.calls, subcalls: r.subcalls}
	r.history, r.calls, r.subcalls = nil, 0, 0
	return batch
}

func (t *mcpTools) List(ctx context.Context) ([]json.RawMessage, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.ctx.Err(); err != nil {
		return nil, err
	}
	list, err := t.common.List(ctx)
	if err != nil {
		return nil, err
	}
	if t.session == nil {
		if err := t.discover(ctx); err != nil {
			return nil, err
		}
	}
	for _, d := range t.definitions {
		list = append(list, bytes.Clone(d))
	}
	return list, nil
}

func (t *mcpTools) discover(ctx context.Context) error {
	client := mcp.NewClient(&mcp.Implementation{Name: "defi-eval", Version: "dev"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint: "http://" + t.addr + "/mcp", HTTPClient: t.client, DisableStandaloneSSE: true, MaxRetries: -1,
	}, nil)
	if err != nil {
		return err
	}
	defer func() {
		if t.session == nil {
			_ = session.Close()
		}
	}()
	outputs := map[string]*jsonschema.Resolved{}
	var definitions []json.RawMessage
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return err
		}
		if tool == nil || tool.Name == "" || tool.InputSchema == nil || outputs[tool.Name] != nil {
			return errors.New("invalid MCP tool definition")
		}
		for _, d := range sharedTools {
			if tool.Name == d.name {
				return errors.New("duplicate tool name")
			}
		}
		raw, err := json.Marshal(tool.OutputSchema)
		var schema jsonschema.Schema
		if err != nil || json.Unmarshal(raw, &schema) != nil || schema.Type != "object" {
			return errors.New("missing or invalid MCP output schema")
		}
		outputs[tool.Name], err = schema.Resolve(nil)
		if err != nil {
			return err
		}
		definition, err := functionDefinition(tool.Name, tool.Description, tool.InputSchema)
		if err != nil {
			return err
		}
		definitions = append(definitions, definition)
	}
	if len(definitions) == 0 {
		return errors.New("no MCP tools discovered")
	}
	t.session, t.definitions, t.outputs = session, definitions, outputs
	return nil
}

func (t *mcpTools) Invoke(ctx context.Context, c Call) (Evidence, error) {
	started := time.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := t.ctx.Err(); err != nil {
		return recordEvidence(started, c, t.reader.s.Reader(), nil, err)
	}
	output := t.outputs[c.Name]
	if output == nil {
		return t.common.Invoke(ctx, c)
	}
	result, err := t.call(ctx, c, output)
	return recordEvidence(started, c, t.reader.take(), result, err)
}

func (t *mcpTools) call(ctx context.Context, c Call, output *jsonschema.Resolved) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// Even static lookups (whitelist) must stay on this case's network.
	var input struct {
		ChainID int `json:"chainId"`
	}
	if len(c.Args) > 64<<10 || json.Unmarshal(c.Args, &input) != nil || input.ChainID != t.reader.s.chainID {
		return nil, errArgs
	}
	result, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: c.Name, Arguments: c.Args})
	if err != nil {
		// An interrupted HTTP handler may still be draining. Never attribute
		// its reads to another tool.
		t.cancel()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("MCP request failed")
	}
	return toolResult(result, output)
}

var errMCPResult = errors.New("invalid MCP tool result")
var unsafeHint = regexp.MustCompile(`(?i)[[:cntrl:]]|://|authorization|bearer\s|api[_ -]?key|private[_ -]?key|password|secret|cookie|panic:|goroutine \d+`)

func toolResult(r *mcp.CallToolResult, output *jsonschema.Resolved) (any, error) {
	if r == nil || len(r.Content) != 1 {
		return nil, errMCPResult
	}
	block, ok := r.Content[0].(*mcp.TextContent)
	if !ok || block == nil {
		return nil, errMCPResult
	}
	if r.IsError {
		// The in-process handler replaces validation and service errors with
		// public hints. Never forward transport errors or mixed content.
		hint := strings.TrimSpace(block.Text)
		if r.StructuredContent != nil || hint == "" || len(hint) > 512 || unsafeHint.MatchString(hint) {
			return nil, errMCPResult
		}
		return nil, publicHint(hint)
	}
	if output == nil || r.StructuredContent == nil {
		return nil, errMCPResult
	}
	dec := json.NewDecoder(strings.NewReader(block.Text))
	dec.UseNumber()
	// Compare exact JSON numbers with the SDK. Only the schema validator
	// needs the default json.Unmarshal representation.
	var text, instance any
	if dec.Decode(&text) != nil || !reflect.DeepEqual(text, r.StructuredContent) ||
		json.Unmarshal([]byte(block.Text), &instance) != nil || output.Validate(instance) != nil {
		return nil, errMCPResult
	}
	return r.StructuredContent, nil
}
