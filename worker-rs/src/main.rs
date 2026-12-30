//! mikcloud-worker — worker Rust des tâches lourdes du backend 403shield
//! (N°358). Consomme la file PostgreSQL `jobs` (SKIP LOCKED), exécute les
//! capacités enregistrées et confirme chaque statut EN BASE (jamais de
//! réponse réseau : Go lit la vérité par identifiant).
//!
//! Un seul binaire, modulaire : chaque nouvelle tâche lourde = un module
//! enregistré dans le registre, jamais un nouveau service.

mod backoff;
mod backup;
mod contract;
mod db;
mod dnsfeeds;
mod registry;
mod vpnreconcile;

use std::time::Duration;

/// Config — tout par variables d'environnement (aucun flag en dur) :
///   DATABASE_URL      DSN PostgreSQL (obligatoire)
///   WORKER_ID         identité du worker (défaut : hostname-pid)
///   POLL_INTERVAL_MS  tempo entre deux polls à vide (défaut 5000)
///   STALE_MINUTES     âge d'un job processing avant requeue (défaut 10)
struct Config {
    dsn: String,
    worker_id: String,
    poll_interval: Duration,
    stale_after: Duration,
}

impl Config {
    fn from_env() -> anyhow::Result<Self> {
        let dsn = std::env::var("DATABASE_URL")
            .map_err(|_| anyhow::anyhow!("DATABASE_URL manquant (DSN PostgreSQL de la file jobs)"))?;
        let worker_id = std::env::var("WORKER_ID").unwrap_or_else(|_| {
            let host = std::fs::read_to_string("/etc/hostname").unwrap_or_default();
            format!("{}-{}", host.trim(), std::process::id())
        });
        let poll_ms: u64 = std::env::var("POLL_INTERVAL_MS")
            .ok()
            .and_then(|v| v.parse().ok())
            .unwrap_or(5_000);
        let stale_min: u64 = std::env::var("STALE_MINUTES")
            .ok()
            .and_then(|v| v.parse().ok())
            .unwrap_or(10);
        Ok(Config {
            dsn,
            worker_id,
            poll_interval: Duration::from_millis(poll_ms),
            stale_after: Duration::from_secs(stale_min * 60),
        })
    }
}

#[tokio::main]
async fn main() -> anyhow::Result<()> {
    let cfg = Config::from_env()?;
    println!(
        "[worker] {} — file jobs (poll {:?}, reaper {:?}) — capacités : {:?}",
        cfg.worker_id,
        cfg.poll_interval,
        cfg.stale_after,
        registry::supported_types()
    );
    let mut client = db::connect(&cfg.dsn).await?;

    // Arrêt propre sur SIGTERM : le job en cours finit, le reaper le
    // recrera au redémarrage suivant.
    let mut stop = tokio::signal::unix::signal(tokio::signal::unix::SignalKind::terminate())?;
    tokio::select! {
        _ = run_loop(&mut client, &cfg) => {},
        _ = stop.recv() => println!("[worker] SIGTERM — arrêt."),
    }
    Ok(())
}

async fn run_loop(client: &mut tokio_postgres::Client, cfg: &Config) -> anyhow::Result<()> {
    loop {
        // Reaper : les jobs abandonnés par un worker mort repartent en
        // pending (tentative comptée) — la file ne se bloque jamais.
        match db::requeue_stale(client, cfg.stale_after).await {
            Ok(n) if n > 0 => println!("[worker] reaper : {n} job(s) processing abandonné(s) requeueé(s)"),
            Err(e) => eprintln!("[worker] reaper : {e}"),
            _ => {}
        }
        match db::claim_next(client, &cfg.worker_id).await {
            Ok(Some(job)) => {
                let sid = &job.id[..8.min(job.id.len())];
                println!("[worker] job {} ({}) réclamé", sid, job.r#type);
                match registry::dispatch(&job).await {
                    Ok(result_ref) => {
                        match db::complete(client, &job.id, &cfg.worker_id, &result_ref).await {
                            Ok(1) => println!("[worker] job {} → done ({})", sid, result_ref),
                            Ok(_) => println!("[worker] job {} déjà finalisé (double statut ignoré)", sid),
                            Err(e) => eprintln!("[worker] confirmation impossible pour {} : {e} — le reaper le recrera", sid),
                        }
                    }
                    Err(e) => {
                        let retryable = matches!(e, registry::JobError::Retryable(_));
                        let backoff = backoff::backoff_for_attempt(job.attempts as u32);
                        match db::fail(client, &job.id, &cfg.worker_id, &e.to_string(), retryable, backoff).await {
                            Ok(1) => println!(
                                "[worker] job {} → {} ({})",
                                sid,
                                if retryable { "rejeu programmé" } else { "échec définitif" },
                                e
                            ),
                            Ok(_) => println!("[worker] job {} plus à nous (ignoré)", sid),
                            Err(dberr) => eprintln!("[worker] échec d'enregistrement d'échec pour {} : {dberr}", sid),
                        }
                    }
                }
            }
            Ok(None) => tokio::time::sleep(cfg.poll_interval).await,
            Err(e) => {
                eprintln!("[worker] claim impossible : {e} — nouvelle tentative dans {:?}", cfg.poll_interval);
                tokio::time::sleep(cfg.poll_interval).await;
            }
        }
    }
}
