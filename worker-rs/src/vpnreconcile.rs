//! Capacité `vpn.reconcile` v1 (N°370) — OBSERVATEUR du tunnel WireGuard
//! dans le WORKER : la liste des peers réels du wg0 (wg-mini /v1/list) et
//! l'état du serveur (wg-mini /v1/status) sont échantillonnés hors du
//! processus API et écrits dans `vpn_vm_state` — le backend Go relit la
//! table pour les statistiques publiques et la détection de dérive
//! (cloud actif ↔ VM absent = cicatrisation par sa conf stockée).
//!
//! CLAUSE RÉFÉRENCES-SEULEMENT (N°358, doctrine dns.feeds) : le payload ne
//! porte AUCUNE donnée ; le secret wg-mini (WG_MINI_SECRET) vit dans l'ENV
//! du worker et ne traverse JAMAIS la file. Les appels sont en boucle locale
//! (127.0.0.1:4020), signés HMAC-SHA256 — MÊME frontière de confiance que
//! le backend Go (wgmini.go), jamais une traversée réseau publique.
//!
//! ÉCHECS : wg-mini injoignable → RETRYABLE (panne transitoire, backoff) ;
//! signature refusée (401) ou wg-mini antérieur à v7 (route /v1/status
//! absente) → PERMANENT avec consigne exploitant (ops-wg-mini-install /
//! alignement worker.env) — jamais un rejeu fantôme sur un contrat incompris.

use crate::contract::VpnReconcileV1;
use crate::registry::JobError;
use anyhow::Context as _;
use hmac::{Hmac, Mac};
use serde::Deserialize;
use sha2::Sha256;
use std::time::{SystemTime, UNIX_EPOCH};
use tokio_postgres::Client;

