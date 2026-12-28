// Planificateur de la capacité backup.export (N°358) — enfile une
// sauvegarde chiffrée à intervalle donné (défaut 24 h) pour le worker Rust.
//
// Feature flag de bascule : WORKER_CAP_BACKUP=on active le planificateur ;
// toute autre valeur (ou absence) le laisse éteint — le repli historique
// (workflow GitHub backup.yml, inchangé) couvre alors seul. Le flag ne
// supprime JAMAIS le repli : retour arrière immédiat = flag OFF.
//
// Garde-fous : pas d'empilement quand le worker est arrêté (un job
// pending/processing suffit à sauter le cycle), confirmation de fin lue
// en base au tick suivant (Confirmer idempotent — un succès n'est journalisé
// qu'une fois), et la file suffit comme repli (pas d'attente utilisateur).
package worker

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"mikcloud/hotspot-api/internal/store"
)

// CapabilityEnabled — feature flag par capacité (WORKER_CAP_<NAME>=on).
// « on », « 1 », « true » activent ; tout le reste est OFF.
func CapabilityEnabled(cap string) bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("WORKER_CAP_" + strings.ToUpper(cap))))
	return v == "on" || v == "1" || v == "true"
}

// JobsStore — interface du planificateur (store.Store réel, faux store
// dans les tests).
type JobsStore interface {
	EnqueueJob(ctx context.Context, typ string, version int, capability, accountID string, payload any) (string, error)
	CountPendingJobs(ctx context.Context, typ string) (int, error)
	JobStatus(ctx context.Context, id string) (store.Job, error)
}

// BackupSchedulerConfig — paramètres du planificateur de sauvegarde.
type BackupSchedulerConfig struct {
	Interval  time.Duration // WORKER_BACKUP_INTERVAL_HOURS (défaut 24)
	OutputDir string        // WORKER_BACKUP_OUTPUT_DIR (défaut /var/backups/mikcloud)
	Prefix    string        // WORKER_BACKUP_PREFIX (défaut mikcloud-backup)
}

// BackupSchedulerConfigFromEnv — lit l'env, valeurs invalides → défauts.
func BackupSchedulerConfigFromEnv() BackupSchedulerConfig {
	cfg := BackupSchedulerConfig{
		Interval:  24 * time.Hour,
		OutputDir: "/var/backups/mikcloud",
		Prefix:    "mikcloud-backup",
	}
	if v, err := strconv.ParseFloat(os.Getenv("WORKER_BACKUP_INTERVAL_HOURS"), 64); err == nil && v > 0 {
		cfg.Interval = time.Duration(v * float64(time.Hour))
	}
	if v := strings.TrimSpace(os.Getenv("WORKER_BACKUP_OUTPUT_DIR")); v != "" {
		cfg.OutputDir = v
	}
	if v := strings.TrimSpace(os.Getenv("WORKER_BACKUP_PREFIX")); v != "" {
		cfg.Prefix = v
	}
	return cfg
}

// Clés du contrat (cf. worker-rs/src/contract.rs).
const (
	backupJobType    = "backup.export"
	backupCapability = "backup"
	backupContractV1 = 1
)

// backupSchedulerDecision — issue d'un tick (testable).
type backupSchedulerDecision string

const (
	decisionEnqueued  backupSchedulerDecision = "enqueued"
	decisionSkipped   backupSchedulerDecision = "skipped-pending"
	decisionConfirmed backupSchedulerDecision = "confirmed"
)

// scheduleBackupOnce — UN cycle : confirme le job précédent (première
// observation seulement), puis enfile si la file est vide. Retourne
// l'identifiant posé (vide si sauté) et la décision.
func scheduleBackupOnce(
	ctx context.Context,
	st JobsStore,
	cfg BackupSchedulerConfig,
	breaker *Breaker,
	confirmer *Confirmer,
	lastID string,
) (string, backupSchedulerDecision, error) {
	// 1) Confirmation du cycle précédent (statut lu EN BASE, jamais
	// mémoire réseau) — un statut terminal n'est journalisé qu'une fois.
	if lastID != "" {
		out, err := confirmer.Observe(ctx, lastID)
		if err == nil && out.Terminal && out.FirstObservation {
			if out.Job.Status == store.JobDone {
				log.Printf("worker/backup : sauvegarde confirmée (%s)", out.Job.ResultRef)
			} else {
				log.Printf("worker/backup : ÉCHEC confirmé (%s : %s)", lastID, out.Job.LastError)
			}
			return "", decisionConfirmed, nil
		}
	}
	// 2) Garde-fou d'empilement : un job en attente suffit à sauter.
	n, err := st.CountPendingJobs(ctx, backupJobType)
	if err != nil {
		return "", "", err
	}
	if n > 0 {
		return "", decisionSkipped, nil
	}
	// 3) Enfilement protégé par le disjoncteur (la file suffit : pas de
	// repli synchrone ici — le workflow Actions reste le filet global).
	payload := map[string]any{
		"version":    backupContractV1,
		"output_dir": cfg.OutputDir,
		"prefix":     cfg.Prefix,
	}
	var id string
	_, _, err = breaker.Execute(ctx, func(ctx context.Context) (string, error) {
		var e error
		id, e = st.EnqueueJob(ctx, backupJobType, backupContractV1, backupCapability, "", payload)
		return id, e
	})
	if err != nil {
		return "", "", err
	}
	log.Printf("worker/backup : sauvegarde enfilée (%s)", id)
	return id, decisionEnqueued, nil
}

// RunBackupSchedulerForever — boucle du planificateur : rattrapage au
// démarrage (une sauvegarde est due si la file est vide) puis ticker.
func RunBackupSchedulerForever(ctx context.Context, st JobsStore) {
	cfg := BackupSchedulerConfigFromEnv()
	breaker := NewBreaker("backup.export", BreakerConfigFromEnv(), nil)
	confirmer := NewConfirmer(confirmerStore{st})
	lastID := ""
	log.Printf("worker/backup : planificateur actif (intervalle %s, sortie %s)", cfg.Interval, cfg.OutputDir)
	// Rattrapage au boot.
	if id, _, err := scheduleBackupOnce(ctx, st, cfg, breaker, confirmer, lastID); err == nil {
		lastID = id
	}
	ticker := time.NewTicker(cfg.Interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			id, _, err := scheduleBackupOnce(ctx, st, cfg, breaker, confirmer, lastID)
			if err != nil {
				log.Printf("worker/backup : cycle en erreur (%v) — repris au prochain intervalle", err)
				continue
			}
			if id != "" {
				lastID = id
			}
		}
	}
}

// confirmerStore — adaptateur JobsStore → JobStore (le Confirmer ne lit
// que le statut).
type confirmerStore struct {
	st JobsStore
}

func (c confirmerStore) JobStatus(ctx context.Context, id string) (store.Job, error) {
	return c.st.JobStatus(ctx, id)
}
