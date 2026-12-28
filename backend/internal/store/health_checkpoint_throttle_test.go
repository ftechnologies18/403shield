// Tests du throttle du point de contrôle santé (N°358) — décision pure,
// aucune infrastructure.
package store

import (
	"testing"
	"time"
)

func TestHealthCheckpointDueTransitionImmmediate(t *testing.T) {
	t.Parallel()
	p := &PG{}
	snap := &SyncStatsSnapshot{Successes: 1, Failures: 0, ConsecutiveFails: 0}
	if !p.healthCheckpointDue(snap, time.Now()) {
		t.Fatalf("première écriture : due")
	}
}

func TestHealthCheckpointDueRegimeEtabliEspaced(t *testing.T) {
	t.Parallel()
	now := time.Now()
	snap := &SyncStatsSnapshot{Successes: 5, Failures: 0, ConsecutiveFails: 0}
	sig := "5|0|0|||" + "0"
	p := &PG{healthCpSig: sig, healthCpLastWrite: now.Add(-time.Minute)}
	if p.healthCheckpointDue(snap, now) {
		t.Fatalf("régime établi < 5 min : pas due")
	}
	p.healthCpLastWrite = now.Add(-6 * time.Minute)
	if !p.healthCheckpointDue(snap, now) {
		t.Fatalf("régime établi ≥ 5 min : due (rafraîchissement des compteurs)")
	}
}

func TestHealthCheckpointDueNouvelleErreurImmediate(t *testing.T) {
	t.Parallel()
	now := time.Now()
	// Dernier état persisté : sans erreur.
	p := &PG{healthCpSig: "5|0|0|||0", healthCpLastWrite: now}
	snap := &SyncStatsSnapshot{Successes: 5, Failures: 1, ConsecutiveFails: 1, LastError: "boom", LastErrorAt: "t"}
	if !p.healthCheckpointDue(snap, now) {
		t.Fatalf("une transition d'état doit être persistée immédiatement")
	}
}
