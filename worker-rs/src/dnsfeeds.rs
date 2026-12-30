//! Capacité `dns.feeds` v1 (N°368) — rafraîchissement des listes du bouclier
//! DNS dans le WORKER : l'export URLhaus (83 Mo) et les alternates StevenBlack
//! quittent le processus API (qui sert DoH/DoT/UDP53) pour un processus isolé
//! sur une VM de 1 Go.
//!
//! DÉROULEMENT (par genre, miroir des balayages Go N°343/359/366) :
//!   1. TÉLÉCHARGER chaque flux public (curl système, 600 s, UA honnête) —
//!      pour le genre `threats`, l'export authentifié URLhaus est PRÉPENDU
//!      depuis l'ENV du worker (URLHAUS_AUTH_KEY / URLHAUS_EXPORT_URL) : la
//!      clé ne traverse JAMAIS la file (clause références-seulement N°358) ;
//!   2. AGRÉGER les hôtes (parseurs portés de dnsshield : format « hosts »
//!      pour les catégories, format « une URL/hôte par ligne » pour les
//!      menaces — les lignes CSV d'URLhaus résolvent par la première URL) ;
//!   3. SOUSTRAIRE la base (publicité/traceurs) des catégories ;
//!   4. UNION avec la ligne précédente en cas d'échec PARTIEL (la couverture
//!      ne régresse jamais — doctrine N°343 inchangée) ; tous les flux d'un
//!      genre en échec → la ligne précédente reste servie TELLE QUELLE ;
//!   5. ÉCRIRE `dns_feed_state` (UPSERT idempotent) — le backend Go relit et
//!      publie les agrégats atomiquement (la mémoire du résolveur vit en Go).
//!
//! Aucun secret ne traverse la file ; aucune écriture de fichier : le livrable
//! est l'état EN BASE, `result_ref` en est le résumé lisible.

use crate::contract::DnsFeedsV1;
use crate::registry::JobError;
use std::collections::HashSet;
use tokio_postgres::Client;

/// Genres connus (contrat partagé avec backend/internal/dnsshield).
const KIND_THREATS: &str = "threats";
const KIND_ADULT: &str = "adult";
const KIND_GAMBLING: &str = "gambling";

/// Identité honnête exigée par les éditeurs de flux (abuse.ch demande un UA
/// distinguable — jamais un UA de navigateur maquillé).
const FEED_USER_AGENT: &str =
    "403shield-worker/1.0 (+https://403shield.ftci.fr; contact: freelancetechnologies.ci@gmail.com)";

/// Bornes d'un téléchargement (miroir Go N°366 : l'export URLhaus pèse ~83 Mo).
const FETCH_TIMEOUT_SECS: u64 = 600;
const MAX_FEED_BYTES: u64 = 128 << 20;

