package main

import (
	"os"
	"strings"
	"testing"
)

func TestListenAddress(t *testing.T) {
	example, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	const defaultAddr = "127.0.0.1:37001"
	for _, line := range []string{
		"# DEFI_MCP_ADDR=" + defaultAddr,
		"# DEFI_MCP_WALLFREEX_QUOTE_URL=https://cdnqxybj18.execute-api.ap-southeast-1.amazonaws.com/prod/quote",
		"# DEFI_MCP_SCAN_MAINNET_URL=https://evmapi.confluxscan.org",
		"# DEFI_MCP_SCAN_TESTNET_URL=https://evmapi-testnet.confluxscan.org",
		"# DEFI_MCP_RPC_MAINNET_URL=https://evm.confluxrpc.com",
		"# DEFI_MCP_RPC_TESTNET_URL=https://evmtestnet.confluxrpc.com",
		"# DEFI_MCP_CORE_RPC_MAINNET_URL=https://main.confluxrpc.com",
	} {
		if !strings.Contains(string(example), line) {
			t.Fatalf("example missing %q, got %q", line, example)
		}
	}

	for _, tc := range []struct {
		name, file, env, want, wantErr string
	}{
		{"no file", "", "", defaultAddr, ""},
		{"copied example", string(example), "", defaultAddr, ""},
		{"file", "DEFI_MCP_ADDR='[::1]:8081'", "", "[::1]:8081", ""},
		{"environment", "", ":8082", ":8082", ""},
		{"override", "DEFI_MCP_ADDR=invalid", "localhost:8083", "localhost:8083", ""},
		{"bad file", "DEFI_MCP_ADDR='broken", ":8084", "", ".env"},
		{"empty file value", "DEFI_MCP_ADDR=", "", "", "DEFI_MCP_ADDR"},
		{"missing port", "", "127.0.0.1", "", "DEFI_MCP_ADDR"},
		{"invalid port", "", ":65536", "", "DEFI_MCP_ADDR"},
		{"non-numeric port", "", ":http", "", "DEFI_MCP_ADDR"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("DEFI_MCP_ADDR", tc.env)
			if tc.env == "" {
				if err := os.Unsetenv("DEFI_MCP_ADDR"); err != nil {
					t.Fatal(err)
				}
			}
			if tc.file != "" {
				if err := os.WriteFile(".env", []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			addr, err := listenAddress()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || addr != "" {
					t.Fatalf("got (%q, %v), want error mentioning %s", addr, err, tc.wantErr)
				}
				return
			}
			if err != nil || addr != tc.want {
				t.Fatalf("got (%q, %v), want %q", addr, err, tc.want)
			}
		})
	}
}

