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

	// The three OIDC values identify this application to the identity
	// provider people sign in with. They are all set or all empty.
	OIDCIssuerURL string
	OIDCClientID  string
	// OIDCClientSecret is a secret: never log it or put it in an error message.
	OIDCClientSecret string
}

// OIDCConfigured reports whether an identity provider is configured, and so
// whether people can sign in through one.
func (c Config) OIDCConfigured() bool {
	return c.OIDCIssuerURL != ""
}

// OIDCRedirectURL is where the identity provider sends the browser back to.
// It must be registered with the provider exactly as returned here.
func (c Config) OIDCRedirectURL() string {
	return c.BaseURL + "/auth/callback"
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

	issuer, clientID, clientSecret := getenv("OIDC_ISSUER_URL"), getenv("OIDC_CLIENT_ID"), getenv("OIDC_CLIENT_SECRET")
	if err := checkOIDC(issuer, clientID, clientSecret, env); err != nil {
		errs = append(errs, err)
	}

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return Config{
		Env:              env,
		HTTPAddr:         addr,
		DatabaseURL:      databaseURL,
		BaseURL:          baseURL,
		OIDCIssuerURL:    strings.TrimRight(issuer, "/"),
		OIDCClientID:     clientID,
		OIDCClientSecret: clientSecret,
	}, nil
}

// checkOIDC validates the identity provider settings. They come as a set:
// some but not all is a mistake. Production must have them, because without
// an identity provider nobody can sign in. The issuer must use HTTPS except
// in development and test, where a local stand-in is allowed.
//
// The returned errors name variables and never include the client secret.
func checkOIDC(issuer, clientID, clientSecret string, env Env) error {
	set := 0
	for _, v := range []string{issuer, clientID, clientSecret} {
		if v != "" {
			set++
		}
	}
	switch {
	case set == 0 && env == EnvProduction:
		return errors.New("OIDC_ISSUER_URL, OIDC_CLIENT_ID, and OIDC_CLIENT_SECRET are required in production")
	case set == 0:
		return nil
	case set != 3:
		return errors.New("OIDC_ISSUER_URL, OIDC_CLIENT_ID, and OIDC_CLIENT_SECRET must be set together")
	}

	u, err := url.Parse(issuer)
	switch {
	case err != nil, u.Host == "", u.Scheme != "http" && u.Scheme != "https":
		return errors.New("OIDC_ISSUER_URL must be an absolute URL such as https://accounts.google.com")
	case u.RawQuery != "", u.Fragment != "", u.User != nil:
		return errors.New("OIDC_ISSUER_URL must not have a query, fragment, or credentials")
	case env == EnvProduction && u.Scheme != "https":
		return errors.New("OIDC_ISSUER_URL must use https in production")
	}
	return nil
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
