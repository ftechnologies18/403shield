//! Contrat versionné Go ↔ worker (N°358).
//!
//! Chaque capacité publie un type (`backup.export`, …) et une ou plusieurs
//! versions de payload. Règle absolue : une version inconnue est un échec
//! PERMANENT explicite (`UnknownVersion`) — jamais une boucle de rejeu, le
//! job est marqué `failed` avec un code lisible ; un déploiement Go en amont
//! d'une version de worker ne peut donc pas noyer la file.

use serde_json::Value;

/// Types de capacités (contrat partagé — backend/internal/store/pg_jobs.go).
pub const BACKUP_EXPORT: &str = "backup.export";
pub const THREATFEED_PARSE: &str = "threatfeed.parse";
pub const CSV_EXPORT: &str = "csv.export";

/// Versions courantes des contrats, par capacité.
pub const BACKUP_EXPORT_VERSION: i32 = 1;

/// Erreur de contrat — toujours PERMANENTE (pas de rejeu).
#[derive(Debug, thiserror::Error)]
pub enum ContractError {
    /// Version de payload non supportée par ce worker.
    #[error("version de contrat inconnue : {got} (supportées : {supported:?})")]
    UnknownVersion { got: i32, supported: Vec<i32> },
    /// Type de capacité inconnu de ce build du worker.
    #[error("capacité inconnue : {0}")]
    UnknownType(String),
    /// Payload non conforme au schéma de la version.
    #[error("payload invalide : {0}")]
    InvalidPayload(String),
}

/// check_version — garde-fou central : toute capacité DOIT valider la
/// version de son payload avant de l'interpréter.
pub fn check_version(supported: &[i32], got: i32) -> Result<(), ContractError> {
    if supported.contains(&got) {
        Ok(())
    } else {
        Err(ContractError::UnknownVersion { got, supported: supported.to_vec() })
    }
}

/// Payload de `backup.export` v1 — RÉFÉRENCES seulement : ni blob ni secret
/// (la clé de chiffrement vient de l'env du worker, jamais de la file).
#[derive(Debug, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct BackupExportV1 {
    pub version: i32,
    /// Répertoire de sortie (ex. /var/backups/mikcloud) — chemin du HOST
    /// du worker, jamais un chemin client.
    pub output_dir: String,
    /// Préfixe du fichier produit (défaut « mikcloud-backup »).
    #[serde(default = "default_backup_prefix")]
    pub prefix: String,
}

fn default_backup_prefix() -> String {
    "mikcloud-backup".to_string()
}

/// parse_backup_export — valide la version puis le schéma du payload.
pub fn parse_backup_export(payload: &Value) -> Result<BackupExportV1, ContractError> {
    let raw_version = payload
        .get("version")
        .and_then(Value::as_i64)
        .ok_or_else(|| ContractError::InvalidPayload("champ « version » manquant".into()))?;
    check_version(&[BACKUP_EXPORT_VERSION], raw_version as i32)?;
    serde_json::from_value(payload.clone())
        .map_err(|e| ContractError::InvalidPayload(e.to_string()))
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn backup_v1_accepte_la_version_courante() {
        let p = json!({"version": 1, "output_dir": "/tmp/bk"});
        let got = parse_backup_export(&p).expect("v1 valide");
        assert_eq!(got.output_dir, "/tmp/bk");
        assert_eq!(got.prefix, "mikcloud-backup");
    }

    #[test]
    fn backup_refuse_une_version_future() {
        let p = json!({"version": 999, "output_dir": "/tmp/bk"});
        let err = parse_backup_export(&p).expect_err("v999 doit être refusée");
        match err {
            ContractError::UnknownVersion { got, .. } => assert_eq!(got, 999),
            other => panic!("mauvaise erreur : {other:?}"),
        }
    }

    #[test]
    fn backup_refuse_un_champ_inconnu() {
        // deny_unknown_fields : un payload Go enrichi sans bump de version
        // doit échouer FRANCHEMENT côté worker (drift détecté, pas ignoré).
        let p = json!({"version": 1, "output_dir": "/tmp/bk", "surprise": true});
        let err = parse_backup_export(&p).expect_err("champ inconnu doit être refusé");
        assert!(matches!(err, ContractError::InvalidPayload(_)));
    }

    #[test]
    fn backup_refuse_un_payload_sans_version() {
        let p = json!({"output_dir": "/tmp/bk"});
        let err = parse_backup_export(&p).expect_err("version manquante");
        assert!(matches!(err, ContractError::InvalidPayload(_)));
    }
}

