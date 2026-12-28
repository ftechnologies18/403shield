package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestGenererFixtureRust — régénère la fixture inter-langages lue par les
// tests Rust (worker-rs/tests/fixtures/go-backup.enc, clé de test 000102…1f).
func TestGenererFixtureRust(t *testing.T) {
	bk := &backupFile{
		Version:     1,
		GeneratedAt: "2026-12-28T03:00:00Z",
		Tables: map[string]backupTable{
			"admin_users": {Rows: []string{
				`{"id":"u1","name":"Admin","role":"admin"}`,
				`{"id":"u2","name":"Ops","role":"ops"}`,
			}},
		},
	}
	out := filepath.Join("..", "..", "worker-rs", "tests", "fixtures", "go-backup.enc")
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		t.Fatalf("mkdir : %v", err)
	}
	if err := writeEncrypted(out, "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f", bk); err != nil {
		t.Fatalf("writeEncrypted : %v", err)
	}
}
