// vpnreconcile_scheduler.go — N°370 — planificateur de l'OBSERVATION du
// tunnel WireGuard PAR LE WORKER RUST (capacité `vpn.reconcile` v1).
//
// POURQUOI : la vérité du wg0 (peers réels, handshakes, endpoint servi)
// doit être échantillonnée régulièrement SANS dépendre d'un requêteur
// externe ni marteler wg-mini depuis le processus API. Le worker Rust (sur
// la même VM, boucle locale signée HMAC — aucun secret dans la file, clause
// références-seulement N°358) interroge wg-mini et écrit la photo dans
// `vpn_vm_state` ; le backend la RELIT pour les statistiques publiques
// (GET /api/public/vpn/stats) et la détection de dérive. La CICATRISATION
// reste côté Go (boot + balayage horaire publicvpn_sweep — elle manipule
// des confs déchiffrées, jamais sorties du backend).
//
// CYCLE (tick 60 s — même discipline que dns.feeds N°368 : un job en vol
// est observé chaque minute ; l'enfilage exige l'intervalle ÉCHU et une
// file vide — anti-empilement, cicatrice « cadence 48 h » du planificateur
// backup) :
//   - job done  → résumé journalisé (peers, handshakes 1 h, endpoint) ;
//   - job failed → journalisé, l'observation précédente reste servie
//     (fail-open : la table n'est jamais vidée par un échec).
//
// FLAG : WORKER_CAP_VPN_RECONCILE=on (bascule par capacité, doctrine
// N°358) ; OFF (défaut) = aucune observation worker — les statistiques
// publiques portent la vérité cloud seule (live=false pour la part VM).
package worker

import (
	"context"
	"log"
	"os"
	"strconv"
	"time"

	"mikcloud/hotspot-api/internal/store"
)

// Clés du contrat (cf. worker-rs/src/contract.rs).
const (
	vpnReconcileJobType    = "vpn.reconcile"
	vpnReconcileCapability = "vpn_reconcile"
	vpnReconcileVersion    = 1
)

// vpnReconcileTick — cadence du suivi du job en vol (60 s).
const vpnReconcileTick = time.Minute

// VpnReconcileConfig — paramètres du planificateur.
type VpnReconcileConfig struct {
	// Interval — cadence D'ENFILAGE (WORKER_VPN_RECONCILE_MINUTES, défaut
	// 15 min : un handshake WireGuard arrive toutes les 25 s — la FRAÎCHEUR
	// affichée ne doit pas mentir d'un quart d'heure ; 15 min est le même
	// rythme que vpnquota_sweep N°311 qui échantillonne déjà les compteurs).
	Interval time.Duration
}

// VpnReconcileConfigFromEnv — lit l'env, valeurs invalides → défauts.
func VpnReconcileConfigFromEnv() VpnReconcileConfig {
	cfg := VpnReconcileConfig{Interval: 15 * time.Minute}
	if v, err := strconv.ParseFloat(os.Getenv("WORKER_VPN_RECONCILE_MINUTES"), 64); err == nil && v > 0 {
		cfg.Interval = time.Duration(v * float64(time.Minute))
	}
	return cfg
}

// RunVpnReconcileSchedulerForever — boucle (goroutine de main.go, UNIQUEMENT
// quand WORKER_CAP_VPN_RECONCILE=on) : premier enfilage IMMÉDIAT (une VM
// neuve porte sa première photo en < 1 min), puis tick 60 s.
func RunVpnReconcileSchedulerForever(ctx context.Context, st JobsStore) {
	cfg := VpnReconcileConfigFromEnv()
	lastEnqueue := time.Time{}
	lastID := ""
	log.Printf("worker/vpn.reconcile : planificateur actif (intervalle %s)", cfg.Interval.Round(time.Second))
	for {
		decide := func() vpnReconcileDecision {
			now := time.Now()
			inFlight := lastID != ""
			var pending int
			if n, err := st.CountPendingJobs(ctx, vpnReconcileJobType); err == nil {
				pending = n
			}
			return vpnReconcileTickDecision(inFlight, lastEnqueue, now, pending, cfg)
		}
		switch decide() {
		case vpnReconcileEnqueue:
			id, err := st.EnqueueJob(ctx, vpnReconcileJobType, vpnReconcileVersion, vpnReconcileCapability, "", map[string]any{"version": vpnReconcileVersion})
			if err != nil {
				log.Printf("worker/vpn.reconcile : enfilage impossible (%v) — repris au tick suivant", err)
				break
			}
			lastID = id
			lastEnqueue = time.Now()
			log.Printf("worker/vpn.reconcile : observation enfilée (%s)", id)
		case vpnReconcileWait:
			continue
		default: // vpnReconcileObserve — le job en vol est lu ci-dessous
		}
		if lastID == "" {
			if sleepCtx(ctx, vpnReconcileTick) {
				return
			}
			continue
		}
		j, err := st.JobStatus(ctx, lastID)
		if err != nil {
			if sleepCtx(ctx, vpnReconcileTick) {
				return
			}
			continue // lu au tick suivant
		}
		if j.Status == store.JobDone {
			lastID = ""
			lastEnqueue = time.Now() // l'intervalle repart de la confirmation
			log.Printf("worker/vpn.reconcile : observation confirmée (%s)", j.ResultRef)
		} else if j.Status == store.JobFailed {
			lastID = ""
			lastEnqueue = time.Now()
			log.Printf("worker/vpn.reconcile : ÉCHEC confirmé (%s) — la photo précédente reste servie", j.LastError)
		}
		if sleepCtx(ctx, vpnReconcileTick) {
			return
		}
	}
}

// sleepCtx — un sommeil interrompible (arrêt propre sur SIGTERM).
func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(d):
		return false
	}
}

// vpnReconcileDecision — issue d'un tick (testable).
type vpnReconcileDecision string

const (
	vpnReconcileObserve vpnReconcileDecision = "observe" // un job est en vol
	vpnReconcileEnqueue vpnReconcileDecision = "enqueue" // intervalle échu, file vide
	vpnReconcileWait    vpnReconcileDecision = "wait"    // rien à faire
)

// vpnReconcileTickDecision — la décision pure d'un tick : un job en vol est
// TOUJOURS observé (jamais d'enfilage concurrent) ; sans job, l'enfilage
// exige l'intervalle échu ET une file vide (anti-empilement).
func vpnReconcileTickDecision(inFlight bool, lastEnqueue, now time.Time, pending int, cfg VpnReconcileConfig) vpnReconcileDecision {
	if inFlight {
		return vpnReconcileObserve
	}
	if pending > 0 {
		return vpnReconcileWait
	}
	if lastEnqueue.IsZero() || now.Sub(lastEnqueue) >= cfg.Interval {
		return vpnReconcileEnqueue
	}
	return vpnReconcileWait
}
