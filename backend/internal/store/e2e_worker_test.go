// E2E de la capacité backup.export (N°358) — GÉRÉ par TEST_DATABASE_URL et
// WORKER_BIN (chemin du binaire worker-rs). Sans ces variables : sauté.
//
// Chaîne complète : enqueue Go → worker Rust (claims SKIP LOCKED, export,
// chiffrement, statut confirmé en base) → vérifications Go (statut done,
// fichier produit, en-tête mikbackup).
package store

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestE2EBackupExport(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	bin := os.Getenv("WORKER_BIN")
	if dsn == "" || bin == "" {
		t.Skip("TEST_DATABASE_URL et WORKER_BIN requises — E2E sauté")
	}
	outDir := t.TempDir()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("ouverture : %v", err)
	}
	defer db.Close()
	p := &PG{db: db, hashes: map[string]map[string]uint64{}}
	if err := p.ensureSchema(); err != nil {
		t.Fatalf("ensureSchema : %v", err)
	}
	if _, err := db.Exec(`DELETE FROM jobs`); err != nil {
		t.Fatalf("purge : %v", err)
	}

	// 1) Enqueue côté Go (contrat v1).
	id, err := p.EnqueueJob(context.Background(), "backup.export", 1, "backup", "", map[string]any{
		"version": 1, "output_dir": outDir, "prefix": "e2e-backup",
	})
	if err != nil {
		t.Fatalf("EnqueueJob : %v", err)
	}

	// 2) Worker Rust en sous-processus : il doit réclamer, exporter et
	// confirmer en base, puis rester en attente (poll) — on le coupe.
	cmd := exec.Command(bin)
	cmd.Env = append(os.Environ(),
		"DATABASE_URL="+dsn,
		"BACKUP_KEY=000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
		"POLL_INTERVAL_MS=500",
	)
	if err := cmd.Start(); err != nil {
		t.Fatalf("worker : %v", err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()

	// 3) Statut confirmé EN BASE (poll borné).
	deadline := time.Now().Add(30 * time.Second)
	var j Job
	for time.Now().Before(deadline) {
		j, err = p.JobStatus(context.Background(), id)
		if err != nil {
			t.Fatalf("JobStatus : %v", err)
		}
		if j.Status == JobDone || j.Status == JobFailed {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	if j.Status != JobDone {
		t.Fatalf("attendu done, obtenu %s (err=%s)", j.Status, j.LastError)
	}
	if !strings.HasSuffix(j.ResultRef, ".enc") {
		t.Fatalf("result_ref inattendu : %q", j.ResultRef)
	}

	// 4) Le fichier existe et porte l'en-tête mikbackup v1.
	raw, err := os.ReadFile(j.ResultRef)
	if err != nil {
		t.Fatalf("lecture archive : %v", err)
	}
	if !strings.HasPrefix(string(raw), "MIKCLOUD-BACKUP-v1\n") {
		t.Fatalf("en-tête magique absent : %.40q", raw)
	}
}
