//! Capacité `backup.export` v1 (N°358) — sauvegarde chiffrée de TOUTES les
//! tables du schéma public, format strictement compatible mikbackup v1
//! (backend/cmd/mikbackup) : le fichier produit se restaure et se vérifie
//! avec les outils Go existants (`restore-check`, `compare`).
//!
//! Différence mémoire avec le chemin Go historique : les lignes sont
//! accumulées par table, le JSON est sérialisé UNE fois dans un unique
//! buffer, chiffré EN PLACE (AES-256-GCM réserve le tag dans le même
//! buffer), puis le base64 est STREAMÉ vers le disque — plus jamais les
//! 4 copies simultanées de l'ancien export (rows + marshal + seal + b64).

use crate::contract::BackupExportV1;
use crate::registry::JobError;
use aes_gcm::aead::{AeadInPlace, KeyInit};
use aes_gcm::{Aes256Gcm, Key, Nonce};
use anyhow::{Context as _, Result};
use base64::engine::Engine as _;
use base64::write::EncoderWriter as Base64Writer;
use rand::RngCore;
use serde::Serialize;
use std::collections::BTreeMap;
use std::io::Write;
use tokio_postgres::Client;

/// En-tête du fichier (version du format) — identique au magic Go.
const MAGIC: &str = "MIKCLOUD-BACKUP-v1";

/// backup_file — structure logique du fichier (avant chiffrement).
/// Ordre des champs et noms alignés sur les tags JSON Go.
#[derive(Serialize)]
struct BackupFile {
    version: i32,
    generated_at: String,
    tables: BTreeMap<String, BackupTable>,
}

/// backup_table — lignes JSON textuelles d'une table (row_to_json).
#[derive(Serialize)]
struct BackupTable {
    rows: Vec<String>,
}

/// run — export complet : liste les tables, déverse chaque table en
/// row_to_json, sérialise, chiffre (clé = env BACKUP_KEY, hex 64) et
/// écrit `{output_dir}/{prefix}-{stamp}.enc`. Renvoie le chemin produit.
pub async fn run(payload: &BackupExportV1) -> Result<String, JobError> {
    let key_hex = std::env::var("BACKUP_KEY")
        .map_err(|_| JobError::Permanent("BACKUP_KEY absent de l'env du worker".into()))?;
    let key = parse_key(&key_hex)?;

    let dsn = std::env::var("DATABASE_URL")
        .map_err(|_| JobError::Permanent("DATABASE_URL absent de l'env du worker".into()))?;
    let client = crate::db::connect(&dsn)
        .await
        .map_err(|e| JobError::Retryable(format!("connexion base : {e:#}")))?;

    // Liste des tables (même requête que le chemin Go).
    let rows = client
        .query(
            "SELECT table_name FROM information_schema.tables
             WHERE table_schema='public' AND table_type='BASE TABLE' ORDER BY table_name",
            &[],
        )
        .await
        .map_err(|e| JobError::Retryable(format!("liste des tables : {e}")))?;
    let mut tables: Vec<String> = Vec::with_capacity(rows.len());
    for r in &rows {
        tables.push(r.get(0));
    }

    let mut file = BackupFile {
        version: 1,
        generated_at: chrono::Utc::now().to_rfc3339_opts(chrono::SecondsFormat::Secs, true),
        tables: BTreeMap::new(),
    };
    for t in &tables {
        if t.starts_with("s4check_") {
            continue; // restes de test : hors sauvegarde (parité Go)
        }
        let rows = client
            .query(
                &format!("SELECT coalesce(row_to_json(x)::text, 'null') FROM public.{} x", quote_ident(t)),
                &[],
            )
            .await
            .map_err(|e| JobError::Retryable(format!("lecture {t} : {e}")))?;
        let mut bt = BackupTable { rows: Vec::with_capacity(rows.len()) };
        for r in &rows {
            let line: String = r.get(0);
            bt.rows.push(line);
        }
        file.tables.insert(t.clone(), bt);
    }
    drop(client);

    let plain = serde_json::to_vec(&file).map_err(|e| JobError::Permanent(format!("sérialisation JSON : {e}")))?;
    drop(file);
    let blob = encrypt(&key, plain)?;

    let stamp = chrono::Utc::now().format("%Y%m%dT%H%M%SZ");
    let path = format!("{}/{}-{}.enc", payload.output_dir.trim_end_matches('/'), payload.prefix, stamp);
    write_encrypted_file(&path, &blob)?;

    println!("[backup] {} tables → {} ({} octets chiffrés)", tables.len(), path, blob.len());
    Ok(path)
}

