package config

import (
	"strings"
	"testing"
)

const (
	testDatabaseURL = "postgres://app:not-a-real-password@localhost:5432/app"
	testBaseURL     = "https://outreach.example.org"
	testIssuer      = "https://accounts.example"
	// A stand-in secret, recognizable if it ever shows up where it must not.
	testClientSecret = "not-a-real-client-secret"
)

// withOIDC returns c with the identity provider settings the env helper supplies.
func withOIDC(c Config) Config {
	c.OIDCIssuerURL, c.OIDCClientID, c.OIDCClientSecret = testIssuer, "test-client-id", testClientSecret
	return c
}

// noOIDC is the three identity provider variables, all unset.
func noOIDC(extra map[string]string) map[string]string {
	env := map[string]string{"OIDC_ISSUER_URL": "", "OIDC_CLIENT_ID": "", "OIDC_CLIENT_SECRET": ""}
	for k, v := range extra {
		env[k] = v
	}
	return env
}

// env builds a getenv function. DATABASE_URL and APP_BASE_URL are supplied
// unless the test sets them explicitly, so each case only lists what it is about.
func env(pairs map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := pairs[k]; ok {
			return v
		}
		switch k {
		case "DATABASE_URL":
			return testDatabaseURL
		case "APP_BASE_URL":
			return testBaseURL
		case "OIDC_ISSUER_URL":
			return testIssuer
		case "OIDC_CLIENT_ID":
			return "test-client-id"
		case "OIDC_CLIENT_SECRET":
			return testClientSecret
		}
		return ""
	}
}

func TestLoad(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want Config
	}{
		{
			name: "defaults fail closed to production",
			env:  map[string]string{},
			want: withOIDC(Config{Env: EnvProduction, HTTPAddr: ":8080", DatabaseURL: testDatabaseURL, BaseURL: testBaseURL}),
		},
		{
			name: "explicit values",
			env: map[string]string{
				"APP_ENV": "development", "PORT": "3000",
				"DATABASE_URL": "postgres://other/db", "APP_BASE_URL": "http://dev.example.org:3000",
			},
			want: withOIDC(Config{
				Env: EnvDevelopment, HTTPAddr: ":3000",
				DatabaseURL: "postgres://other/db", BaseURL: "http://dev.example.org:3000",
			}),
		},
		{
			name: "test environment",
			env:  map[string]string{"APP_ENV": "test"},
			want: withOIDC(Config{Env: EnvTest, HTTPAddr: ":8080", DatabaseURL: testDatabaseURL, BaseURL: testBaseURL}),
		},
		{
			name: "development defaults the base URL to localhost on the chosen port",
			env:  map[string]string{"APP_ENV": "development", "PORT": "3000", "APP_BASE_URL": ""},
			want: withOIDC(Config{
				Env: EnvDevelopment, HTTPAddr: ":3000",
				DatabaseURL: testDatabaseURL, BaseURL: "http://localhost:3000",
			}),
		},
		{
			name: "a trailing slash on the base URL is dropped",
			env:  map[string]string{"APP_BASE_URL": "https://outreach.example.org/"},
			want: withOIDC(Config{Env: EnvProduction, HTTPAddr: ":8080", DatabaseURL: testDatabaseURL, BaseURL: testBaseURL}),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Load(env(tt.env))
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if got != tt.want {
				t.Errorf("Load() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name     string
		env      map[string]string
		wantErrs []string
	}{
		{"unknown environment", map[string]string{"APP_ENV": "staging"}, []string{"APP_ENV"}},
		{"environment is case sensitive", map[string]string{"APP_ENV": "Production"}, []string{"APP_ENV"}},
		{"non-numeric port", map[string]string{"PORT": "http"}, []string{"PORT"}},
		{"port zero", map[string]string{"PORT": "0"}, []string{"PORT"}},
		{"port out of range", map[string]string{"PORT": "70000"}, []string{"PORT"}},
		{"missing database URL", map[string]string{"DATABASE_URL": ""}, []string{"DATABASE_URL is required"}},
		{"missing base URL in production", map[string]string{"APP_BASE_URL": ""}, []string{"APP_BASE_URL is required"}},
		{"missing base URL in test", map[string]string{"APP_ENV": "test", "APP_BASE_URL": ""}, []string{"APP_BASE_URL is required"}},
		{"plain http in production", map[string]string{"APP_BASE_URL": "http://outreach.example.org"}, []string{"https in production"}},
		{"base URL without a scheme", map[string]string{"APP_BASE_URL": "outreach.example.org"}, []string{"absolute http or https URL"}},
		{"base URL with another scheme", map[string]string{"APP_BASE_URL": "ftp://outreach.example.org"}, []string{"absolute http or https URL"}},
		{"base URL with a path", map[string]string{"APP_BASE_URL": "https://example.org/app"}, []string{"origin only"}},
		{"base URL with a query", map[string]string{"APP_BASE_URL": "https://example.org?x=1"}, []string{"origin only"}},
		{"base URL with credentials", map[string]string{"APP_BASE_URL": "https://user:pw@example.org"}, []string{"origin only"}},
		{
			"reports every problem at once",
			map[string]string{"APP_ENV": "staging", "PORT": "-1", "DATABASE_URL": "", "APP_BASE_URL": "nope"},
			[]string{"APP_ENV", "PORT", "DATABASE_URL", "APP_BASE_URL"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.env))
			if err == nil {
				t.Fatal("Load() error = nil, want an error")
			}
			for _, want := range tt.wantErrs {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not mention %s", err, want)
				}
			}
		})
	}
}

