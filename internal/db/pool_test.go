package db_test

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/Jrodd1203/outreach-hq/internal/db"
	"github.com/Jrodd1203/outreach-hq/internal/dbtest"
)

func TestOpenConnects(t *testing.T) {
	pool, err := db.Open(context.Background(), dbtest.URL(t))
	if err != nil {
		t.Fatalf("db.Open() error = %v", err)
	}
	defer pool.Close()

	var one int
	if err := pool.QueryRow(context.Background(), "SELECT 1").Scan(&one); err != nil {
		t.Fatalf("query: %v", err)
	}
	if one != 1 {
		t.Errorf("SELECT 1 = %d", one)
	}
}

func TestOpenRejectsMalformedURLWithoutLeakingPassword(t *testing.T) {
	_, err := db.Open(context.Background(), "postgres://app:hunter2secret@localhost:notaport/db")
	if err == nil {
		t.Fatal("db.Open() error = nil, want a parse error")
	}
	if !strings.Contains(err.Error(), "parse DATABASE_URL") {
		t.Errorf("error = %q, want it to say the URL could not be parsed", err)
	}
	if strings.Contains(err.Error(), "hunter2secret") {
		t.Errorf("error leaked the password: %q", err)
	}
}

func TestOpenFailsWhenUnreachableWithoutLeakingPassword(t *testing.T) {
	// Listen and close to get a port that refuses connections.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	ln.Close()

	url := fmt.Sprintf("postgres://app:hunter2secret@%s/db?sslmode=disable&connect_timeout=2", addr)
	_, err = db.Open(context.Background(), url)
	if err == nil {
		t.Fatal("db.Open() error = nil, want a connection error")
	}
	if !strings.Contains(err.Error(), "connect to database") {
		t.Errorf("error = %q, want it to say the connection failed", err)
	}
	if strings.Contains(err.Error(), "hunter2secret") {
		t.Errorf("error leaked the password: %q", err)
	}
}
