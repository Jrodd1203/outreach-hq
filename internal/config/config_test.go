package config

import (
	"strings"
	"testing"
)

const testDatabaseURL = "postgres://app:not-a-real-password@localhost:5432/app"

// env builds a getenv function. DATABASE_URL is supplied unless the test sets
// it explicitly, so each case only lists what it is about.
func env(pairs map[string]string) func(string) string {
	return func(k string) string {
		if v, ok := pairs[k]; ok {
			return v
		}
		if k == "DATABASE_URL" {
			return testDatabaseURL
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
			want: Config{Env: EnvProduction, HTTPAddr: ":8080", DatabaseURL: testDatabaseURL},
		},
		{
			name: "explicit values",
			env:  map[string]string{"APP_ENV": "development", "PORT": "3000", "DATABASE_URL": "postgres://other/db"},
			want: Config{Env: EnvDevelopment, HTTPAddr: ":3000", DatabaseURL: "postgres://other/db"},
		},
		{
			name: "test environment",
			env:  map[string]string{"APP_ENV": "test"},
			want: Config{Env: EnvTest, HTTPAddr: ":8080", DatabaseURL: testDatabaseURL},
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
		{
			"reports every problem at once",
			map[string]string{"APP_ENV": "staging", "PORT": "-1", "DATABASE_URL": ""},
			[]string{"APP_ENV", "PORT", "DATABASE_URL"},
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
