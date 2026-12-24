package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestStartScript(t *testing.T) {
	// Keep builds, logs and .env out of the developer's checkout.
	dir := t.TempDir()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "go.sum", "cmd", "internal"} {
		if err := os.Symlink(filepath.Join(root, name), filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.CopyFS(filepath.Join(dir, "scripts"), os.DirFS(filepath.Join(root, "scripts"))); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()

	// Keep background DEX warmups off public RPC endpoints.
	env := slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "DEFI_MCP_") })
	for _, key := range []string{"RPC_MAINNET", "RPC_TESTNET", "CORE_RPC_MAINNET", "WALLFREEX_QUOTE"} {
		env = append(env, "DEFI_MCP_"+key+"_URL=http://127.0.0.1:1")
	}
	run := func(success bool, overrides ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, filepath.Join(dir, "scripts/start.sh"))
		cmd.Dir = dir
		cmd.Env = append(env, overrides...)
		cmd.WaitDelay = 5 * time.Second
		out, err := cmd.CombinedOutput()
		if (err == nil) != success || (!success && len(out) == 0) {
			t.Fatalf("start.sh %v: %v\n%s", overrides, err, out)
		}
		return string(out)
	}
	start := func(overrides ...string) *os.Process {
		t.Helper()
		out := run(true, overrides...)
		match := regexp.MustCompile(`kill ([1-9][0-9]*)\b`).FindStringSubmatch(out)
		if match == nil {
			t.Fatalf("missing stop command: %s", out)
		}
		pid, err := strconv.Atoi(match[1])
		if err != nil || pid <= 1 {
			t.Fatalf("invalid PID: %s", out)
		}
		binary, err := os.Readlink("/proc/" + match[1] + "/exe")
		if err != nil || binary != filepath.Join(dir, ".run/defi-mcp") {
			t.Fatalf("unexpected service PID %d: %q %v", pid, binary, err)
		}
		process, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = process.Signal(syscall.SIGTERM) })
		if !strings.Contains(out, addr) || !strings.Contains(out, ".log") {
			t.Fatalf("missing address or log: %s", out)
		}
		return process
	}
	health := func() {
		t.Helper()
		client := &http.Client{Timeout: 3 * time.Second}
		resp, err := client.Get("http://" + addr + "/health")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 || string(b) != "OK" {
			t.Fatalf("health: %d %q %v", resp.StatusCode, b, err)
		}
	}

	override := "DEFI_MCP_ADDR=" + addr
	first := start(override) // No .env.
	if err := first.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	health()
	run(false, override) // A healthy old process must not hide a bind failure.
	health()
	if err := first.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(override+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run(false, "DEFI_MCP_ADDR=invalid")
	run(false, "GOFLAGS=-invalid-build-flag")
	start()
	health()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "startup-test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: "http://" + addr + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil || !slices.ContainsFunc(list.Tools, func(tool *mcp.Tool) bool { return tool.Name == "list_whitelisted_tokens" }) {
		t.Fatalf("tool discovery: %v %v", list, err)
	}
	got := callMCPTool(t, ctx, session, "list_whitelisted_tokens", map[string]int{"chainId": 71})
	tokens, _ := got["tokens"].([]any)
	if got["chainId"] != json.Number("71") || len(tokens) == 0 {
		t.Fatalf("testnet whitelist: %v", got)
	}
}
