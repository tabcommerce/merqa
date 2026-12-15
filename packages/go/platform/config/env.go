package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// String returns the trimmed value of key, or fallback when it is unset or blank.
func String(key string, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

// Required returns the trimmed value of key, or an error naming the missing key.
func Required(key string) (string, error) {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return "", fmt.Errorf("%s is required", key)
	}
	return value, nil
}

// Int parses key as an integer, or returns fallback when it is unset or blank.
func Int(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", key, err)
	}
	return value, nil
}

// ListenAddress turns PORT-style values ("8080", ":8080", "127.0.0.1:8080")
// into a net.Listen address.
func ListenAddress(port string) string {
	port = strings.TrimSpace(port)
	if strings.Contains(port, ":") {
		return port
	}
	return ":" + port
}

// The environments APP_ENV names. Only Development relaxes protections (plain-http cookies, private
// network egress, unisolated rendering, an origin open without the Edge); test and production are strict.
const (
	Development = "development"
	Test        = "test"
	Production  = "production"
)

// Environment returns APP_ENV, which is required and must be development, test or production.
func Environment() (string, error) {
	switch env := String("APP_ENV", ""); env {
	case Development, Test, Production:
		return env, nil
	case "":
		return "", fmt.Errorf("APP_ENV is required: development, test or production")
	default:
		return "", fmt.Errorf("APP_ENV must be development, test or production, not %q", env)
	}
}
