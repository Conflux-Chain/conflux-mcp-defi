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
	caller := t.TempDir()
	script := filepath.Join(dir, "scripts", "start.sh")
	// Stub only the pull. Build and run the real server without touching a remote.
	const git = "#!/bin/sh\necho \"git $*\"\nexit \"${PULL_EXIT:-0}\"\n"
	if err := os.WriteFile(filepath.Join(caller, "git"), []byte(git), 0755); err != nil {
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
	for _, key := range []string{"RPC_MAINNET", "RPC_TESTNET", "CORE_RPC_MAINNET", "CORE_RPC_TESTNET", "WALLFREEX_QUOTE"} {
		env = append(env, "DEFI_MCP_"+key+"_URL=http://127.0.0.1:1")
	}
	env = append(env, "PATH="+caller+":"+os.Getenv("PATH"), "PULL_EXIT=0")
	run := func(update bool, overrides ...string) (string, error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, script)
		if update {
			cmd.Args = append(cmd.Args, "-u")
		}
		cmd.Dir = caller
		cmd.Env = append(env, overrides...)
		cmd.WaitDelay = 5 * time.Second
		out, err := cmd.CombinedOutput()
		if ctx.Err() != nil || slices.Contains(strings.Split(string(out), "\n"), "git pull --ff-only") != update {
			t.Fatalf("unexpected update behavior: %v, %v\n%s", cmd.Args, err, out)
		}
		return string(out), err
	}
	runDir := filepath.Join(dir, "run")
	pidFile := filepath.Join(runDir, "defi-mcp.pid")
	readPID := func() int {
		t.Helper()
		data, err := os.ReadFile(pidFile)
		if err != nil {
			t.Fatal(err)
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
		if err != nil || pid <= 1 {
			t.Fatalf("invalid PID file: %q", data)
		}
		return pid
	}
	var previousLog string
	checkLog := func(want string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(runDir, "defi-mcp.log"))
		added, ok := strings.CutPrefix(string(data), previousLog)
		if err != nil || !ok || !strings.Contains(added, want) {
			t.Fatalf("expected appended log %q: %v\n%s", want, err, data)
		}
		previousLog = string(data)
		return added
	}
	start := func(update bool, overrides ...string) *os.Process {
		t.Helper()
		out, err := run(update, overrides...)
		if err != nil {
			t.Fatalf("start.sh: %v\n%s", err, out)
		}
		pid := readPID()
		binary, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
		if err != nil || binary != filepath.Join(runDir, "defi-mcp") {
			t.Fatalf("unexpected service PID %d: %q %v\n%s", pid, binary, err, out)
		}
		process, err := os.FindProcess(pid)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = process.Signal(syscall.SIGTERM) })
		restart := previousLog != ""
		added := checkLog("Listening on " + addr + " version=")
		if restart && (!strings.Contains(added, "SIGTERM") || !strings.Contains(added, "stopped normally")) {
			t.Fatalf("missing shutdown logs on restart: %s", added)
		}
		if strings.Contains(added, "WallFreeX") {
			t.Fatalf("unexpected deployment check log: %s", added)
		}
		if !strings.Contains(out, "PID: "+strconv.Itoa(pid)) || !strings.Contains(out, addr) {
			t.Fatalf("missing PID or address: %s", out)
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
	first := start(true, override) // Fresh build, no .env.
	if err := first.Signal(syscall.SIGHUP); err != nil {
		t.Fatal(err)
	}
	health()
	// A failed update must leave both the original process and PID file intact.
	for _, tc := range []struct{ failure, want string }{
		{"PULL_EXIT=1", "git pull --ff-only"},
		{"GOFLAGS=-invalid-build-flag", "invalid-build-flag"},
	} {
		out, err := run(true, override, tc.failure)
		if err == nil || !strings.Contains(out, tc.want) || readPID() != first.Pid {
			t.Fatalf("update with %s: %v\n%s", tc.failure, err, out)
		}
		health()
	}

	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(override+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// Plain restart must work without Git or a build, using the project's .env.
	script, err = filepath.Rel(caller, script)
	if err != nil {
		t.Fatal(err)
	}
	checkStopped := func(pid int) {
		t.Helper()
		if _, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe"); !os.IsNotExist(err) {
			t.Fatalf("previous service PID %d still present: %v", pid, err)
		}
	}
	second := start(false, "PULL_EXIT=1", "GOFLAGS=-invalid-build-flag")
	checkStopped(first.Pid)
	health()

	// A successful update also restarts. The environment overrides .env.
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("DEFI_MCP_ADDR=invalid\n"), 0600); err != nil {
		t.Fatal(err)
	}
	updated := start(true, override)
	checkStopped(second.Pid)
	health()
	checkStartupMCP(t, addr)

	// Leave the service listening, as if another application owned this port.
	// Detach the PID file before each launch. Only the new log records prove failure.
	for _, tc := range []struct{ address, want string }{
		{addr, "cannot listen on DEFI_MCP_ADDR"},
		{"invalid", "DEFI_MCP_ADDR must be"},
		{"bad/secret-value:37001", "cannot listen on DEFI_MCP_ADDR"},
	} {
		if err := os.Remove(pidFile); err != nil {
			t.Fatal(err)
		}
		run(false, "DEFI_MCP_ADDR="+tc.address)
		if added := checkLog(tc.want); strings.Contains(added, "secret-value") {
			t.Fatalf("invalid configuration echoed in log: %s", added)
		}
	}
	if err := updated.Signal(syscall.Signal(0)); err != nil {
		t.Fatal(err)
	}
	health()
}

func checkStartupMCP(t *testing.T, addr string) {
	t.Helper()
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
