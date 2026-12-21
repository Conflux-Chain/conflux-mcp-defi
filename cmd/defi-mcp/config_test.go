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
	const defaultAddr = "127.0.0.1:8080"
	for _, line := range []string{
		"# DEFI_MCP_ADDR=" + defaultAddr,
		"# DEFI_MCP_SCAN_MAINNET_URL=https://evmapi.confluxscan.org",
		"# DEFI_MCP_SCAN_TESTNET_URL=https://evmapi-testnet.confluxscan.org",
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
		defaultMainnet = "https://evmapi.confluxscan.org"
		defaultTestnet = "https://evmapi-testnet.confluxscan.org"
	)
	for _, tc := range []struct {
		name, file, mainnet, testnet, wantMainnet, wantTestnet, wantErr string
	}{
		{"defaults", "", "", "", defaultMainnet, defaultTestnet, ""},
		{"file", "DEFI_MCP_SCAN_MAINNET_URL=https://main.example\nDEFI_MCP_SCAN_TESTNET_URL=https://test.example", "", "", "https://main.example", "https://test.example", ""},
		{"environment override", "DEFI_MCP_SCAN_MAINNET_URL=https://file.example", "https://env.example", "", "https://env.example", defaultTestnet, ""},
		{"invalid mainnet", "", "ftp://main.example", "", "", "", "DEFI_MCP_SCAN_MAINNET_URL"},
		{"mainnet query", "", "https://main.example/api?token=x", "", "", "", "DEFI_MCP_SCAN_MAINNET_URL"},
		{"testnet fragment", "", "", "https://test.example/api#fragment", "", "", "DEFI_MCP_SCAN_TESTNET_URL"},
		{"empty testnet", "DEFI_MCP_SCAN_TESTNET_URL=", "", "", "", "", "DEFI_MCP_SCAN_TESTNET_URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("DEFI_MCP_SCAN_MAINNET_URL", tc.mainnet)
			t.Setenv("DEFI_MCP_SCAN_TESTNET_URL", tc.testnet)
			if tc.mainnet == "" {
				_ = os.Unsetenv("DEFI_MCP_SCAN_MAINNET_URL")
			}
			if tc.testnet == "" {
				_ = os.Unsetenv("DEFI_MCP_SCAN_TESTNET_URL")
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
			if err != nil || cfg.ScanMainnetURL != tc.wantMainnet || cfg.ScanTestnetURL != tc.wantTestnet {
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
