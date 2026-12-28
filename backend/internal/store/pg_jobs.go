// Persistance PostgreSQL — file de tâches lourdes N°358 (worker Rust).
//
// La table `jobs` (DDL dans pg_schema.go) est la SEULE interface entre le
// backend Go (producteur) et le worker Rust (consommateur SKIP LOCKED).
// Go n'appelle JAMAIS le worker directement : il pose une ligne et répond
// tout de suite à l'utilisateur avec l'identifiant de suivi ; le statut
// final se lit en base (confirmation, jamais une réponse réseau).
//
// Payload : RÉFÉRENCES seulement (clés R2, chemins, filtres) — aucun blob,
// aucun secret (la clé de chiffrement d'une sauvegarde reste dans l'env
// du worker, jamais dans la file).
package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Statuts de la file (contrat partagé avec worker-rs/src/db.rs).
const (
	JobPending    = "pending"
	JobProcessing = "processing"
	JobDone       = "done"
	JobFailed     = "failed"
)

// Job — lecture d'une ligne de la file (suivi par identifiant).
type Job struct {
	ID          string
	Type        string
	Version     int
	Capability  string
	AccountID   string
	Status      string
	Attempts    int
	MaxAttempts int
	LastError   string
	ResultRef   string
	CreatedAt   time.Time
	StartedAt   *time.Time
	FinishedAt  *time.Time
}

// EnqueueJob — pose un job dans la file et renvoie son identifiant.
//
// typ       : type de capacité côté worker (ex. "backup.export") ;
// version   : version du contrat (le worker REFUSE toute version inconnue
//             par un échec permanent explicite — plus de silent drift) ;
// capability: clé du feature flag de bascule (indépendante du type, une
//             même capacité peut porter plusieurs types) ;
// accountID : vide = job global (plateforme), sinon périmètre compte.
func (p *PG) EnqueueJob(ctx context.Context, typ string, version int, capability, accountID string, payload any) (string, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("jobs : sérialisation du payload : %w", err)
	}
	var id string
	err = p.db.QueryRowContext(ctx, `
	        INSERT INTO jobs (type, version, capability, account_id, payload)
	        VALUES ($1, $2, $3, $4, $5::jsonb)
	        RETURNING id::text`,
		typ, version, capability, accountID, string(raw)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("jobs : enqueue %s : %w", typ, err)
	}
	return id, nil
}

// JobStatus — lit le statut d'un job par identifiant (la confirmation de
// fin se fait TOUJOURS par cette lecture, jamais par une réponse réseau).
func (p *PG) JobStatus(ctx context.Context, id string) (Job, error) {
	var j Job
	var started, finished *time.Time
	err := p.db.QueryRowContext(ctx, `
	        SELECT id::text, type, version, capability, account_id, status,
	               attempts, max_attempts, last_error, result_ref,
	               created_at, started_at, finished_at
	        FROM jobs WHERE id = $1`, id).
		Scan(&j.ID, &j.Type, &j.Version, &j.Capability, &j.AccountID, &j.Status,
			&j.Attempts, &j.MaxAttempts, &j.LastError, &j.ResultRef,
			&j.CreatedAt, &started, &finished)
	if err != nil {
		return Job{}, fmt.Errorf("jobs : lecture %s : %w", id, err)
	}
	j.StartedAt = started
	j.FinishedAt = finished
	return j, nil
}

// CountPendingJobs — nombre de jobs pending/processing d'un type donné
// (garde-fou du planificateur : pas d'empilement quand le worker est
// arrêté — la file déborde silencieusement sinon).
func (p *PG) CountPendingJobs(ctx context.Context, typ string) (int, error) {
	var n int
	err := p.db.QueryRowContext(ctx, `
	        SELECT count(*) FROM jobs
	        WHERE type = $1 AND status IN ('pending','processing')`, typ).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("jobs : comptage pending %s : %w", typ, err)
	}
	return n, nil
}

// EnqueueJob / CountPendingJobs / JobStatus — façade Store : les
// planificateurs ne manipulent jamais *PG directement. Mode JSON (dev
// sans PostgreSQL) → erreur franche, jamais un panique nil.
func (s *Store) EnqueueJob(ctx context.Context, typ string, version int, capability, accountID string, payload any) (string, error) {
	if s.pg == nil {
		return "", fmt.Errorf("jobs : mode JSON sans PostgreSQL — file indisponible")
	}
	return s.pg.EnqueueJob(ctx, typ, version, capability, accountID, payload)
}

// CountPendingJobs — façade Store (cf. PG.CountPendingJobs).
func (s *Store) CountPendingJobs(ctx context.Context, typ string) (int, error) {
	if s.pg == nil {
		return 0, fmt.Errorf("jobs : mode JSON sans PostgreSQL — file indisponible")
	}
	return s.pg.CountPendingJobs(ctx, typ)
}

// JobStatus — façade Store (cf. PG.JobStatus).
func (s *Store) JobStatus(ctx context.Context, id string) (Job, error) {
	if s.pg == nil {
		return Job{}, fmt.Errorf("jobs : mode JSON sans PostgreSQL — file indisponible")
	}
	return s.pg.JobStatus(ctx, id)
}
