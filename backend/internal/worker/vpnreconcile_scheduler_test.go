// vpnreconcile_scheduler_test.go — N°370 — tests du planificateur
// `vpn.reconcile` : décision pure du tick, payload VIDE (aucune donnée ne
// traverse la file — le secret wg-mini vit dans l'env du worker). Aucune
// infrastructure (store factice).
package worker

import (
	"testing"
	"time"
)

func TestVpnReconcileTickDecision(t *testing.T) {
	cfg := VpnReconcileConfig{Interval: 15 * time.Minute}
	now := time.Now()
	// Première exécution (jamais enfilé) : enfilage IMMÉDIAT (une VM neuve
	// porte sa première photo en < 1 min — jamais d'attente d'un intervalle
	// vide au boot).
	if got := vpnReconcileTickDecision(false, time.Time{}, now, 0, cfg); got != vpnReconcileEnqueue {
		t.Fatalf("boot : enqueue attendu, got %s", got)
	}
	// Un job en vol est TOUJOURS observé (jamais d'enfilage concurrent).
	if got := vpnReconcileTickDecision(true, now.Add(-time.Hour), now, 0, cfg); got != vpnReconcileObserve {
		t.Fatalf("en vol : observe attendu, got %s", got)
	}
	// Intervalle NON échu + file vide : attente.
	if got := vpnReconcileTickDecision(false, now.Add(-5*time.Minute), now, 0, cfg); got != vpnReconcileWait {
		t.Fatalf("intervalle non échu : wait attendu, got %s", got)
	}
	// Intervalle échu mais file occupée : anti-empilement.
	if got := vpnReconcileTickDecision(false, now.Add(-20*time.Minute), now, 1, cfg); got != vpnReconcileWait {
		t.Fatalf("file occupée : wait attendu, got %s", got)
	}
	// Intervalle échu + file vide : enfilage.
	if got := vpnReconcileTickDecision(false, now.Add(-20*time.Minute), now, 0, cfg); got != vpnReconcileEnqueue {
		t.Fatalf("échu + vide : enqueue attendu, got %s", got)
	}
}

func TestVpnReconcileConfigFromEnv(t *testing.T) {
	// Défaut sans env : 15 min.
	cfg := VpnReconcileConfigFromEnv()
	if cfg.Interval != 15*time.Minute {
		t.Fatalf("défaut : 15m attendu, got %s", cfg.Interval)
	}
	// Valeur valide : lue.
	t.Setenv("WORKER_VPN_RECONCILE_MINUTES", "7.5")
	if cfg := VpnReconcileConfigFromEnv(); cfg.Interval != 7*time.Minute+30*time.Second {
		t.Fatalf("env : 7m30 attendu, got %s", cfg.Interval)
	}
	// Valeur invalide : défaut (jamais un plantage au boot).
	t.Setenv("WORKER_VPN_RECONCILE_MINUTES", "negative")
	if cfg := VpnReconcileConfigFromEnv(); cfg.Interval != 15*time.Minute {
		t.Fatalf("invalide : défaut attendu, got %s", cfg.Interval)
	}
}
