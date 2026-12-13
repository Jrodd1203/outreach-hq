package mail

import (
	"errors"
	"testing"
)

func TestNormalizeAddress(t *testing.T) {
	valid := map[string]string{
		"lead@example.org":           "lead@example.org",
		"  Lead@Example.ORG \n":      "lead@example.org",
		"first.last+tag@example.org": "first.last+tag@example.org",
	}
	for in, want := range valid {
		got, err := NormalizeAddress(in)
		if err != nil || got != want {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want %q, nil", in, got, err, want)
		}
	}

	invalid := []string{
		"", "   ", "not-an-email", "@example.org", "lead@",
		"Sample Lead <lead@example.org>",
		"<lead@example.org>",
		"a@example.org, b@example.org",
		"lead@example.org extra",
	}
	for _, in := range invalid {
		if got, err := NormalizeAddress(in); !errors.Is(err, ErrInvalidAddress) {
			t.Errorf("NormalizeAddress(%q) = %q, %v; want ErrInvalidAddress", in, got, err)
		}
	}
}