/// DDL idempotent — aligné mot pour mot sur backend/internal/store/pg_schema.go
/// (N°370). Le worker peut démarrer AVANT le backend Go.
const VPN_VM_STATE_DDL: &str = "
CREATE TABLE IF NOT EXISTS vpn_vm_state (
    name         TEXT PRIMARY KEY,
    kind         TEXT NOT NULL DEFAULT '',
    ipv4         TEXT NOT NULL DEFAULT '',
    handshake_at TIMESTAMPTZ,
    rx_bytes     BIGINT NOT NULL DEFAULT 0,
    tx_bytes     BIGINT NOT NULL DEFAULT 0,
    seen_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
";

/// wg-mini : URL (env WG_MINI_URL, défaut boucle locale — le port du
/// registre, décision D3-a de N°289) et bornes d'un appel.
const WG_MINI_DEFAULT_URL: &str = "http://127.0.0.1:4020";
const WG_MINI_TIMEOUT_SECS: u64 = 10;

/// hmac_headers — les deux en-têtes d'un appel wg-mini signé : la signature
/// couvre « <timestamp>. » + corps (MÊME schéma que le backend Go,
/// wgmini.go wgMiniCall — vérification en temps constant côté wg-mini,
/// fenêtre ±120 s). GET ⇒ corps vide.
fn hmac_headers(secret: &str, body: &[u8]) -> Result<(String, String), JobError> {
    let ts = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    let mut mac = Hmac::<Sha256>::new_from_slice(secret.as_bytes())
        .map_err(|_| JobError::Permanent("WG_MINI_SECRET invalide (clé HMAC vide)".into()))?;
    let stem = format!("{ts}.");
    mac.update(stem.as_bytes());
    mac.update(body);
    Ok((ts.to_string(), hex::encode(mac.finalize().into_bytes())))
}

/// wg_mini_get — un appel signé vers la boucle locale (curl système : la
/// boucle reste en HTTP pur, même décision que le backend Go — le trafic ne
/// quitte JAMAIS la VM).
async fn wg_mini_get(path: &str) -> Result<String, JobError> {
    let secret = std::env::var("WG_MINI_SECRET")
        .ok()
        .map(|v| v.trim().to_string())
        .filter(|v| !v.is_empty())
        .ok_or_else(|| {
            JobError::Permanent(
                "WG_MINI_SECRET absent de l'env du worker — ajoutez-le à /etc/mikcloud/worker.env \
                 (le MÊME secret que mikcloud.env)"
                    .into(),
            )
        })?;
    let base = std::env::var("WG_MINI_URL")
        .ok()
        .map(|v| v.trim().trim_end_matches('/').to_string())
        .filter(|v| !v.is_empty())
        .unwrap_or_else(|| WG_MINI_DEFAULT_URL.to_string());
    let (ts, sig) = hmac_headers(&secret, b"")?;
    let url = format!("{base}{path}");
    let output = tokio::process::Command::new("curl")
        .arg("-fsS")
        .arg("--max-time")
        .arg(WG_MINI_TIMEOUT_SECS.to_string())
        .arg("--connect-timeout")
        .arg("5")
        .arg("-H")
        .arg(&format!("X-WGMini-Timestamp: {ts}"))
        .arg("-H")
        .arg(&format!("X-WGMini-Signature: {sig}"))
        .arg(&url)
        .output()
        .await
        .map_err(|e| JobError::Retryable(format!("curl wg-mini : {e}")))?;
    if !output.status.success() {
        let stderr = String::from_utf8_lossy(&output.stderr).trim().to_string();
        let code = output.status.code().unwrap_or(-1);
        // curl -f : HTTP >= 400 → exit 22. Deux états PERMANENTS à message
        // exploitant : 401 (secret worker ≠ wg-mini) et 404 sur /v1/status
        // (wg-mini antérieur à v7) — jamais un rejeu fantôme.
        if code == 22 && stderr.contains("401") {
            return Err(JobError::Permanent(
                "wg-mini : signature refusée (401) — WG_MINI_SECRET du worker diffère de \
                 /etc/mikcloud/wg-mini.env : alignez les deux fichiers (mêmes 32+ caractères)"
                    .into(),
            ));
        }
        if code == 22 && path == "/v1/status" && stderr.contains("404") {
            return Err(JobError::Permanent(
                "wg-mini v6 détecté (route /v1/status absente) — lancez le workflow \
                 ops-wg-mini-install (v7 requis pour vpn.reconcile, hot upgrade ~1 s)"
                    .into(),
            ));
        }
        return Err(JobError::Retryable(format!(
            "wg-mini {path} : curl exit {code} : {stderr}"
        )));
    }
    Ok(String::from_utf8_lossy(&output.stdout).to_string())
}

/// WgMiniPeer — une ligne de wg-mini /v1/list (réconciliation D4, miroir du
/// backend Go wgMiniPeer) : « handshake » est un âge (« 42s », « jamais »),
/// « transfer » le cumul « rx/tx » en octets.
#[derive(Debug, Deserialize)]
struct WgMiniPeer {
    name: String,
    #[serde(default)]
    ip: String,
    #[serde(default)]
    handshake: String,
    #[serde(default)]
    transfer: String,
}

/// WgMiniStatus — /v1/status (v7) : endpoint servi dans les confs, nombre de
/// peers embarqués, empreinte SHA256 (12 hex) de la clé publique serveur.
#[derive(Debug, Deserialize)]
struct WgMiniStatus {
    #[serde(default)]
    endpoint: String,
    #[serde(default)]
    peers: i64,
    #[serde(default, rename = "serverPubFp")]
    server_pub_fp: String,
}

/// parse_transfer — « rx/tx » → (rx, tx) ; « — » ou illisible → (0, 0)
/// (les compteurs d'un peer sans trafic ne sont pas une erreur).
fn parse_transfer(s: &str) -> (i64, i64) {
    let mut it = s.trim().split('/');
    let rx = it.next().and_then(|v| v.trim().parse().ok()).unwrap_or(0);
    let tx = it.next().and_then(|v| v.trim().parse().ok()).unwrap_or(0);
    (rx, tx)
}

/// parse_handshake_age — « 42s » → 42 ; « jamais »/illisible → None.
fn parse_handshake_age(s: &str) -> Option<i64> {
    s.trim().strip_suffix('s')?.parse().ok()
}

/// kind_of — famille de peer par convention de nommage D4-a : « vpn-* » =
/// peer vendu / invité (le registre cloud fait la différence), tout le reste
/// = peer de GESTION (routeur).
fn kind_of(name: &str) -> &'static str {
    if name.starts_with("vpn-") {
        "vpn"
    } else {
        "router"
    }
}

