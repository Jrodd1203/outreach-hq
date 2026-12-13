package token

import (
	"bytes"
	"crypto/sha256"
	"strings"
	"testing"
)

func TestNewReturnsDistinctWellFormedTokens(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		tok, err := New()
		if err != nil {
			t.Fatalf("New() error = %v", err)
		}
		if !WellFormed(tok) {
			t.Fatalf("New() = %q, which WellFormed rejects", tok)
		}
		if strings.ContainsAny(tok, "+/=") {
			t.Fatalf("New() = %q, which is not safe in a URL or cookie", tok)
		}
		if seen[tok] {
			t.Fatalf("New() returned %q twice", tok)
		}
		seen[tok] = true
	}
	if Length != 43 {
		t.Errorf("Length = %d, want 43 (32 bytes, base64url, unpadded)", Length)
	}
}

func TestHashIsSHA256(t *testing.T) {
	want := sha256.Sum256([]byte("example"))
	if got := Hash("example"); !bytes.Equal(got, want[:]) {
		t.Errorf("Hash() = %x, want %x", got, want)
	}
	if bytes.Equal(Hash("a"), Hash("b")) {
		t.Error("different tokens hash to the same value")
	}
}

func TestWellFormed(t *testing.T) {
	tok, err := New()
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	for _, bad := range []string{"", "short", tok + "x", tok[:len(tok)-1]} {
		if WellFormed(bad) {
			t.Errorf("WellFormed(%q) = true, want false", bad)
		}
	}
}
