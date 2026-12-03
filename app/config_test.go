package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestLoadConfigAndMustEnv(t *testing.T) {
	t.Setenv("OAUTH_CLIENT_ID", "client-id")
	t.Setenv("OAUTH_CLIENT_SECRET", "secret")
	t.Setenv("GOVAPI_ENABLED", "true")

	cfg := loadConfig()
	if cfg.ClientID != "client-id" || cfg.ClientSecret != "secret" {
		t.Fatalf("unexpected config loaded: %#v", cfg)
	}
	if got := mustEnv("OAUTH_CLIENT_ID"); got != "client-id" {
		t.Fatalf("expected mustEnv to return client-id, got %q", got)
	}
}

func TestMustEnvMissingFatal(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		_ = mustEnv("MISSING_ENV_FOR_TEST")
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestMustEnvMissingFatal")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1", "MISSING_ENV_FOR_TEST=")
	err := cmd.Run()
	if err == nil {
		t.Fatal("expected subprocess to exit with non-zero status")
	}
	if _, ok := err.(*exec.ExitError); !ok {
		t.Fatalf("expected ExitError, got %T (%v)", err, err)
	}
}

func TestParseBoolEnv(t *testing.T) {
	tests := map[string]bool{
		"1": true, "true": true, "TRUE": true, "yes": true, "on": true,
		"0": false, "false": false, "No": false, "off": false,
		" 1 ": true, "1\r": true, "0\r\n": false, "\ttrue": true,
	}
	for input, want := range tests {
		if got := parseBoolEnv("TEST_FLAG", input); got != want {
			t.Fatalf("parseBoolEnv(%q) = %v, want %v", input, got, want)
		}
	}
}

func TestParseBoolEnvInvalidFatal(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") == "1" {
		_ = parseBoolEnv("TEST_FLAG", "maybe")
		return
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestParseBoolEnvInvalidFatal")
	cmd.Env = append(os.Environ(), "GO_WANT_HELPER_PROCESS=1")
	output, err := cmd.CombinedOutput()
	if _, ok := err.(*exec.ExitError); !ok {
		t.Fatalf("expected the process to exit with an error, got %v", err)
	}
	if !strings.Contains(string(output), "TEST_FLAG") {
		t.Fatalf("expected the error to name the env var, got:\n%s", output)
	}
}

func TestPageFilesEnabledConfig(t *testing.T) {
	t.Setenv("OAUTH_CLIENT_ID", "id")
	t.Setenv("OAUTH_CLIENT_SECRET", "secret")
	t.Setenv("GOVAPI_ENABLED", "0")

	for value, want := range map[string]bool{"": true, "1": true, "0": false, " off\r": false} {
		t.Setenv("PAGE_FILES_ENABLED", value)
		if got := loadConfig().PageFilesEnabled; got != want {
			t.Fatalf("PAGE_FILES_ENABLED=%q: expected %v, got %v", value, want, got)
		}
	}
}