// ── N°368 — capacité `dns.feeds` v1 ────────────────────────────────────────
//
// Le rafraîchissement des listes du bouclier DNS (menaces URLhaus/OpenPhish,
// catégories adulte/jeux d'argent) quitte le processus API pour le worker :
// un export URLhaus de 83 Mo ne coexiste plus avec les requêtes DoH/DoT/UDP53
// sur une VM de 1 Go. La clause RÉFÉRENCES-SEULEMENT du N°358 s'applique
// INTEGRALEMENT : le payload ne porte QUE des URLs PUBLIQUES — la clé
// Auth-Key abuse.ch reste dans l'ENV du worker (URLHAUS_AUTH_KEY), exactement
// comme BACKUP_KEY ; l'export authentifié est reconstruit par le worker.
// Le résultat n'est pas un fichier mais des lignes `dns_feed_state` — le
// backend Go relit la table et publie les agrégats atomiquement (la mémoire
// du résolveur vit dans le processus Go, jamais dans le worker).

/// Type de la capacité de rafraîchissement des listes DNS.
pub const DNS_FEEDS: &str = "dns.feeds";
/// Version courante du contrat `dns.feeds`.
pub const DNS_FEEDS_VERSION: i32 = 1;

/// Type de la capacité d'observation du tunnel WireGuard (N°370).
pub const VPN_RECONCILE: &str = "vpn.reconcile";
/// Version courante du contrat `vpn.reconcile`.
pub const VPN_RECONCILE_VERSION: i32 = 1;

/// Payload de `vpn.reconcile` v1 — VIDE volontairement : l'observateur n'a
/// besoin d'aucune référence (la cible est la boucle locale wg-mini, le
/// secret vient de l'env du worker — clause références-seulement N°358).
/// Un payload enrichi côté Go sans bump de version échoue FRANCHEMENT
/// (deny_unknown_fields — drift détecté, jamais ignoré).
#[derive(Debug, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct VpnReconcileV1 {
    pub version: i32,
}

/// parse_vpn_reconcile — valide la version puis le schéma du payload.
pub fn parse_vpn_reconcile(payload: &Value) -> Result<VpnReconcileV1, ContractError> {
    let raw_version = payload
        .get("version")
        .and_then(Value::as_i64)
        .ok_or_else(|| ContractError::InvalidPayload("champ « version » manquant".into()))?;
    check_version(&[VPN_RECONCILE_VERSION], raw_version as i32)?;
    serde_json::from_value(payload.clone())
        .map_err(|e| ContractError::InvalidPayload(e.to_string()))
}

/// Un genre de listes à rafraîchir (références publiques uniquement).
#[derive(Debug, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DnsFeedKindV1 {
    /// Genre : `threats` | `adult` | `gambling` (contrat Go ↔ Rust).
    pub kind: String,
    /// Flux publics du genre (format « hosts » ou un-domaine/URL par ligne).
    pub urls: Vec<String>,
    /// Flux de BASE à soustraire (categories « alternate = base + genre ») —
    /// la publicité ne rejoint jamais une catégorie de filtrage.
    #[serde(default)]
    pub base: Vec<String>,
}

/// Payload de `dns.feeds` v1.
#[derive(Debug, serde::Deserialize)]
#[serde(deny_unknown_fields)]
pub struct DnsFeedsV1 {
    pub version: i32,
    pub kinds: Vec<DnsFeedKindV1>,
}

/// parse_dns_feeds — valide la version puis le schéma du payload.
pub fn parse_dns_feeds(payload: &Value) -> Result<DnsFeedsV1, ContractError> {
    let raw_version = payload
        .get("version")
        .and_then(Value::as_i64)
        .ok_or_else(|| ContractError::InvalidPayload("champ « version » manquant".into()))?;
    check_version(&[DNS_FEEDS_VERSION], raw_version as i32)?;
    let parsed: DnsFeedsV1 = serde_json::from_value(payload.clone())
        .map_err(|e| ContractError::InvalidPayload(e.to_string()))?;
    if parsed.kinds.is_empty() {
        return Err(ContractError::InvalidPayload("aucun genre à rafraîchir".into()));
    }
    Ok(parsed)
}

#[cfg(test)]
mod vpn_tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn vpn_reconcile_v1_accepte_le_payload_nu() {
        let p = json!({"version": 1});
        let got = parse_vpn_reconcile(&p).expect("v1 valide");
        assert_eq!(got.version, 1);
    }

    #[test]
    fn vpn_reconcile_refuse_une_version_future() {
        let err = parse_vpn_reconcile(&json!({"version": 2})).expect_err("v2 refusée");
        assert!(matches!(err, ContractError::UnknownVersion { got: 2, .. }));
    }

    #[test]
    fn vpn_reconcile_refuse_un_payload_enrichi_sans_bump() {
        // deny_unknown_fields : le drift Go→Rust est détecté FRANCHEMENT.
        let err = parse_vpn_reconcile(&json!({"version": 1, "surprise": true}))
            .expect_err("champ inconnu refusé");
        assert!(matches!(err, ContractError::InvalidPayload(_)));
    }

    #[test]
    fn vpn_reconcile_refuse_un_payload_sans_version() {
        assert!(matches!(
            parse_vpn_reconcile(&json!({})),
            Err(ContractError::InvalidPayload(_))
        ));
    }
}
