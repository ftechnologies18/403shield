package worker

import (
	"context"
	"errors"
	"testing"
	"time"

	"mikcloud/hotspot-api/internal/store"
)

// fakeJobsStore — file pilotée par le test.
type fakeJobsStore struct {
	pending     int
	enqueueN    int
	job         store.Job
	enqueueEr   error
	lastPayload map[string]any
}

func (f *fakeJobsStore) EnqueueJob(_ context.Context, typ string, version int, capability, accountID string, payload any) (string, error) {
	f.enqueueN++
	if f.enqueueEr != nil {
		return "", f.enqueueEr
	}
	f.lastPayload, _ = payload.(map[string]any)
	return "job-1", nil
}

func (f *fakeJobsStore) CountPendingJobs(_ context.Context, _ string) (int, error) {
	return f.pending, nil
}

func (f *fakeJobsStore) JobStatus(_ context.Context, _ string) (store.Job, error) {
	return f.job, nil
}

// TestCycleEnfileQuandLaFileEstVide — pas de job en attente → un job posé
// avec le contrat v1 et les bons chemins.
func TestCycleEnfileQuandLaFileEstVide(t *testing.T) {
	t.Parallel()
	fs := &fakeJobsStore{pending: 0}
	cfg := BackupSchedulerConfig{Interval: time.Hour, OutputDir: "/var/backups/x", Prefix: "p"}
	b := NewBreaker("t", DefaultBreakerConfig(), nil)
	c := NewConfirmer(confirmerStore{fs})
	id, dec, err := scheduleBackupOnce(context.Background(), fs, cfg, b, c, "")
	if err != nil || dec != decisionEnqueued || id != "job-1" {
		t.Fatalf("enfilement attendu : id=%q dec=%v err=%v", id, dec, err)
	}
	if fs.enqueueN != 1 {
		t.Fatalf("attendu 1 enqueue, obtenu %d", fs.enqueueN)
	}
	if fs.lastPayload["version"] != 1 || fs.lastPayload["output_dir"] != "/var/backups/x" || fs.lastPayload["prefix"] != "p" {
		t.Fatalf("payload contrat v1 incorrect : %v", fs.lastPayload)
	}
}

// TestCycleSauteQuandUnJobEstEnAttente — garde-fou d'empilement : worker
// arrêté → pas de nouvelle sauvegarde enfilée.
func TestCycleSauteQuandUnJobEstEnAttente(t *testing.T) {
	t.Parallel()
	fs := &fakeJobsStore{pending: 1}
	cfg := BackupSchedulerConfig{Interval: time.Hour, OutputDir: "/x", Prefix: "p"}
	b := NewBreaker("t", DefaultBreakerConfig(), nil)
	c := NewConfirmer(confirmerStore{fs})
	id, dec, err := scheduleBackupOnce(context.Background(), fs, cfg, b, c, "")
	if err != nil || dec != decisionSkipped || id != "" {
		t.Fatalf("saut attendu : id=%q dec=%v err=%v", id, dec, err)
	}
	if fs.enqueueN != 0 {
		t.Fatalf("aucun enqueue attendu, obtenu %d", fs.enqueueN)
	}
}

// TestCycleConfirmeLeJobPrecedentUneFois — statut done constaté au tick
// suivant → journalisé UNE fois, pas de nouvel enqueue ce cycle.
func TestCycleConfirmeLeJobPrecedentUneFois(t *testing.T) {
	t.Parallel()
	fs := &fakeJobsStore{pending: 0, job: store.Job{ID: "job-1", Status: store.JobDone, ResultRef: "/var/backups/a.enc"}}
	cfg := BackupSchedulerConfig{Interval: time.Hour, OutputDir: "/x", Prefix: "p"}
	b := NewBreaker("t", DefaultBreakerConfig(), nil)
	c := NewConfirmer(confirmerStore{fs})
	// Premier tick après enqueue : confirmation (première observation).
	_, dec, err := scheduleBackupOnce(context.Background(), fs, cfg, b, c, "job-1")
	if err != nil || dec != decisionConfirmed {
		t.Fatalf("confirmation attendue : dec=%v err=%v", dec, err)
	}
	if fs.enqueueN != 0 {
		t.Fatalf("aucun enqueue pendant la confirmation, obtenu %d", fs.enqueueN)
	}
	// Deuxième observation du même job : ignorée → un nouvel enqueue part.
	id, dec, err := scheduleBackupOnce(context.Background(), fs, cfg, b, c, "job-1")
	if err != nil || dec != decisionEnqueued || id != "job-1" {
		t.Fatalf("après confirmation ignorée, enqueue attendu : id=%q dec=%v err=%v", id, dec, err)
	}
}

// TestCyclePropageLErreurDenqueue — erreur de file (base down) remontée,
// le cycle suivant réessaie.
func TestCyclePropageLErreurDenqueue(t *testing.T) {
	t.Parallel()
	fs := &fakeJobsStore{pending: 0, enqueueEr: errors.New("base down")}
	cfg := BackupSchedulerConfig{Interval: time.Hour, OutputDir: "/x", Prefix: "p"}
	b := NewBreaker("t", DefaultBreakerConfig(), nil)
	c := NewConfirmer(confirmerStore{fs})
	if _, _, err := scheduleBackupOnce(context.Background(), fs, cfg, b, c, ""); err == nil {
		t.Fatalf("l'erreur d'enfilement doit être propagée")
	}
}

// TestCapabilityEnabled — sémantique du flag WORKER_CAP_*.
func TestCapabilityEnabled(t *testing.T) {
	// Pas de t.Parallel : t.Setenv.
	t.Setenv("WORKER_CAP_BACKUP", "on")
	if !CapabilityEnabled("backup") {
		t.Fatalf("« on » doit activer")
	}
	t.Setenv("WORKER_CAP_BACKUP", "OFF")
	if CapabilityEnabled("backup") {
		t.Fatalf("« OFF » ne doit pas activer")
	}
}
