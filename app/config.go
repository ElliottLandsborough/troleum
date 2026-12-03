// Configuration read from environment variables.
package main

import (
	"log"
	"os"
	"strings"
)

type Config struct {
	ClientID      string
	ClientSecret  string
	GovAPIEnabled bool
	// PageFilesEnabled turns the on-disk page cache (json/*.json) on or off.
	// Optional, default on.
	PageFilesEnabled bool
}

func loadConfig() Config {
	return Config{
		ClientID:         mustEnv("OAUTH_CLIENT_ID"),
		ClientSecret:     mustEnv("OAUTH_CLIENT_SECRET"),
		GovAPIEnabled:    parseBoolEnv("GOVAPI_ENABLED", mustEnv("GOVAPI_ENABLED")),
		PageFilesEnabled: optionalBoolEnv("PAGE_FILES_ENABLED", true),
	}
}

// optionalBoolEnv parses an optional boolean env var, returning def if unset.
func optionalBoolEnv(key string, def bool) bool {
	val := os.Getenv(key)
	if strings.TrimSpace(val) == "" {
		return def
	}
	return parseBoolEnv(key, val)
}

// mustEnv returns an environment variable, exiting if it is unset or empty.
func mustEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("missing required env var: %s", key)
	}
	return val
}

// parseBoolEnv parses the value of env var key as a bool (1, true, yes, on =
// true; 0, false, no, off = false), exiting with an error naming key if it is
// anything else. Surrounding whitespace is ignored, including a trailing \r
// from an env file saved with Windows line endings.
func parseBoolEnv(key, val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		log.Fatalf("invalid boolean value for env var %s: %q (use 1/0, true/false, yes/no or on/off)", key, val)
		return false
	}
}