/// parse_key — clé hex 64 = 32 octets (AES-256), parité stricte avec Go.
fn parse_key(hex_key: &str) -> Result<Key<Aes256Gcm>, JobError> {
    let raw = hex::decode(hex_key.trim())
        .map_err(|_| JobError::Permanent("clé BACKUP_KEY invalide : attendu 64 caractères hex".into()))?;
    if raw.len() != 32 {
        return Err(JobError::Permanent(format!(
            "clé BACKUP_KEY invalide : 32 octets attendus, obtenu {}",
            raw.len()
        )));
    }
    Ok(*Key::<Aes256Gcm>::from_slice(&raw))
}

/// encrypt — nonce aléatoire 12 octets || ciphertext+tag (format mikbackup).
fn encrypt(key: &Key<Aes256Gcm>, mut plain: Vec<u8>) -> Result<Vec<u8>, JobError> {
    let cipher = Aes256Gcm::new(key);
    let mut nonce_bytes = [0u8; 12];
    rand::thread_rng().fill_bytes(&mut nonce_bytes);
    let nonce = Nonce::from_slice(&nonce_bytes);
    // Chiffrement EN PLACE : le buffer garde le texte + reçoit le tag —
    // une seule copie mémoire en plus des lignes.
    cipher
        .encrypt_in_place(nonce, b"", &mut plain)
        .map_err(|_| JobError::Permanent("chiffrement AES-GCM impossible".into()))?;
    let mut blob = Vec::with_capacity(12 + plain.len());
    blob.extend_from_slice(&nonce_bytes);
    blob.extend_from_slice(&plain);
    Ok(blob)
}

/// write_encrypted_file — magic + base64(nonce||ct), base64 STREAMÉ vers
/// le disque (jamais de 3e copie intégrale en RAM).
fn write_encrypted_file(path: &str, blob: &[u8]) -> Result<(), JobError> {
    let f = std::fs::File::create(path)
        .with_context(|| format!("création de {path}"))
        .map_err(|e| JobError::Permanent(format!("écriture sauvegarde : {e:#}")))?;
    let mut w = std::io::BufWriter::new(f);
    writeln!(w, "{MAGIC}").map_err(|e| JobError::Permanent(format!("écriture en-tête : {e}")))?;
    {
        let mut b64 = Base64Writer::new(&mut w, &base64::engine::general_purpose::STANDARD);
        b64.write_all(blob)
            .map_err(|e| JobError::Permanent(format!("encodage base64 : {e}")))?;
        b64.finish()
            .map_err(|e| JobError::Permanent(format!("fin base64 : {e}")))?;
    }
    writeln!(w).map_err(|e| JobError::Permanent(format!("fin de fichier : {e}")))?;
    w.flush().map_err(|e| JobError::Permanent(format!("flush : {e}")))?;
    Ok(())
}

/// quote_ident — double les guillemets (identifiants PG sûrs).
fn quote_ident(s: &str) -> String {
    format!("\"{}\"", s.replace('"', "\"\""))
}

