// Package config loads and validates process configuration from the environment.
//
// Only deployment settings live here. Campaign settings (names, dates, targets)
// are data and are never read from the environment.
package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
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
	// BaseURL is the public origin of the application, such as
	// "https://outreach.example.org". It has no path and no trailing slash.
	BaseURL string
}

// SecureCookies reports whether cookies must carry the Secure attribute,
// which is whenever the application is served over HTTPS.
func (c Config) SecureCookies() bool {
	return strings.HasPrefix(c.BaseURL, "https://")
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

	baseURL, err := parseBaseURL(getenv("APP_BASE_URL"), env, getenv("PORT"))
	if err != nil {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return Config{Env: env, HTTPAddr: addr, DatabaseURL: databaseURL, BaseURL: baseURL}, nil
}

// parseBaseURL validates APP_BASE_URL. Only development may leave it unset,
// and production must use HTTPS: session cookies are never sent in the clear.
func parseBaseURL(raw string, env Env, port string) (string, error) {
	if raw == "" {
		if env != EnvDevelopment {
			return "", errors.New("APP_BASE_URL is required outside development")
		}
		if port == "" {
			port = "8080"
		}
		return "http://localhost:" + port, nil
	}

	u, err := url.Parse(raw)
	switch {
	case err != nil, u.Host == "", u.Scheme != "http" && u.Scheme != "https":
		return "", errors.New("APP_BASE_URL must be an absolute http or https URL such as https://outreach.example.org")
	case u.Path != "" && u.Path != "/", u.RawQuery != "", u.Fragment != "", u.User != nil:
		return "", errors.New("APP_BASE_URL must be an origin only: no path, query, fragment, or credentials")
	case env == EnvProduction && u.Scheme != "https":
		return "", errors.New("APP_BASE_URL must use https in production")
	}
	return u.Scheme + "://" + u.Host, nil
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
