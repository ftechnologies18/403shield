// Tests de panne du disjoncteur (N°358) — worker simulé indisponible :
// le circuit s'ouvre, le repli s'exécute, le circuit se referme.
package worker

import (
	"context"
	"errors"
	"testing"
	"time"
)

var errWorkerDown = errors.New("worker indisponible")

// failOp — délégation qui échoue toujours (worker simulé mort).
func failOp(context.Context) (string, error) { return "", errWorkerDown }

// okOp — délégation qui réussit (worker revenu).
func okOp(context.Context) (string, error) { return "job-ok", nil }

// TestOuvertureSurEchecsConsecutifs — 5 échecs consécutifs ouvrent le circuit.
func TestOuvertureSurEchecsConsecutifs(t *testing.T) {
	t.Parallel()
	cfg := DefaultBreakerConfig()
	cfg.OpenTimeout = 50 * time.Millisecond // sonde rapide pour le test
	b := NewBreaker("test", cfg, nil)
	for i := 0; i < int(cfg.Consecutive); i++ {
		if _, _, err := b.Execute(context.Background(), failOp); err == nil {
			t.Fatalf("échec %d : l'erreur doit être propagée", i+1)
		}
	}
	if got := b.State(); got != "open" {
		t.Fatalf("attendu open après %d échecs, obtenu %s", cfg.Consecutive, got)
	}
}

// TestRepliExecuteCircuitOuvert — circuit ouvert : le repli tourne et son
// résultat est renvoyé (usedFallback=true).
func TestRepliExecuteCircuitOuvert(t *testing.T) {
	t.Parallel()
	cfg := DefaultBreakerConfig()
	cfg.OpenTimeout = 50 * time.Millisecond
	fallbackCalled := false
	b := NewBreaker("test", cfg, func(context.Context) (string, error) {
		fallbackCalled = true
		return "repli-ok", nil
	})
	for i := 0; i < int(cfg.Consecutive); i++ {
		b.Execute(context.Background(), failOp) // ouverture
	}
	ref, usedFallback, err := b.Execute(context.Background(), failOp)
	if err != nil {
		t.Fatalf("le repli doit absorber l'échec : %v", err)
	}
	if !usedFallback || ref != "repli-ok" || !fallbackCalled {
		t.Fatalf("repli mal exécuté : ref=%q usedFallback=%v called=%v", ref, usedFallback, fallbackCalled)
	}
	// Le repli s'exécute à CHAQUE échec (y compris pendant la boucle
	// d'ouverture) : 5 appels d'ouverture + l'appel vérifié = 6.
	if _, fallbacks := b.Metrics(); fallbacks != 6 {
		t.Fatalf("métrique de repli : attendu 6, obtenu %d", fallbacks)
	}
}

// TestFermetureApresSondeReussie — après la durée d'ouverture, une sonde
// réussie referme le circuit (retour à la normale automatique).
func TestFermetureApresSondeReussie(t *testing.T) {
	t.Parallel()
	cfg := DefaultBreakerConfig()
	cfg.OpenTimeout = 30 * time.Millisecond
	b := NewBreaker("test", cfg, nil)
	// Ouverture.
	for i := 0; i < int(cfg.Consecutive); i++ {
		b.Execute(context.Background(), failOp)
	}
	if b.State() != "open" {
		t.Fatalf("pré-requis : circuit ouvert, obtenu %s", b.State())
	}
	// Attente de la fin d'ouverture → semi-ouvert.
	time.Sleep(cfg.OpenTimeout + 20*time.Millisecond)
	ref, usedFallback, err := b.Execute(context.Background(), okOp)
	if err != nil || usedFallback {
		t.Fatalf("la sonde doit passer : ref=%q err=%v usedFallback=%v", ref, err, usedFallback)
	}
	if b.State() != "closed" {
		t.Fatalf("attendu closed après sonde réussie, obtenu %s", b.State())
	}
	// Le circuit refermé laisse passer normalement.
	if _, _, err := b.Execute(context.Background(), okOp); err != nil {
		t.Fatalf("circuit refermé doit laisser passer : %v", err)
	}
}

// TestReouvertureSurSondeEchouee — semi-ouvert + sonde en échec → re-ouvert.
func TestReouvertureSurSondeEchouee(t *testing.T) {
	t.Parallel()
	cfg := DefaultBreakerConfig()
	cfg.OpenTimeout = 30 * time.Millisecond
	b := NewBreaker("test", cfg, nil)
	for i := 0; i < int(cfg.Consecutive); i++ {
		b.Execute(context.Background(), failOp)
	}
	time.Sleep(cfg.OpenTimeout + 20*time.Millisecond)
	if _, _, err := b.Execute(context.Background(), failOp); err == nil {
		t.Fatalf("la sonde en échec doit propager l'erreur")
	}
	if b.State() != "open" {
		t.Fatalf("attendu re-open après sonde échouée, obtenu %s", b.State())
	}
}

// TestRatioSurFenetreCourte — >50 % d'échecs avec échantillon suffisant
// ouvre aussi le circuit (pas seulement la série consécutive).
func TestRatioSurFenetreCourte(t *testing.T) {
	t.Parallel()
	cfg := DefaultBreakerConfig()
	cfg.Consecutive = 100 // désactive le chemin consécutif
	cfg.MinRequests = 10
	cfg.Ratio = 0.5
	cfg.OpenTimeout = 50 * time.Millisecond
	b := NewBreaker("test", cfg, nil)
	// 8 échecs / 10 requêtes = 80 % > 50 % → ouverture.
	for i := 0; i < 10; i++ {
		op := failOp
		if i%5 == 0 { // 2 succès (i=0,5), 8 échecs
			op = okOp
		}
		b.Execute(context.Background(), op)
	}
	if b.State() != "open" {
		t.Fatalf("attendu open par ratio, obtenu %s", b.State())
	}
}

// TestPasDOuvertureSurEchantillonInsuffisant — 3 échecs seuls n'ouvrent rien
// (le ratio ne s'applique qu'avec l'échantillon minimal).
func TestPasDOuvertureSurEchantillonInsuffisant(t *testing.T) {
	t.Parallel()
	cfg := DefaultBreakerConfig()
	cfg.Consecutive = 100
	cfg.MinRequests = 10
	b := NewBreaker("test", cfg, nil)
	for i := 0; i < 3; i++ {
		b.Execute(context.Background(), failOp)
	}
	if b.State() != "closed" {
		t.Fatalf("3 échecs sans consécutifs ni ratio ne doit pas ouvrir, obtenu %s", b.State())
	}
}

// TestConfigFromEnvInvalideTombeSurDefauts — env absente ou invalide →
// défauts, jamais de plantage.
func TestConfigFromEnvInvalideTombeSurDefauts(t *testing.T) {
	// Pas de t.Parallel : t.Setenv est interdit en parallèle.
	t.Setenv("WORKER_BREAKER_CONSECUTIVE", "pas-un-nombre")
	t.Setenv("WORKER_BREAKER_RATIO", "1.5") // hors bornes
	cfg := BreakerConfigFromEnv()
	if cfg.Consecutive != 5 || cfg.Ratio != 0.5 {
		t.Fatalf("attendu les défauts, obtenu %+v", cfg)
	}
}