func TestLoadErrorsNeverContainTheDatabaseURL(t *testing.T) {
	_, err := Load(env(map[string]string{"PORT": "bad"}))
	if err == nil {
		t.Fatal("Load() error = nil, want an error")
	}
	if strings.Contains(err.Error(), "not-a-real-password") {
		t.Errorf("error leaked the database URL: %q", err)
	}
}

func TestSecureCookiesFollowsTheScheme(t *testing.T) {
	tests := []struct {
		baseURL string
		want    bool
	}{
		{"https://outreach.example.org", true},
		{"http://localhost:8080", false},
	}
	for _, tt := range tests {
		if got := (Config{BaseURL: tt.baseURL}).SecureCookies(); got != tt.want {
			t.Errorf("SecureCookies() with %s = %v, want %v", tt.baseURL, got, tt.want)
		}
	}
}

func TestLoadIdentityProviderSettings(t *testing.T) {
	t.Run("development and test may run without an identity provider", func(t *testing.T) {
		for _, env := range []string{"development", "test"} {
			cfg, err := Load(envFromMap(noOIDC(map[string]string{"APP_ENV": env})))
			if err != nil {
				t.Fatalf("%s: Load() error = %v", env, err)
			}
			if cfg.OIDCConfigured() {
				t.Errorf("%s: OIDCConfigured() = true with nothing set", env)
			}
		}
	})

	t.Run("a configured provider is reported, with the callback address derived from the base URL", func(t *testing.T) {
		cfg, err := Load(env(map[string]string{"OIDC_ISSUER_URL": "https://accounts.example/"}))
		if err != nil {
			t.Fatalf("Load() error = %v", err)
		}
		if !cfg.OIDCConfigured() || cfg.OIDCIssuerURL != "https://accounts.example" {
			t.Errorf("issuer = %q, configured = %v; want the issuer without its trailing slash", cfg.OIDCIssuerURL, cfg.OIDCConfigured())
		}
		if got, want := cfg.OIDCRedirectURL(), "https://outreach.example.org/auth/callback"; got != want {
			t.Errorf("OIDCRedirectURL() = %q, want %q", got, want)
		}
	})

	rejected := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"production without an identity provider", noOIDC(nil), "required in production"},
		{"only the issuer", noOIDC(map[string]string{"APP_ENV": "test", "OIDC_ISSUER_URL": testIssuer}), "must be set together"},
		{"no secret", map[string]string{"OIDC_CLIENT_SECRET": ""}, "must be set together"},
		{"no client ID", map[string]string{"OIDC_CLIENT_ID": ""}, "must be set together"},
		{"an issuer that is not a URL", map[string]string{"OIDC_ISSUER_URL": "accounts.example"}, "must be an absolute URL"},
		{"an issuer over plain http in production", map[string]string{"OIDC_ISSUER_URL": "http://accounts.example"}, "https in production"},
		{"an issuer with a query", map[string]string{"OIDC_ISSUER_URL": "https://accounts.example?x=1"}, "must not have a query"},
	}
	for _, tt := range rejected {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.env))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Load() error = %v, want it to contain %q", err, tt.want)
			}
			if strings.Contains(err.Error(), testClientSecret) {
				t.Errorf("error leaked the client secret: %q", err)
			}
		})
	}

	t.Run("a local stand-in over plain http is allowed outside production", func(t *testing.T) {
		if _, err := Load(env(map[string]string{"APP_ENV": "test", "OIDC_ISSUER_URL": "http://127.0.0.1:9999"})); err != nil {
			t.Errorf("Load() error = %v, want nil", err)
		}
	})
}

// envFromMap builds a getenv that supplies only what is in pairs, plus the
// database and base URLs every configuration needs.
func envFromMap(pairs map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := pairs[k]; ok {
			return v
		}
		switch k {
		case "DATABASE_URL":
			return testDatabaseURL
		case "APP_BASE_URL":
			return testBaseURL
		}
		return ""
	}
}