/// DDL idempotent — aligné mot pour mot sur backend/internal/store/pg_schema.go
/// (N°368). Le worker peut démarrer AVANT le backend Go.
const DNS_FEED_STATE_DDL: &str = "
CREATE TABLE IF NOT EXISTS dns_feed_state (
    kind         TEXT PRIMARY KEY,
    domains      TEXT NOT NULL DEFAULT '',
    domain_count INTEGER NOT NULL DEFAULT 0,
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
";

/// run — rafraîchit les genres demandés, écrit `dns_feed_state`, renvoie le
/// résumé. Retryable si la base est injoignable ou si AUCUN genre n'a obtenu
/// le moindre flux (réseau mort) ; Permanent pour un contrat invalide.
pub async fn run(payload: &DnsFeedsV1) -> Result<String, JobError> {
    let dsn = std::env::var("DATABASE_URL")
        .map_err(|_| JobError::Permanent("DATABASE_URL absent de l'env du worker".into()))?;
    let client = crate::db::connect(&dsn)
        .await
        .map_err(|e| JobError::Retryable(format!("connexion base : {e:#}")))?;
    client
        .batch_execute(DNS_FEED_STATE_DDL)
        .await
        .map_err(|e| JobError::Retryable(format!("DDL dns_feed_state : {e}")))?;

    let mut summary: Vec<String> = Vec::new();
    let mut kinds_served = 0usize;
    let mut kinds_kept = 0usize;

    for kind in &payload.kinds {
        match refresh_kind(&client, kind).await {
            Ok(Refreshed { published, fetched, kept_previous, failed_feeds }) => {
                if kept_previous {
                    kinds_kept += 1;
                    summary.push(format!(
                        "{}: reporté (précédent servi, {} flux en échec)",
                        kind.kind, failed_feeds
                    ));
                } else {
                    kinds_served += 1;
                    summary.push(format!(
                        "{}={} ({}, {} flux en échec)",
                        kind.kind, published, fetched, failed_feeds
                    ));
                }
            }
            Err(JobError::Permanent(msg)) => return Err(JobError::Permanent(msg)),
            Err(JobError::Retryable(msg)) => summary.push(format!("{}: échec ({})", kind.kind, msg)),
        }
    }
    if kinds_served == 0 && kinds_kept == 0 {
        // Aucun genre n'a obtenu le moindre flux ET aucune ligne précédente
        // n'a pu être relue : rien n'a été écrit — rejeu au backoff.
        return Err(JobError::Retryable("aucun genre rafraîchi (réseau/base KO)".into()));
    }
    Ok(summary.join("; "))
}

/// Résultat du rafraîchissement d'un genre.
struct Refreshed {
    /// Nombre de domaines de la ligne publiée.
    published: i64,
    /// Combien de domaines viennent des flux FRAIS de ce passage.
    fetched: i64,
    /// Vrai = aucun flux n'a réussi : la ligne précédente reste servie telle
    /// quelle (fail-open total du genre).
    kept_previous: bool,
    /// Nombre de flux en échec (pour le résumé).
    failed_feeds: usize,
}

/// refresh_kind — un genre : télécharge, agrège, soustrait la base, unie
/// avec l'état précédent en cas d'échec partiel, UPSERT.
async fn refresh_kind(
    client: &Client,
    kind: &crate::contract::DnsFeedKindV1,
) -> Result<Refreshed, JobError> {
    let kind_name = kind.kind.as_str();
    if kind_name != KIND_THREATS && kind_name != KIND_ADULT && kind_name != KIND_GAMBLING {
        return Err(JobError::Permanent(format!("genre inconnu : {kind_name}")));
    }

    // 1. Flux du genre : publics (payload) + export URLhaus authentifié pour
    //    `threats` (clé de l'ENV du worker — jamais dans la file).
    let mut urls: Vec<String> = Vec::new();
    if kind_name == KIND_THREATS {
        if let Some(export) = urlhaus_export_url() {
            urls.push(export);
        }
    }
    urls.extend(kind.urls.iter().cloned());
    if urls.is_empty() {
        return Err(JobError::Permanent(format!("genre {kind_name} : aucun flux")));
    }

    // 2. Téléchargement + agrégation (échec compté, jamais fatal au genre).
    let mut failed = 0usize;
    let mut merged: Vec<String> = Vec::new();
    let mut seen: HashSet<String> = HashSet::new();
    for u in &urls {
        match fetch_feed(u).await {
            Ok(bytes) => {
                let hosts = if kind_name == KIND_THREATS {
                    threat_hosts(&bytes)
                } else {
                    hosts_file_hosts(&bytes)
                };
                for h in hosts {
                    if seen.insert(h.clone()) {
                        merged.push(h);
                    }
                }
            }
            Err(msg) => {
                failed += 1;
                eprintln!("[worker] dns.feeds : flux {} injoignable : {}", feed_label(u), msg);
            }
        }
    }
    if failed == urls.len() {
        // Fail-open total du genre : la ligne précédente reste servie.
        return Ok(Refreshed {
            published: previous_count(client, kind_name).await,
            fetched: 0,
            kept_previous: true,
            failed_feeds: failed,
        });
    }

    // 3. Soustraction de la base (publicité/traceurs) —/categories uniquement.
    if !kind.base.is_empty() && kind_name != KIND_THREATS {
        let mut base_set: HashSet<String> = HashSet::new();
        for b in &kind.base {
            if let Ok(bytes) = fetch_feed(b).await {
                base_set.extend(hosts_file_hosts(&bytes));
            }
        }
        if !base_set.is_empty() {
            merged.retain(|h| !base_set.contains(h));
        }
    }

    // 4. Union avec la ligne précédente en cas d'échec PARTIEL (la couverture
    //    ne régresse jamais — miroir exact de RunDnsThreatsSweep N°343/366).
    if failed > 0 {
        if let Ok(Some(previous)) = previous_domains(client, kind_name).await {
            for h in previous {
                if seen.insert(h.clone()) {
                    merged.push(h);
                }
            }
        }
    }

    // 5. UPSERT de l'état (le backend Go relit et publie). NOTE typage :
    // domain_count est INTEGER (int4) — un paramètre Rust i64 serait envoyé
    // en int8 et REJETÉ par PostgreSQL (correspondance stricte tokio-
    // postgres) : on caste en i32 côté Rust, et on relit int4 → i32.
    let domains = merged.join("\n");
    let count: i32 = merged.len() as i32;
    let row = client
        .query_one(
            "INSERT INTO dns_feed_state (kind, domains, domain_count, updated_at)
             VALUES ($1, $2, $3, now())
             ON CONFLICT (kind) DO UPDATE
             SET domains = EXCLUDED.domains,
                 domain_count = EXCLUDED.domain_count,
                 updated_at = now()
             RETURNING domain_count",
            &[&kind_name, &domains, &count],
        )
        .await
        .map_err(|e| JobError::Retryable(format!("UPSERT dns_feed_state : {e}")))?;
    let fetched = merged.len() as i64;
    Ok(Refreshed {
        published: i64::from(row.get::<_, i32>(0)),
        fetched,
        kept_previous: false,
        failed_feeds: failed,
    })
}

/// urlhaus_export_url — l'export authentifié depuis l'env du worker :
/// URLHAUS_EXPORT_URL tel quel si posé, sinon
/// https://urlhaus-api.abuse.ch/v2/files/exports/<clé>/recent.csv.
/// Aucune (clé absente) = le genre vit des flux publics du payload.
fn urlhaus_export_url() -> Option<String> {
    if let Ok(custom) = std::env::var("URLHAUS_EXPORT_URL") {
        let custom = custom.trim().to_string();
        if !custom.is_empty() {
            return Some(custom);
        }
    }
    let key = std::env::var("URLHAUS_AUTH_KEY").ok()?.trim().to_string();
    if key.is_empty() {
        return None;
    }
    Some(format!("https://urlhaus-api.abuse.ch/v2/files/exports/{key}/recent.csv"))
}

/// feed_label — une URL journalisable : la clé URLhaus y est remplacée par
/// « *** » (jamais un secret dans un journal).
fn feed_label(u: &str) -> String {
    if let Ok(key) = std::env::var("URLHAUS_AUTH_KEY") {
        let key = key.trim();
        if !key.is_empty() && u.contains(&key) {
            return u.replace(&key, "***");
        }
    }
    u.to_string()
}

/// fetch_feed — UNE requête : curl système (TLS de la machine, pas de
/// dépendance HTTP dans le worker), timeout 600 s, sortie sur fichier temporaire
/// (un corps de 83 Mo ne transite pas par un pipe), taille bornée.
async fn fetch_feed(url: &str) -> Result<Vec<u8>, String> {
    let tmp = std::env::temp_dir().join(format!(
        "403shield-feed-{}",
        uuid::Uuid::new_v4().simple()
    ));
    let output = tokio::process::Command::new("curl")
        .arg("-fsSL")
        .arg("--max-time")
        .arg(FETCH_TIMEOUT_SECS.to_string())
        .arg("--connect-timeout")
        .arg("20")
        .arg("--user-agent")
        .arg(FEED_USER_AGENT)
        .arg("--output")
        .arg(&tmp)
        .arg(url)
        .output()
        .await
        .map_err(|e| format!("curl : {e}"))?;
    if !output.status.success() {
        let _ = std::fs::remove_file(&tmp);
        return Err(format!(
            "curl exit {} : {}",
            output.status.code().unwrap_or(-1),
            String::from_utf8_lossy(&output.stderr).trim()
        ));
    }
    let meta = std::fs::metadata(&tmp).map_err(|e| format!("stat : {e}"))?;
    if meta.len() > MAX_FEED_BYTES {
        let _ = std::fs::remove_file(&tmp);
        return Err(format!("flux trop gros ({} octets)", meta.len()));
    }
    let bytes = std::fs::read(&tmp).map_err(|e| format!("lecture : {e}"))?;
    let _ = std::fs::remove_file(&tmp);
    Ok(bytes)
}

// ── Parseurs (portés de dnsshield/threats.go + categories.go) ────────────────

/// threat_hosts — un hôte par LIGNE (format URLhaus/OpenPhish ; les lignes
/// CSV d'URLhaus résolvent par leur première URL). Miroir de ParseThreatFeed.
fn threat_hosts(bytes: &[u8]) -> Vec<String> {
    let mut out = Vec::new();
    let mut seen: HashSet<String> = HashSet::new();
    for line in String::from_utf8_lossy(bytes).lines() {
        let line = line.trim();
        if line.is_empty() || line.starts_with('#') {
            continue;
        }
        if let Some(host) = threat_host_of(line) {
            if seen.insert(host.clone()) {
                out.push(host);
            }
        }
    }
    out
}

/// threat_host_of — l'hôte d'une ligne de flux : accepte une URL complète ou
/// un hôte nu ; schéma retiré, chemin/userinfo/port retirés, IP ignorées.
/// Miroir de threatHostOf (Go).
fn threat_host_of(line: &str) -> Option<String> {
    let mut s = line.trim().to_lowercase();
    if let Some(i) = s.find("://") {
        s = s[i + 3..].to_string();
    }
    if let Some(i) = s.find(|c| c == '/' || c == '?' || c == '#') {
        s = s[..i].to_string();
    }
    if let Some(i) = s.rfind('@') {
        s = s[i + 1..].to_string();
    }
    if let Some(i) = s.rfind(':') {
        // Un port éventuel (le cas IPv6 entre crochets tombe sous la garde
        // « looks like ip » ci-dessous).
        s = s[..i].to_string();
    }
    let host = s.trim_end_matches('.').to_string();
    if valid_domain(&host) && !looks_like_ip(&host) {
        Some(host)
    } else {
        None
    }
}

/// hosts_file_hosts — format « hosts » : `0.0.0.0 a.com b.com`, commentaires
/// « # », plusieurs cibles par ligne ; l'adresse de gauche est une IP ignorée.
/// Les noms à un SEUL label (« localhost ») sont du bruit : écartés. Miroir
/// de ParseHostsFeed (Go, N°359).
fn hosts_file_hosts(bytes: &[u8]) -> Vec<String> {
    let mut out = Vec::new();
    let mut seen: HashSet<String> = HashSet::new();
    for raw_line in String::from_utf8_lossy(bytes).lines() {
        let line = match raw_line.find('#') {
            Some(i) => &raw_line[..i],
            None => raw_line,
        };
        let fields: Vec<&str> = line.split_whitespace().collect();
        if fields.is_empty() {
            continue;
        }
        for (i, f) in fields.iter().enumerate() {
            if i == 0 && looks_like_ip(f) {
                continue; // l'adresse hosts, jamais un nom
            }
            let d = f.trim().trim_end_matches('.').to_lowercase();
            if valid_domain(&d) && seen.insert(d.clone()) {
                out.push(d);
            }
        }
    }
    out
}

/// valid_domain — miroir de validThreatDomain (Go) : minuscules a-z 0-9 . -,
/// au moins un point, ≤ 253, ni point de tête/queue ni « .. ».
fn valid_domain(d: &str) -> bool {
    if d.is_empty() || d.len() > 253 || !d.contains('.') {
        return false;
    }
    if d.starts_with('.') || d.ends_with('.') || d.contains("..") {
        return false;
    }
    d.bytes().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == b'.' || c == b'-')
}

