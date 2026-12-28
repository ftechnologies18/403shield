//! Registre des capacités (N°358) — une tâche lourde = un module enregistré,
//! jamais un nouveau service. Le dispatch valide le type puis la version
//! AVANT tout traitement ; les deux inconnus sont des échecs PERMANENTS
//! (jamais de rejeu sur un contrat incompris).

use crate::contract::{self, ContractError};
use crate::db::ClaimedJob;
use serde_json::Value;

/// Résultat d'un dispatch : référence du livrable (clé R2, chemin, …).
pub type CapabilityResult = String;

/// Erreur d'exécution d'une capacité : réessayable (panne réseau, base
/// indisponible) ou permanente (contrat invalide, donnée absente).
#[derive(Debug, thiserror::Error)]
pub enum JobError {
    #[error("réessayable : {0}")]
    Retryable(String),
    #[error("permanent : {0}")]
    Permanent(String),
}

impl From<ContractError> for JobError {
    fn from(e: ContractError) -> Self {
        JobError::Permanent(e.to_string())
    }
}

/// dispatch — route un job réclamé vers sa capacité. L'ordre est crucial :
/// 1. type inconnu → Permanent (le build ne connaît pas cette capacité) ;
/// 2. version inconnue → Permanent via check_version (contrat incompris) ;
/// 3. exécution → Retryable/Permanent selon la nature de l'erreur.
pub async fn dispatch(job: &ClaimedJob) -> Result<CapabilityResult, JobError> {
    match job.r#type.as_str() {
        contract::BACKUP_EXPORT => {
            let payload = contract::parse_backup_export(&job.payload)?;
            crate::backup::run(&payload).await
        }
        // Capacités v2+ (threatfeed.parse, csv.export) : refus explicite
        // tant que le module n'est pas enregistré — jamais un rejeu fantôme.
        other => Err(JobError::Permanent(format!(
            "capacité non enregistrée dans ce build : {other}"
        ))),
    }
}

/// supported_types — inventaire des capacités de CE build (healthcheck).
pub fn supported_types() -> &'static [&'static str] {
    &[contract::BACKUP_EXPORT]
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn job(r#type: &str, version: i32, payload: Value) -> ClaimedJob {
        ClaimedJob {
            id: "00000000-0000-0000-0000-000000000000".into(),
            r#type: r#type.into(),
            version,
            payload,
            attempts: 1,
            max_attempts: 3,
        }
    }

    #[tokio::test]
    async fn type_inconnu_est_permanent() {
        let err = dispatch(&job("capacite.fantome", 1, json!({}))).await.expect_err("inconnu");
        assert!(matches!(err, JobError::Permanent(_)));
    }

    #[tokio::test]
    async fn version_inconnue_est_permanente() {
        let err = dispatch(&job(
            "backup.export",
            999,
            json!({"version": 999, "output_dir": "/tmp/x"}),
        ))
        .await
        .expect_err("v999");
        match err {
            JobError::Permanent(msg) => assert!(msg.contains("version"), "{msg}"),
            other => panic!("mauvaise erreur : {other:?}"),
        }
    }
}
