// Tests du statut confirmé (N°358) — store factice, aucune infrastructure.
package worker

import (
	"context"
	"errors"
	"testing"

	"mikcloud/hotspot-api/internal/store"
)

// fakeStore — store piloté par le test (statut imposé, erreur imposée).
type fakeStore struct {
	job   store.Job
	err   error
	calls int
}

func (f *fakeStore) JobStatus(_ context.Context, _ string) (store.Job, error) {
	f.calls++
	return f.job, f.err
}

func TestPendingNestPasTerminal(t *testing.T) {
	t.Parallel()
	fs := &fakeStore{job: store.Job{ID: "j1", Status: store.JobPending}}
	c := NewConfirmer(fs)
	out, err := c.Observe(context.Background(), "j1")
	if err != nil {
		t.Fatalf("Observe : %v", err)
	}
	if out.Terminal {
		t.Fatalf("pending ne doit pas être terminal")
	}
	if !out.FirstObservation {
		t.Fatalf("un statut non terminal est toujours une première observation")
	}
	if fs.calls != 1 {
		t.Fatalf("attendu 1 lecture, obtenu %d", fs.calls)
	}
}

func TestDonePremiereObservationPuisIgnore(t *testing.T) {
	t.Parallel()
	fs := &fakeStore{job: store.Job{ID: "j2", Status: store.JobDone, ResultRef: "/var/backups/a.enc"}}
	c := NewConfirmer(fs)
	ctx := context.Background()

	out1, err := c.Observe(ctx, "j2")
	if err != nil {
		t.Fatalf("Observe 1 : %v", err)
	}
	if !out1.Terminal || !out1.FirstObservation {
		t.Fatalf("première observation attendue, obtenu %+v", out1)
	}

	// Deuxième lecture du MÊME statut terminal : ignorée (idempotence).
	out2, err := c.Observe(ctx, "j2")
	if err != nil {
		t.Fatalf("Observe 2 : %v", err)
	}
	if !out2.Terminal {
		t.Fatalf("le statut reste terminal")
	}
	if out2.FirstObservation {
		t.Fatalf("double statut : FirstObservation doit être faux")
	}
}

func TestFailedEstTerminalEtSansDoubleComptage(t *testing.T) {
	t.Parallel()
	fs := &fakeStore{job: store.Job{ID: "j3", Status: store.JobFailed, LastError: "boom"}}
	c := NewConfirmer(fs)
	ctx := context.Background()
	out1, _ := c.Observe(ctx, "j3")
	out2, _ := c.Observe(ctx, "j3")
	if !out1.Terminal || !out1.FirstObservation {
		t.Fatalf("échec mal constaté : %+v", out1)
	}
	if out2.FirstObservation {
		t.Fatalf("double statut d'échec compté deux fois")
	}
	if out2.Job.LastError != "boom" {
		t.Fatalf("perte du contexte d'erreur : %+v", out2.Job)
	}
}

func TestTransitionPendingVersDone(t *testing.T) {
	t.Parallel()
	fs := &fakeStore{job: store.Job{ID: "j4", Status: store.JobProcessing}}
	c := NewConfirmer(fs)
	ctx := context.Background()
	// processing : rien à confirmer.
	if out, _ := c.Observe(ctx, "j4"); out.Terminal {
		t.Fatalf("processing n'est pas terminal")
	}
	// Le worker confirme : la lecture suivante doit être LA bonne.
	fs.job.Status = store.JobDone
	out, _ := c.Observe(ctx, "j4")
	if !out.Terminal || !out.FirstObservation {
		t.Fatalf("transition ratée : %+v", out)
	}
}

func TestResetPermetUnReplayAdministratif(t *testing.T) {
	t.Parallel()
	fs := &fakeStore{job: store.Job{ID: "j5", Status: store.JobDone}}
	c := NewConfirmer(fs)
	ctx := context.Background()
	c.Observe(ctx, "j5") // première
	c.Observe(ctx, "j5") // ignorée
	c.Reset("j5")
	out, _ := c.Observe(ctx, "j5")
	if !out.FirstObservation {
		t.Fatalf("après Reset, l'observation doit de nouveau être la première")
	}
}

func TestErreurDeLectureEstPropagee(t *testing.T) {
	t.Parallel()
	fs := &fakeStore{err: errors.New("base injoignable")}
	c := NewConfirmer(fs)
	if _, err := c.Observe(context.Background(), "j6"); err == nil {
		t.Fatalf("l'erreur de lecture doit être propagée")
	}
}
