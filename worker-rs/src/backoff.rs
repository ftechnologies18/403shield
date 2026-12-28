//! Recul progressif des rejeux (N°358).
//!
//! Un job réessayable repart en `pending` avec `not_before = now + backoff`
//! (base 30 s, double à chaque essai, plafond 15 min) — un worker en panne
//! ne re-saçade pas la base, et un job poison cesse d'occuper le cycle
//! une fois `max_attempts` atteint (`failed` définitif).

use std::time::Duration;

/// backoff_for_attempt — recul avant le rejeu de l'essai `attempt`
/// (1 = premier échec). Base 30 s, ×2 par essai, plafond 15 min.
pub fn backoff_for_attempt(attempt: u32) -> Duration {
    let base = Duration::from_secs(30);
    let max = Duration::from_secs(15 * 60);
    if attempt == 0 {
        return base;
    }
    // Saturating : au-delà de ~11 essais, on cale au plafond sans overflow.
    let factor = 1u64.checked_shl(attempt.saturating_sub(1).min(16)).unwrap_or(u64::MAX);
    base.saturating_mul(factor as u32).min(max)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn premier_echec_attend_30_s() {
        assert_eq!(backoff_for_attempt(1), Duration::from_secs(30));
    }

    #[test]
    fn le_recul_double_a_chaque_essai() {
        assert_eq!(backoff_for_attempt(2), Duration::from_secs(60));
        assert_eq!(backoff_for_attempt(3), Duration::from_secs(120));
        assert_eq!(backoff_for_attempt(4), Duration::from_secs(240));
    }

    #[test]
    fn le_recul_est_plafonne_a_15_min() {
        assert_eq!(backoff_for_attempt(10), Duration::from_secs(15 * 60));
        assert_eq!(backoff_for_attempt(40), Duration::from_secs(15 * 60));
    }

    #[test]
    fn attempt_zero_ne_deborde_jamais() {
        assert_eq!(backoff_for_attempt(0), Duration::from_secs(30));
    }
}