/// decrypt_for_tests — déchiffre un fichier mikbackup (vecteur de test
/// inter-langages : un fichier produit par le Go doit se lire ici).
#[cfg(test)]
pub(crate) fn decrypt_file(path: &str, hex_key: &str) -> Result<BackupFileForTest> {
    let key = parse_key(hex_key)?;
    let raw = std::fs::read_to_string(path).with_context(|| format!("lecture {path}"))?;
    let mut lines = raw.splitn(2, '\n');
    let magic = lines.next().unwrap_or("");
    if magic != MAGIC {
        anyhow::bail!("format inconnu : {magic}");
    }
    let b64 = lines.next().unwrap_or("").trim();
    let blob = base64::engine::general_purpose::STANDARD
        .decode(b64)
        .map_err(|e| anyhow::anyhow!("base64 invalide : {e}"))?;
    if blob.len() < 12 {
        anyhow::bail!("fichier tronqué");
    }
    let cipher = Aes256Gcm::new(&key);
    let (nonce_bytes, ct) = blob.split_at(12);
    let mut buf = ct.to_vec();
    cipher
        .decrypt_in_place(Nonce::from_slice(nonce_bytes), b"", &mut buf)
        .map_err(|_| anyhow::anyhow!("déchiffrement impossible (clé erronée ou fichier altéré)"))?;
    Ok(BackupFileForTest { plain: buf })
}

/// BackupFileForTest — contour de test : JSON clair déchiffré.
#[cfg(test)]
pub(crate) struct BackupFileForTest {
    pub plain: Vec<u8>,
}

#[cfg(test)]
mod tests {
    use super::*;

    const TEST_KEY: &str = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f";

    #[test]
    fn encrypt_puis_decrypt_roundtrip() {
        let key = parse_key(TEST_KEY).expect("clé");
        let plain = b"{\"version\":1,\"tables\":{}}".to_vec();
        let blob = encrypt(&key, plain.clone()).expect("chiffrement");
        assert_eq!(blob.len(), 12 + plain.len() + 16); // nonce + clair + tag GCM
        // Déchiffrement manuel mirage du lecteur Go.
        let cipher = Aes256Gcm::new(&key);
        let (nonce, ct) = blob.split_at(12);
        let mut buf = ct.to_vec();
        cipher
            .decrypt_in_place(Nonce::from_slice(nonce), b"", &mut buf)
            .expect("déchiffrement");
        assert_eq!(buf, plain);
    }

    #[test]
    fn cle_invalide_est_permanente() {
        assert!(matches!(parse_key("zz"), Err(JobError::Permanent(_))));
        assert!(matches!(parse_key("abcd"), Err(JobError::Permanent(_)))); // trop courte
    }

    #[test]
    fn fichier_go_se_lit_cote_rust() {
        // Vecteur inter-langages : fixture produite par le Go
        // (backend/cmd/mikbackup writeEncrypted, clé de test).
        let f = decrypt_file("tests/fixtures/go-backup.enc", TEST_KEY).expect("lecture");
        let v: serde_json::Value = serde_json::from_slice(&f.plain).expect("json");
        assert_eq!(v["version"], 1);
        assert!(v["tables"]["admin_users"]["rows"].is_array());
    }

    /// E2E sur vraie base (TEST_DATABASE_URL) : export complet → déchiffrement
    /// → les tables attendues sont dans l'archive (format mikbackup v1).
    #[tokio::test]
    async fn export_complet_sur_base_reelle() {
        let Ok(dsn) = std::env::var("TEST_DATABASE_URL") else { return };
        let dir = tempfile::tempdir().expect("tempdir");
        std::env::set_var("DATABASE_URL", &dsn);
        std::env::set_var("BACKUP_KEY", TEST_KEY);
        let payload = BackupExportV1 {
            version: 1,
            output_dir: dir.path().to_string_lossy().to_string(),
            prefix: "test-backup".into(),
        };
        let path = run(&payload).await.expect("export");
        assert!(path.ends_with(".enc"), "{path}");
        let dec = decrypt_file(&path, TEST_KEY).expect("déchiffrement de l'archive Rust");
        let v: serde_json::Value = serde_json::from_slice(&dec.plain).expect("json");
        assert_eq!(v["version"], 1);
        // La table jobs (créée par ensure_schema au connect) doit figurer
        // dans la sauvegarde — parité avec le chemin Go.
        assert!(
            v["tables"]["jobs"]["rows"].is_array(),
            "jobs absente : {}",
            v["tables"].as_object().map(|o| o.keys().cloned().collect::<Vec<_>>().join(",")).unwrap_or_default()
        );
        std::env::remove_var("BACKUP_KEY");
    }
}
