// Package config loads and validates process configuration from the environment.
//
// Only deployment settings live here. Campaign settings (names, dates, targets)
// are data and are never read from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"strconv"
)

// Env is the deployment environment the process runs in.
type Env string

const (
	EnvDevelopment Env = "development"
	EnvTest        Env = "test"
	EnvProduction  Env = "production"
)

// Config holds validated process configuration.
type Config struct {
	Env      Env
	HTTPAddr string
	// DatabaseURL is a PostgreSQL connection string. It contains a password:
	// never log it or include it in an error message.
	DatabaseURL string
}

// Load reads configuration through getenv, which has the signature of os.Getenv.
// It reports every invalid value at once so an operator can fix them in one pass.
func Load(getenv func(string) string) (Config, error) {
	var errs []error

	env, err := parseEnv(getenv("APP_ENV"))
	if err != nil {
		errs = append(errs, err)
	}

	addr, err := parseAddr(getenv("PORT"))
	if err != nil {
		errs = append(errs, err)
	}

	// Only presence is checked here. The value is parsed when the pool is
	// opened, by code that knows how to report problems without the password.
	databaseURL := getenv("DATABASE_URL")
	if databaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return Config{Env: env, HTTPAddr: addr, DatabaseURL: databaseURL}, nil
}

// parseEnv defaults to production so that a deployment missing APP_ENV never
// enables development-only behavior.
func parseEnv(v string) (Env, error) {
	switch Env(v) {
	case "":
		return EnvProduction, nil
	case EnvDevelopment, EnvTest, EnvProduction:
		return Env(v), nil
	default:
		return "", fmt.Errorf("APP_ENV must be development, test, or production, got %q", v)
	}
}

func parseAddr(port string) (string, error) {
	if port == "" {
		port = "8080"
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", fmt.Errorf("PORT must be a number from 1 to 65535, got %q", port)
	}
	return net.JoinHostPort("", port), nil
}
