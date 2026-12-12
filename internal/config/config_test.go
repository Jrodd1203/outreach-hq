package config

import (
	"strings"
	"testing"
)

func env(pairs map[string]string) func(string) string {
	return func(k string) string { return pairs[k] }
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
			want: Config{Env: EnvProduction, HTTPAddr: ":8080"},
		},
		{
			name: "explicit values",
			env:  map[string]string{"APP_ENV": "development", "PORT": "3000"},
			want: Config{Env: EnvDevelopment, HTTPAddr: ":3000"},
		},
		{
			name: "test environment",
			env:  map[string]string{"APP_ENV": "test"},
			want: Config{Env: EnvTest, HTTPAddr: ":8080"},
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
		{
			"reports every problem at once",
			map[string]string{"APP_ENV": "staging", "PORT": "-1"},
			[]string{"APP_ENV", "PORT"},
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
