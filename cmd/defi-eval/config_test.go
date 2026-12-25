package main

import (
	"os"
	"strings"
	"testing"
)

var testEnv = map[string]string{"DEFI_EVAL_BASE_URL": "https://local.invalid/v1", "DEFI_EVAL_MODEL": "local", "DEFI_EVAL_API_KEY": "fake-credential"}

func sandbox(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	for key := range testEnv {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func dotEnv(t *testing.T, value string) {
	t.Helper()
	if err := os.WriteFile(".env", []byte(value), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigSources(t *testing.T) {
	example, err := os.ReadFile("../../.env.example")
	if err != nil {
		t.Fatal(err)
	}
	sandbox(t)
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted missing config")
	}
	var file string
	for k, v := range testEnv {
		if !strings.Contains(string(example), k+"=dummy_value") {
			t.Errorf("missing placeholder %s", k)
		}
		file += k + "=" + v + "\n"
	}
	dotEnv(t, file)
	model, err := loadConfig()
	if err != nil || model.Model != "local" || model.APIKey != "fake-credential" || model.BaseURL != "https://local.invalid/v1" {
		t.Fatal("file config", err)
	}
	dotEnv(t, string(example))
	if _, err := loadConfig(); err == nil {
		t.Error("accepted dummy credentials")
	}
	for k, v := range testEnv {
		t.Setenv(k, v)
	}
	model, err = loadConfig()
	if err != nil || model.Model != "local" {
		t.Error("environment should override file", err)
	}
	for k, v := range testEnv {
		for _, bad := range []string{"", "  ", "dummy_value"} {
			t.Setenv(k, bad)
			if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), k) {
				t.Error(k, "accepted invalid value")
			}
		}
		t.Setenv(k, v)
	}
	for _, bad := range []string{"file:///tmp", "https://", "https://local:99999", "http://x?token=secret", "http://u:secret@host", "https://host#secret", "https://x/ bad"} {
		t.Setenv("DEFI_EVAL_BASE_URL", bad)
		if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "DEFI_EVAL_BASE_URL") || strings.Contains(err.Error(), "secret") {
			t.Error("invalid URL", err)
		}
	}
}

func TestConfigUnreadable(t *testing.T) {
	for _, badFile := range []bool{false, true} {
		t.Run(map[bool]string{true: "broken", false: "directory"}[badFile], func(t *testing.T) {
			sandbox(t)
			for k, v := range testEnv {
				t.Setenv(k, v)
			}
			if _, err := loadConfig(); err != nil {
				t.Fatal(err)
			}
			if badFile {
				dotEnv(t, "DEFI_EVAL_MODEL='secret")
			} else if err := os.Mkdir(".env", 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), ".env") || strings.Contains(err.Error(), "secret") {
				t.Fatal(err)
			}
		})
	}
}
