//! Capacité `backup.export` (N°358, T4 — implémentation à venir).
//!
//! T1 pose le contrat ; l'export réel (dump SQL → JSON mikbackup → AES-256-GCM)
//! arrive avec la tâche dédiée. Le module valide déjà le contrat : un payload
//! malformé échoue ici en PERMANENT, jamais en rejeu.

use crate::contract::BackupExportV1;
use crate::registry::JobError;

/// run — export chiffré de toutes les tables du schéma public.
pub fn run(_payload: &BackupExportV1) -> Result<String, JobError> {
    // T4 : implémentation réelle (streaming par table, format mikbackup v1).
    Err(JobError::Permanent(
        "backup.export : capacité déclarée, implémentation livrée par la tâche T4".into(),
    ))
}