/// run — un passage : status + list → UPSERT vpn_vm_state → résumé.
pub async fn run(_payload: &VpnReconcileV1) -> Result<String, JobError> {
    let dsn = std::env::var("DATABASE_URL")
        .map_err(|_| JobError::Permanent("DATABASE_URL absent de l'env du worker".into()))?;
    let client = crate::db::connect(&dsn)
        .await
        .map_err(|e| JobError::Retryable(format!("connexion base : {e:#}")))?;
    client
        .batch_execute(VPN_VM_STATE_DDL)
        .await
        .map_err(|e| JobError::Retryable(format!("DDL vpn_vm_state : {e}")))?;

    // 1. Status (v7) — l'endpoint servi dans les confs + l'empreinte serveur.
    let status_raw = wg_mini_get("/v1/status").await?;
    let status: WgMiniStatus = serde_json::from_str(&status_raw)
        .with_context(|| "wg-mini : réponse status illisible".to_string())
        .map_err(|e| JobError::Permanent(format!("{e:#}")))?;

    // 2. Liste des peers RÉELS du wg0 (la vérité VM, jamais la copie cloud).
    let list_raw = wg_mini_get("/v1/list").await?;
    let list_val: serde_json::Value = serde_json::from_str(&list_raw)
        .with_context(|| "wg-mini : réponse list illisible".to_string())
        .map_err(|e| JobError::Permanent(format!("{e:#}")))?;
    let peers: Vec<WgMiniPeer> =
        serde_json::from_value(list_val.get("peers").cloned().unwrap_or_default())
            .map_err(|e| JobError::Permanent(format!("wg-mini : peers illisibles : {e}")))?;

    // 3. PHOTO du passage : les peers disparus du wg0 sont RETIRÉS —
    //    l'observateur ne laisse jamais une trace fantôme d'un peer révoqué.
    client
        .execute("DELETE FROM vpn_vm_state", &[])
        .await
        .map_err(|e| JobError::Retryable(format!("purge vpn_vm_state : {e}")))?;
    let now_dt = chrono::Utc::now();
    let mut vpn_n = 0usize;
    let mut routers_n = 0usize;
    let mut handshakes_1h = 0i64;
    for p in &peers {
        let age = parse_handshake_age(&p.handshake);
        if let Some(a) = age {
            if a >= 0 && a <= 3600 {
                handshakes_1h += 1;
            }
        }
        let hs_at = age.map(|a| now_dt - chrono::Duration::seconds(a.clamp(0, 86_400 * 30)));
        let (rx, tx) = parse_transfer(&p.transfer);
        client
            .execute(
                "INSERT INTO vpn_vm_state (name, kind, ipv4, handshake_at, rx_bytes, tx_bytes, seen_at)
                 VALUES ($1, $2, $3, $4, $5, $6, now())
                 ON CONFLICT (name) DO UPDATE SET kind = $2, ipv4 = $3, handshake_at = $4,
                     rx_bytes = $5, tx_bytes = $6, seen_at = now()",
                &[&p.name, &kind_of(&p.name), &p.ip, &hs_at, &rx, &tx],
            )
            .await
            .map_err(|e| JobError::Retryable(format!("upsert vpn_vm_state({}) : {e}", p.name)))?;
        if kind_of(&p.name) == "vpn" {
            vpn_n += 1;
        } else {
            routers_n += 1;
        }
    }

    let ep = if status.endpoint.is_empty() {
        "?".to_string()
    } else {
        status.endpoint
    };
    Ok(format!(
        "peers={} (vpn={}, routers={}) handshakes1h={} endpoint={}",
        peers.len(),
        vpn_n,
        routers_n,
        handshakes_1h,
        ep
    ))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn transfer_parse_les_deux_compteurs() {
        assert_eq!(parse_transfer("123/456"), (123, 456));
        assert_eq!(parse_transfer("0/0"), (0, 0));
        assert_eq!(parse_transfer("—"), (0, 0));
        assert_eq!(parse_transfer(""), (0, 0));
        assert_eq!(parse_transfer("42"), (42, 0));
    }

    #[test]
    fn handshake_age_parse_les_secondes() {
        assert_eq!(parse_handshake_age("42s"), Some(42));
        assert_eq!(parse_handshake_age("jamais"), None);
        assert_eq!(parse_handshake_age(""), None);
        assert_eq!(parse_handshake_age("abc"), None);
    }

    #[test]
    fn kind_suit_la_convention_de_nommage() {
        assert_eq!(kind_of("vpn-a1b2c3d4e5f6"), "vpn");
        assert_eq!(kind_of("vpn-invite-x"), "vpn");
        assert_eq!(kind_of("r-marseille-01"), "router");
        assert_eq!(kind_of("router-baobab"), "router");
    }

    #[test]
    fn hmac_headers_verrouillent_le_format_go() {
        // La signature est HMAC-SHA256(secret, "<ts>.") — le schéma EXACT du
        // backend Go (wgmini.go wgMiniCall). Le recalcul ici verrouille la
        // forme : toute dérive Go↔Rust se verrait à la première exécution.
        let (ts, sig) = hmac_headers("secret-de-test", b"").expect("headers");
        assert!(!ts.is_empty());
        assert_eq!(sig.len(), 64, "hex SHA256");
        let mut mac = Hmac::<Sha256>::new_from_slice(b"secret-de-test").unwrap();
        mac.update(format!("{ts}.").as_bytes());
        assert_eq!(sig, hex::encode(mac.finalize().into_bytes()));
    }

    #[test]
    fn hmac_headers_couvrent_le_corps() {
        let (_ts, sig_empty) = hmac_headers("s", b"").unwrap();
        let (_ts, sig_body) = hmac_headers("s", b"x").unwrap();
        assert_ne!(sig_empty, sig_body, "le corps fait partie de la signature");
    }
}