func TestServiceConfig(t *testing.T) {
	const (
		defaultMainnet    = "https://evmapi.confluxscan.org"
		defaultTestnet    = "https://evmapi-testnet.confluxscan.org"
		defaultRPCMainnet = "https://evm.confluxrpc.com"
		defaultRPCTestnet = "https://evmtestnet.confluxrpc.com"
	)
	for _, tc := range []struct {
		name, file, mainnet, testnet, rpcMainnet, rpcTestnet, wantMainnet, wantTestnet, wantRPCMainnet, wantRPCTestnet, wantErr string
	}{
		{"defaults", "", "", "", "", "", defaultMainnet, defaultTestnet, defaultRPCMainnet, defaultRPCTestnet, ""},
		{"file", "DEFI_MCP_SCAN_MAINNET_URL=https://main.example\nDEFI_MCP_SCAN_TESTNET_URL=https://test.example\nDEFI_MCP_RPC_MAINNET_URL=https://rpc-main.example\nDEFI_MCP_RPC_TESTNET_URL=https://rpc-test.example", "", "", "", "", "https://main.example", "https://test.example", "https://rpc-main.example", "https://rpc-test.example", ""},
		{"environment override", "DEFI_MCP_SCAN_MAINNET_URL=https://file.example\nDEFI_MCP_RPC_MAINNET_URL=https://rpc-file.example", "https://env.example", "", "https://rpc-env.example", "", "https://env.example", defaultTestnet, "https://rpc-env.example", defaultRPCTestnet, ""},
		{"invalid mainnet", "", "ftp://main.example", "", "", "", "", "", "", "", "DEFI_MCP_SCAN_MAINNET_URL"},
		{"mainnet query", "", "https://main.example/api?token=x", "", "", "", "", "", "", "", "DEFI_MCP_SCAN_MAINNET_URL"},
		{"testnet fragment", "", "", "https://test.example/api#fragment", "", "", "", "", "", "", "DEFI_MCP_SCAN_TESTNET_URL"},
		{"invalid RPC", "", "", "", "ftp://rpc.example", "", "", "", "", "", "DEFI_MCP_RPC_MAINNET_URL"},
		{"empty testnet", "DEFI_MCP_SCAN_TESTNET_URL=\nDEFI_MCP_RPC_TESTNET_URL=", "", "", "", "", "", "", "", "", "DEFI_MCP_SCAN_TESTNET_URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("DEFI_MCP_SCAN_MAINNET_URL", tc.mainnet)
			t.Setenv("DEFI_MCP_SCAN_TESTNET_URL", tc.testnet)
			t.Setenv("DEFI_MCP_RPC_MAINNET_URL", tc.rpcMainnet)
			t.Setenv("DEFI_MCP_RPC_TESTNET_URL", tc.rpcTestnet)
			if tc.mainnet == "" {
				_ = os.Unsetenv("DEFI_MCP_SCAN_MAINNET_URL")
			}
			if tc.testnet == "" {
				_ = os.Unsetenv("DEFI_MCP_SCAN_TESTNET_URL")
			}
			if tc.rpcMainnet == "" {
				_ = os.Unsetenv("DEFI_MCP_RPC_MAINNET_URL")
			}
			if tc.rpcTestnet == "" {
				_ = os.Unsetenv("DEFI_MCP_RPC_TESTNET_URL")
			}
			if tc.file != "" {
				if err := os.WriteFile(".env", []byte(tc.file), 0600); err != nil {
					t.Fatal(err)
				}
			}
			cfg, err := loadConfig()
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got error %v, want mention %s", err, tc.wantErr)
				}
				return
			}
			if err != nil || cfg.ScanMainnetURL != tc.wantMainnet || cfg.ScanTestnetURL != tc.wantTestnet || cfg.RPCMainnetURL != tc.wantRPCMainnet || cfg.RPCTestnetURL != tc.wantRPCTestnet {
				t.Fatalf("got %+v, %v", cfg, err)
			}
		})
	}
}

func TestUnreadableEnv(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir(".env", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := listenAddress(); err == nil || !strings.Contains(err.Error(), ".env") {
		t.Fatalf("unreadable .env: %v", err)
	}
}

func TestCoreRPCConfig(t *testing.T) {
	const k = "DEFI_MCP_CORE_RPC_MAINNET_URL"
	t.Chdir(t.TempDir())
	t.Setenv(k, "")
	if err := os.Unsetenv(k); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		c, err := loadConfig()
		if err != nil || c.CoreRPCMainnetURL != want {
			t.Fatal(c, err)
		}
	}
	check("https://main.confluxrpc.com")
	if err := os.WriteFile(".env", []byte(k+"=https://file.example"), 0600); err != nil {
		t.Fatal(err)
	}
	check("https://file.example")
	t.Setenv(k, "https://env.example")
	check("https://env.example")
	for _, s := range []string{"", "ftp://bad", "https://user@host"} {
		t.Setenv(k, s)
		if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), k) {
			t.Fatal(s, err)
		}
	}
}

func TestWallFreeXConfig(t *testing.T) {
	const key = "DEFI_MCP_WALLFREEX_QUOTE_URL"
	t.Chdir(t.TempDir())
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		cfg, err := loadConfig()
		if err != nil || cfg.WallFreeXQuoteURL != want {
			t.Fatalf("url=%q err=%v", cfg.WallFreeXQuoteURL, err)
		}
	}
	check("https://cdnqxybj18.execute-api.ap-southeast-1.amazonaws.com/prod/quote")
	if err := os.WriteFile(".env", []byte(key+"=https://file.example/quote"), 0600); err != nil {
		t.Fatal(err)
	}
	check("https://file.example/quote")
	t.Setenv(key, "https://env.example/quote")
	check("https://env.example/quote")
	for _, v := range []string{"", "https://user@example.org/quote", "invalid"} {
		t.Setenv(key, v)
		if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), key) {
			t.Fatal(v, err)
		}
	}
}
