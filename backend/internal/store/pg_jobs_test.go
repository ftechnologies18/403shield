// Tests PostgreSQL de la file de jobs N°358 — GÉRÉS par TEST_DATABASE_URL
// (DSN d'une base locale jetable, ex. postgres://postgres@127.0.0.1:54330/postgres?sslmode=disable).
// Sans la variable, le test est sauté (même discipline qu'une suite
// d'intégration : rien d'instable en CI sans infrastructure).
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

// jobsTestPG — pool PARTAGÉ entre les tests (sync.Once) : une seule
// ouverture de pool pour toute la suite + purge de la file avant chaque test.
var (
	jobsTestOnce sync.Once
	jobsTestPG   *PG
	jobsTestErr  error
)

func openTestPG(t *testing.T) *PG {
	t.Helper()
	// Garde AVANT le Once : sans DSN, chaque test est sauté proprement
	// (un Skip à l'intérieur du Once ne marquerait que le premier).
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL absente — test d'intégration sauté")
	}
	jobsTestOnce.Do(func() {
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			jobsTestErr = err
			return
		}
		p := &PG{db: db, hashes: map[string]map[string]uint64{}}
		if err := p.ensureSchema(); err != nil {
			jobsTestErr = err
			return
		}
		jobsTestPG = p
	})
	if jobsTestErr != nil {
		t.Skipf("base de test indisponible : %v", jobsTestErr)
	}
	// La file doit être VIDE au début de chaque test (isolation).
	if _, err := jobsTestPG.db.Exec(`DELETE FROM jobs`); err != nil {
		t.Fatalf("purge jobs : %v", err)
	}
	return jobsTestPG
}

// TestJobsEnqueueStatus — aller-retour de base : enqueue renvoie un
// identifiant, JobStatus relit la ligne complète (payload JSONB stocké,
// statuts initiaux, compteur d'essais).
func TestJobsEnqueueStatus(t *testing.T) {
	p := openTestPG(t)
	ctx := context.Background()

	id, err := p.EnqueueJob(ctx, "backup.export", 1, "backup", "", map[string]any{
		"version": 1, "output_dir": "/var/backups/mikcloud",
	})
	if err != nil {
		t.Fatalf("EnqueueJob : %v", err)
	}
	j, err := p.JobStatus(ctx, id)
	if err != nil {
		t.Fatalf("JobStatus : %v", err)
	}
	if j.Type != "backup.export" || j.Version != 1 || j.Status != JobPending {
		t.Fatalf("champs inattendus : %+v", j)
	}
	if j.MaxAttempts != 3 || j.Attempts != 0 {
		t.Fatalf("compteurs inattendus : %+v", j)
	}
	// Le payload doit être stocké exactement (JSONB, réordonné par PG mais
	// sémantiquement identique).
	var payload string
	if err := p.db.QueryRow(`SELECT payload::text FROM jobs WHERE id = $1`, id).Scan(&payload); err != nil {
		t.Fatalf("lecture payload : %v", err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(payload), &got); err != nil {
		t.Fatalf("payload non JSON : %v", err)
	}
	if got["output_dir"] != "/var/backups/mikcloud" {
		t.Fatalf("payload altéré : %v", got)
	}
}

// TestJobsCountPending — le garde-fou du planificateur ne compte QUE
// pending/processing (un job done ne bloque pas un nouveau planifié).
func TestJobsCountPending(t *testing.T) {
	p := openTestPG(t)
	ctx := context.Background()
	if n, _ := p.CountPendingJobs(ctx, "backup.export"); n != 0 {
		t.Fatalf("file initialement non vide : %d", n)
	}
	if _, err := p.EnqueueJob(ctx, "backup.export", 1, "backup", "", map[string]any{"version": 1}); err != nil {
		t.Fatalf("enqueue : %v", err)
	}
	if n, _ := p.CountPendingJobs(ctx, "backup.export"); n != 1 {
		t.Fatalf("attendu 1 pending, obtenu %d", n)
	}
	// Basculer le job en done : le compteur doit retomber.
	if _, err := p.db.Exec(`UPDATE jobs SET status='done', finished_at = now()`); err != nil {
		t.Fatalf("update : %v", err)
	}
	if n, _ := p.CountPendingJobs(ctx, "backup.export"); n != 0 {
		t.Fatalf("attendu 0 pending après done, obtenu %d", n)
	}
}

// Silence l'import inutilisé si les tests d'intégration sont sautés.
var _ = strings.TrimSpace
