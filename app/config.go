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
}

func loadConfig() Config {
	return Config{
		ClientID:      mustEnv("OAUTH_CLIENT_ID"),
		ClientSecret:  mustEnv("OAUTH_CLIENT_SECRET"),
		GovAPIEnabled: parseBoolEnv(mustEnv("GOVAPI_ENABLED")),
	}
}

// mustEnv ensures an environment variable is set
func mustEnv(key string) string {
	val := os.Getenv(key)
	if val == "" {
		log.Fatalf("missing required env var: %s", key)
	}
	return val
}

// parseBoolEnv parses a string as a bool (1, true, yes, on = true; 0, false, no, off = false).
// Surrounding whitespace is ignored, including a trailing \r from an env file
// saved with Windows line endings.
func parseBoolEnv(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		log.Fatalf("invalid boolean value for env var: %q", val)
		return false
	}
}
