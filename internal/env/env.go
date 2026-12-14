// Package env reads the configuration of a service from its environment (externalized configuration).
package env

import (
	"os"
	"strconv"
	"strings"
)

// The values of APP_ENV that change how a service behaves.
const (
	Production  = "production"
	Development = "development"
)

// String is the variable's value, or def when it is unset or empty.
func String(name, def string) string {
	if value := strings.TrimSpace(os.Getenv(name)); value != "" {
		return value
	}

	return def
}

// Int is the variable's value as a positive integer, or def when it is unset, empty or not a positive integer.
func Int(name string, def int) int {
	value, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil || value <= 0 {
		return def
	}

	return value
}

// Bool is whether the variable is "true", or def when it is unset or empty.
func Bool(name string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "":
		return def
	case "true", "1", "yes":
		return true
	default:
		return false
	}
}

// AppEnv is APP_ENV: production, development, test or anything else.
func AppEnv() string {
	return String("APP_ENV", "")
}

// IsProduction is whether APP_ENV is production.
func IsProduction() bool {
	return AppEnv() == Production
}