/// looks_like_ip — « 0.0.0.0 », « ::1 », « 127.0.0.1 » (miroir de Go).
fn looks_like_ip(s: &str) -> bool {
    if s.contains(':') {
        return true;
    }
    if s.matches('.').count() != 3 {
        return false;
    }
    s.bytes().all(|c| c.is_ascii_digit() || c == b'.')
}

/// previous_domains — la ligne précédente d'un genre (pour l'UNION).
async fn previous_domains(client: &Client, kind: &str) -> Result<Option<Vec<String>>, String> {
    let row = client
        .query_opt("SELECT domains FROM dns_feed_state WHERE kind = $1", &[&kind])
        .await
        .map_err(|e| e.to_string())?;
    Ok(row.map(|r| {
        let domains: String = r.get(0);
        domains
            .split('\n')
            .filter(|l| !l.trim().is_empty())
            .map(|l| l.trim().to_string())
            .collect()
    }))
}

/// previous_count — le domain_count actuel d'un genre (0 si absent).
async fn previous_count(client: &Client, kind: &str) -> i64 {
    match client
        .query_opt("SELECT domain_count FROM dns_feed_state WHERE kind = $1", &[&kind])
        .await
    {
        Ok(Some(row)) => i64::from(row.get::<_, i32>(0)), // int4 (cf. NOTE typage)
        _ => 0,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn threat_hosts_porte_urlhaus_csv_et_openphish() {
        // Ligne CSV URLhaus : la PREMIÈRE URL domine (miroir Go).
        let csv = b"123,2026-12-30 10:00,https://malware.example/ Payload,online,malware\n\
                   https://phish.example/login?u=x#frag\n\
                   http://other.example:8080/a\n\
                   # commentaire\n\n";
        let got = threat_hosts(csv);
        assert_eq!(got, vec!["malware.example", "phish.example", "other.example"]);
    }

    #[test]
    fn hosts_file_hostsa_base_et_multi_cibles() {
        let hosts = b"# base\n0.0.0.0 ads.example\n127.0.0.1 tracker.example a.example.org\n::1 localhost6\nlocalhost\nbad..domain\n0.0.0.0 ads.example\n";
        let got = hosts_file_hosts(hosts);
        assert_eq!(got, vec!["ads.example", "tracker.example", "a.example.org"]);
        // « localhost » (un seul label) et « bad..domain » écartés ; l'adresse
        // « localhost6 » — premier champ IPv6 — ignorée comme IP.
    }

    #[test]
    fn threat_host_of_variante_confusables_et_ip() {
        assert_eq!(threat_host_of("0rangemoney.com").as_deref(), Some("0rangemoney.com"));
        assert_eq!(threat_host_of("user:pass@ecobank2.com:443/x").as_deref(), Some("ecobank2.com"));
        assert_eq!(threat_host_of("http://1.2.3.4/x"), None, "IP ignorée");
        assert_eq!(threat_host_of("sans-point"), None, "un seul label");
    }

    #[test]
    fn urlhaus_export_url_depuis_env() {
        std::env::set_var("URLHAUS_AUTH_KEY", "cle-test");
        std::env::remove_var("URLHAUS_EXPORT_URL");
        assert_eq!(
            urlhaus_export_url().as_deref(),
            Some("https://urlhaus-api.abuse.ch/v2/files/exports/cle-test/recent.csv")
        );
        std::env::set_var("URLHAUS_EXPORT_URL", "https://export.example/perso.csv");
        assert_eq!(urlhaus_export_url().as_deref(), Some("https://export.example/perso.csv"));
        // La clé ne paraît jamais dans un journal.
        assert!(feed_label("https://urlhaus-api.abuse.ch/v2/files/exports/cle-test/recent.csv")
            .contains("***"));
        std::env::remove_var("URLHAUS_AUTH_KEY");
        std::env::remove_var("URLHAUS_EXPORT_URL");
        assert_eq!(urlhaus_export_url(), None);
    }
}
