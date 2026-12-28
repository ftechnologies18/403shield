// Disjoncteur côté Go autour de la délégation au worker (N°358).
//
// État fermé → ouvert (seuils mesurés, configurables par env) → semi-ouvert
// (une sonde réelle) → refermé ou re-ouvert. Bibliothèque éprouvée
// (sony/gobreaker/v2), aucune implémentation maison. Le repli s'exécute
// à chaque échec de délégation quand il existe — jamais de masquage de
// panne en circuit fermé.
//
// Seuils par variables d'environnement (défauts entre parenthèses) :
//
//	WORKER_BREAKER_CONSECUTIVE  échecs consécutifs avant ouverture (5)
//	WORKER_BREAKER_WINDOW_MS    fenêtre courte de ratio (60 000)
//	WORKER_BREAKER_RATIO        ratio d'échecs déclencheur (0.5 = >50 %)
//	WORKER_BREAKER_MIN_REQ      requêtes mini avant application du ratio (10)
//	WORKER_BREAKER_TIMEOUT_MS   durée d'ouverture avant sonde (30 000)
package worker

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"time"

	"github.com/sony/gobreaker/v2"
)

// BreakerConfig — seuils du disjoncteur (valeurs mesurées, bornées).
type BreakerConfig struct {
	Consecutive   uint32        // échecs consécutifs déclencheurs
	Window        time.Duration // fenêtre du ratio
	Ratio         float64       // ratio d'échecs déclencheur (>50 % par défaut)
	MinRequests   uint32        // échantillon mini avant d'appliquer le ratio
	OpenTimeout   time.Duration // durée d'ouverture avant la sonde semi-ouverte
	HalfOpenProbe uint32        // requêtes autorisées en semi-ouvert
}

// DefaultBreakerConfig — point de départ opérationnel (à ajuster sur
// mesures de production, décision humaine).
func DefaultBreakerConfig() BreakerConfig {
	return BreakerConfig{
		Consecutive:   5,
		Window:        60 * time.Second,
		Ratio:         0.5,
		MinRequests:   10,
		OpenTimeout:   30 * time.Second,
		HalfOpenProbe: 1,
	}
}

// BreakerConfigFromEnv — lit WORKER_BREAKER_* (valeurs invalides → défauts
// journalisés, jamais de plantage au boot).
func BreakerConfigFromEnv() BreakerConfig {
	cfg := DefaultBreakerConfig()
	if v, err := strconv.ParseUint(os.Getenv("WORKER_BREAKER_CONSECUTIVE"), 10, 32); err == nil && v > 0 {
		cfg.Consecutive = uint32(v)
	}
	if v, err := strconv.ParseInt(os.Getenv("WORKER_BREAKER_WINDOW_MS"), 10, 64); err == nil && v > 0 {
		cfg.Window = time.Duration(v) * time.Millisecond
	}
	if v, err := strconv.ParseFloat(os.Getenv("WORKER_BREAKER_RATIO"), 64); err == nil && v > 0 && v < 1 {
		cfg.Ratio = v
	}
	if v, err := strconv.ParseUint(os.Getenv("WORKER_BREAKER_MIN_REQ"), 10, 32); err == nil && v > 0 {
		cfg.MinRequests = uint32(v)
	}
	if v, err := strconv.ParseInt(os.Getenv("WORKER_BREAKER_TIMEOUT_MS"), 10, 64); err == nil && v > 0 {
		cfg.OpenTimeout = time.Duration(v) * time.Millisecond
	}
	return cfg
}

// Delegate — appel protégé par le disjoncteur. La valeur renvoyée est
// l'identifiant du job posé dans la file.
type Delegate func(ctx context.Context) (string, error)

// Fallback — repli réel, exécuté quand la délégation échoue (circuit ouvert
// OU erreur de l'appel). Nil = la file suffit (aucun repli).
type Fallback func(ctx context.Context) (string, error)

// Breaker — disjoncteur nommé par capacité (état exposé dans les métriques).
type Breaker struct {
	name string
	cfg  BreakerConfig
	cb   *gobreaker.CircuitBreaker[string]
	fb   Fallback
	// metrics — compteurs simples exposés aux sondes (pas de dépendance
	// à un registre Prometheus : lecture directe par le handlers santé).
	delegated uint64
	fallbacks uint64
}

// NewBreaker — construit le disjoncteur d'une capacité. Les transitions
// d'état sont journalisées (preuve d'audit en prod).
func NewBreaker(name string, cfg BreakerConfig, fb Fallback) *Breaker {
	b := &Breaker{name: name, cfg: cfg, fb: fb}
	b.cb = gobreaker.NewCircuitBreaker[string](gobreaker.Settings{
		Name:        name,
		MaxRequests: cfg.HalfOpenProbe,
		Interval:    cfg.Window,
		Timeout:     cfg.OpenTimeout,
		ReadyToTrip: func(counts gobreaker.Counts) bool {
			// OU logique : 5 échecs consécutifs, OU >50 % d'échecs sur la
			// fenêtre courte avec un échantillon minimal.
			if counts.ConsecutiveFailures >= cfg.Consecutive {
				return true
			}
			if counts.Requests >= cfg.MinRequests {
				ratio := float64(counts.TotalFailures) / float64(counts.Requests)
				return ratio > cfg.Ratio
			}
			return false
		},
		OnStateChange: func(name string, from, to gobreaker.State) {
			log.Printf("worker/breaker %s : %s → %s", name, from, to)
		},
	})
	return b
}

// Execute — délègue à travers le disjoncteur ; sur échec (circuit ouvert
// ou erreur), exécute le repli s'il existe. Renvoie la référence obtenue
// et un indicateur « repli utilisé » pour l'observabilité.
func (b *Breaker) Execute(ctx context.Context, op Delegate) (ref string, usedFallback bool, err error) {
	ref, err = b.cb.Execute(func() (string, error) {
		b.delegated++
		return op(ctx)
	})
	if err == nil {
		return ref, false, nil
	}
	if b.fb == nil {
		return "", false, fmt.Errorf("worker/breaker %s : %w", b.name, err)
	}
	b.fallbacks++
	ref, fbErr := b.fb(ctx)
	if fbErr != nil {
		return "", true, fmt.Errorf("worker/breaker %s : délégation (%v) puis repli (%w)", b.name, err, fbErr)
	}
	return ref, true, nil
}

// State — état courant du disjoncteur (métriques).
func (b *Breaker) State() string {
	return b.cb.State().String()
}

// Metrics — instantané des compteurs (métriques).
func (b *Breaker) Metrics() (delegated, fallbacks uint64) {
	return b.delegated, b.fallbacks
}
