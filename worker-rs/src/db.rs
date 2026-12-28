//! Accès PostgreSQL du worker : claims `FOR UPDATE SKIP LOCKED`,
//! confirmations idempotentes et reaper des jobs bloqués (N°358).

use anyhow::{Context as _, Result};
use std::time::Duration;
use tokio_postgres::Client;

/// Job réclamé par ce worker (verrouillé en base, statut `processing`).
#[derive(Debug, Clone)]
pub struct ClaimedJob {
    pub id: String,
    pub r#type: String,
    pub version: i32,
    pub payload: serde_json::Value,
    pub attempts: i32,
    pub max_attempts: i32,
}

/// DDL idempotent — le worker peut démarrer AVANT le backend Go (file
/// prête dans tous les ordres de déploiement). Aligné mot pour mot sur
/// backend/internal/store/pg_schema.go (N°358).
const JOBS_DDL: &str = "
CREATE TABLE IF NOT EXISTS jobs (
    id           UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    type         TEXT NOT NULL,
    version      INTEGER NOT NULL DEFAULT 1,
    capability   TEXT NOT NULL,
    account_id   TEXT NOT NULL DEFAULT '',
    payload      JSONB NOT NULL,
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending','processing','done','failed')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    last_error   TEXT NOT NULL DEFAULT '',
    result_ref   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    not_before   TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at   TIMESTAMPTZ,
    finished_at  TIMESTAMPTZ,
    locked_at    TIMESTAMPTZ,
    locked_by    TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_jobs_status_pending ON jobs (status, not_before, created_at);
ALTER TABLE jobs ENABLE ROW LEVEL SECURITY;
";

/// ensure_schema — crée la file si absente (idempotent).
pub async fn ensure_schema(client: &Client) -> Result<()> {
    client
        .batch_execute(JOBS_DDL)
        .await
        .context("création du schéma jobs")
}

/// connect — ouvre la connexion (DSN de DATABASE_URL).
pub async fn connect(dsn: &str) -> Result<Client> {
    let (client, connection) = tokio_postgres::connect(dsn, tokio_postgres::NoTls)
        .await
        .context("connexion PostgreSQL (DATABASE_URL)")?;
    // La connexion socket vit dans sa propre tâche (requirement tokio-postgres).
    tokio::spawn(async move {
        if let Err(e) = connection.await {
            eprintln!("[jobs] connexion SQL fermée : {e}");
        }
    });
    ensure_schema(&client).await?;
    Ok(client)
}

/// claim_next — prend LE prochain job éligible (`pending`, `not_before`
/// atteint), le passe en `processing` sous verrou SKIP LOCKED et le renvoie.
/// Deux workers ne peuvent JAMAIS réclamer le même job. `None` = file vide
/// (ou rien d'encore éligible).
pub async fn claim_next(client: &mut Client, worker_id: &str) -> Result<Option<ClaimedJob>> {
    let tx = client
        .transaction()
        .await
        .context("ouverture de transaction de claim")?;
    let row = tx
        .query_opt(
            "SELECT id::text, type, version, payload, attempts, max_attempts
             FROM jobs
             WHERE status = 'pending' AND not_before <= now()
             ORDER BY created_at
             FOR UPDATE SKIP LOCKED
             LIMIT 1",
            &[],
        )
        .await
        .context("sélection SKIP LOCKED")?;
    let Some(row) = row else {
        tx.rollback().await.ok();
        return Ok(None);
    };
    let id: String = row.get(0);
    let attempts: i32 = row.get(4);
    tx.execute(
        "UPDATE jobs
         SET status = 'processing', locked_at = now(), locked_by = $1,
             started_at = now(), attempts = attempts + 1
         WHERE id = $2",
        &[&worker_id, &uuid::Uuid::parse_str(&id).context("uuid invalide")?],
    )
    .await
    .context("passage en processing")?;
    tx.commit().await.context("commit du claim")?;
    Ok(Some(ClaimedJob {
        id,
        r#type: row.get(1),
        version: row.get(2),
        payload: row.get(3),
        attempts: attempts + 1,
        max_attempts: row.get(5),
    }))
}

/// complete — confirme la fin RÉUSSIE : `done` + référence du livrable.
/// Idempotent : si le job n'est plus en `processing` pour CE worker
/// (déjà complété, ré-appliqué par le reaper, etc.), zéro ligne est
/// modifiée — un double statut ne compte jamais deux fois.
pub async fn complete(client: &Client, id: &str, worker_id: &str, result_ref: &str) -> Result<u64> {
    let n = client
        .execute(
            "UPDATE jobs
             SET status = 'done', finished_at = now(), result_ref = $3,
                 locked_by = '', locked_at = NULL
             WHERE id = $1 AND locked_by = $2 AND status = 'processing'",
            &[&uuid::Uuid::parse_str(id).context("uuid invalide")?, &worker_id, &result_ref],
        )
        .await
        .context("confirmation done")?;
    Ok(n)
}

/// fail — enregistre un échec : rejeu avec recul si la tentative n'est pas
/// épuisée ET que l'erreur est réessayable, `failed` définitif sinon.
/// Retourne le nombre de lignes modifiées (0 = job plus à nous).
pub async fn fail(
    client: &Client,
    id: &str,
    worker_id: &str,
    error: &str,
    retryable: bool,
    backoff: Duration,
) -> Result<u64> {
    let n = client
        .execute(
            "UPDATE jobs
             SET last_error = $3,
                 status = CASE
                     WHEN $4 AND attempts < max_attempts THEN 'pending'
                     ELSE 'failed'
                 END,
                 not_before = CASE WHEN $4 AND attempts < max_attempts
                                   THEN now() + ($5::bigint * interval '1 second')
                                   ELSE not_before END,
                 finished_at = CASE WHEN $4 AND attempts < max_attempts
                                    THEN NULL ELSE now() END,
                 locked_by = '', locked_at = NULL
             WHERE id = $1 AND locked_by = $2 AND status = 'processing'",
            &[
                &uuid::Uuid::parse_str(id).context("uuid invalide")?,
                &worker_id,
                &error,
                &retryable,
                &(backoff.as_secs() as i64),
            ],
        )
        .await
        .context("enregistrement d'échec")?;
    Ok(n)
}

/// requeue_stale — reaper : tout job resté `processing` au-delà de
/// `stale_after` (worker tué, réseau coupé) repart en `pending` avec son
/// tentative comptée — il sera réessayé ou échouera définitivement selon
/// `max_attempts`. Retourne le nombre de jobs requeueés.
pub async fn requeue_stale(client: &Client, stale_after: Duration) -> Result<u64> {
    let n = client
        .execute(
            "UPDATE jobs
             SET status = 'pending', locked_by = '', locked_at = NULL,
                 not_before = now() + ($1::bigint * interval '1 second')
             WHERE status = 'processing' AND locked_at < now() - ($1::bigint * interval '1 second')",
            &[&(stale_after.as_secs() as i64)],
        )
        .await
        .context("requeue des jobs bloqués")?;
    Ok(n)
}

/// read_status — lecture brute du statut (diagnostic, healthcheck).
pub async fn read_status(client: &Client, id: &str) -> Result<Option<(String, i32, String)>> {
    let row = client
        .query_opt(
            "SELECT status, attempts, coalesce(last_error,'') FROM jobs WHERE id = $1",
            &[&uuid::Uuid::parse_str(id).context("uuid invalide")?],
        )
        .await
        .context("lecture de statut")?;
    Ok(row.map(|r| (r.get(0), r.get(1), r.get(2))))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn test_dsn() -> Option<String> {
        std::env::var("TEST_DATABASE_URL").ok()
    }

    /// test_connect — connexion neuve par test (chaque #[tokio::test] porte
    /// son propre runtime ; la connexion doit vivre ET mourir avec lui).
    async fn test_connect() -> Client {
        let dsn = std::env::var("TEST_DATABASE_URL").expect("TEST_DATABASE_URL");
        connect(&dsn).await.expect("connexion")
    }

    /// SERIALIZATION des tests DB : ils partagent la table `jobs` et se
    /// marcheraient dessus en parallèle (DELETE d'un test purge le job
    /// qu'un autre vient d'inserer). Verrou global tenu du début à la fin
    /// de chaque test (runtime current_thread : le garde n'est pas Send,
    /// c'est accepté).
    static TEST_TABLE_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

    #[tokio::test]
    async fn claim_prend_le_plus_ancien_et_passe_en_processing() {
        let Some(_dsn) = test_dsn() else { return };
        let _table = TEST_TABLE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
        let mut client = test_connect().await;
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
        client
            .execute(
                "INSERT INTO jobs (type, version, capability, payload)
                 VALUES ('backup.export', 1, 'backup', '{\"version\":1,\"output_dir\":\"/tmp/x\"}')",
                &[],
            )
            .await
            .unwrap();
        let job = claim_next(&mut client, "worker-test").await.unwrap().expect("un job");
        assert_eq!(job.r#type, "backup.export");
        assert_eq!(job.attempts, 1);
        // Second claim : plus rien en pending.
        assert!(claim_next(&mut client, "worker-test").await.unwrap().is_none());
        // Statut en base : processing, verrouillé par ce worker.
        let (status, attempts, _) = read_status(&client, &job.id).await.unwrap().unwrap();
        assert_eq!(status, "processing");
        assert_eq!(attempts, 1);
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
    }

    #[tokio::test]
    async fn complete_est_idempotent_et_verrouille_au_worker() {
        let Some(_dsn) = test_dsn() else { return };
        let _table = TEST_TABLE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
        let mut client = test_connect().await;
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
        client
            .execute(
                "INSERT INTO jobs (type, version, capability, payload)
                 VALUES ('backup.export', 1, 'backup', '{\"version\":1,\"output_dir\":\"/tmp/x\"}')",
                &[],
            )
            .await
            .unwrap();
        let job = claim_next(&mut client, "worker-test").await.unwrap().expect("un job");
        // Un AUTRE worker ne peut ni compléter ni échouer ce job.
        assert_eq!(complete(&client, &job.id, "worker-autre", "/tmp/a").await.unwrap(), 0);
        assert_eq!(fail(&client, &job.id, "worker-autre", "x", false, Duration::from_secs(1)).await.unwrap(), 0);
        // Le bon worker complète.
        assert_eq!(complete(&client, &job.id, "worker-test", "/tmp/a").await.unwrap(), 1);
        // Double statut : ignoré (0 ligne).
        assert_eq!(complete(&client, &job.id, "worker-test", "/tmp/a").await.unwrap(), 0);
        let (status, _, _) = read_status(&client, &job.id).await.unwrap().unwrap();
        assert_eq!(status, "done");
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
    }

    #[tokio::test]
    async fn fail_reessaie_avec_recul_puis_echoue_definitivement() {
        let Some(_dsn) = test_dsn() else { return };
        let _table = TEST_TABLE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
        let mut client = test_connect().await;
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
        client
            .execute(
                "INSERT INTO jobs (type, version, capability, payload, max_attempts)
                 VALUES ('backup.export', 1, 'backup', '{\"version\":1,\"output_dir\":\"/tmp/x\"}', 2)",
                &[],
            )
            .await
            .unwrap();
        // Essai 1 : échec réessayable → pending + not_before futur.
        let job = claim_next(&mut client, "worker-test").await.unwrap().expect("un job");
        assert_eq!(fail(&client, &job.id, "worker-test", "panne réseau", true, Duration::from_secs(30)).await.unwrap(), 1);
        let (status, attempts, err) = read_status(&client, &job.id).await.unwrap().unwrap();
        assert_eq!(status, "pending");
        assert_eq!(attempts, 1);
        assert_eq!(err, "panne réseau");
        // Essai 2 (dernier) : on avance not_before (le rejeu attendrait
        // normalement son recul de 30 s).
        client.execute("UPDATE jobs SET not_before = now()", &[]).await.unwrap();
        let job = claim_next(&mut client, "worker-test").await.unwrap().expect("rejeu");
        assert_eq!(job.attempts, 2);
        assert_eq!(fail(&client, &job.id, "worker-test", "panne réseau", true, Duration::from_secs(30)).await.unwrap(), 1);
        let (status, _, _) = read_status(&client, &job.id).await.unwrap().unwrap();
        assert_eq!(status, "failed");
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
    }

    #[tokio::test]
    async fn requeue_stale_recupere_un_job_abandonne() {
        let Some(_dsn) = test_dsn() else { return };
        let _table = TEST_TABLE_LOCK.lock().unwrap_or_else(|e| e.into_inner());
        let mut client = test_connect().await;
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
        client
            .execute(
                "INSERT INTO jobs (type, version, capability, payload)
                 VALUES ('backup.export', 1, 'backup', '{\"version\":1,\"output_dir\":\"/tmp/x\"}')",
                &[],
            )
            .await
            .unwrap();
        let job = claim_next(&mut client, "worker-mort").await.unwrap().expect("un job");
        // Vieillissement forcé du verrou.
        client
            .execute("UPDATE jobs SET locked_at = now() - interval '1 hour' WHERE id = $1", &[&uuid::Uuid::parse_str(&job.id).unwrap()])
            .await
            .unwrap();
        assert_eq!(requeue_stale(&client, Duration::from_secs(600)).await.unwrap(), 1);
        let (status, attempts, _) = read_status(&client, &job.id).await.unwrap().unwrap();
        assert_eq!(status, "pending");
        assert_eq!(attempts, 1);
        client.execute("DELETE FROM jobs", &[]).await.unwrap();
    }
}
