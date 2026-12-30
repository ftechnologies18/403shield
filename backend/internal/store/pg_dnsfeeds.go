// pg_dnsfeeds.go — N°368 — état des listes du bouclier DNS écrites par le
// worker Rust (capacité `dns.feeds`) : la table `dns_feed_state` est le seul
// canal de retour du worker vers le backend (miroir de la file `jobs` — le
// backend relit la table et publie les agrégats EN MÉMOIRE par substitution
// atomique ; la mémoire du résolveur ne vit JAMAIS dans le worker).
//
// Lignes écrites par worker-rs/src/dnsfeeds.rs (UPSERT idempotent) ; lues par
// le planificateur Go (internal/worker/dnsfeeds_scheduler.go) au boot et à
// chaque confirmation d'un job terminé. Format `domains` : un domaine par
// ligne (léger — l'agrégat le plus gros fait ~76 000 noms ≈ 1 Mo).
package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// DnsFeedState — l'état publié d'un genre de listes.
type DnsFeedState struct {
	// Kind — threats | adult | gambling (contrat partagé avec worker-rs).
	Kind string
	// Domains — domaines newline-joined (peut être vide si jamais publié).
	Domains string
	// DomainCount — nombre de domaines (miroir de la colonne).
	DomainCount int
	// UpdatedAt — date d'écriture par le worker.
	UpdatedAt time.Time
}

// ListDnsFeedState — toutes les lignes de l'état des listes (lecture unique
// du planificateur ; tri par genre pour un journal déterministe).
func (p *PG) ListDnsFeedState(ctx context.Context) ([]DnsFeedState, error) {
	rows, err := p.db.QueryContext(ctx, `
	        SELECT kind, domains, domain_count, updated_at
	        FROM dns_feed_state ORDER BY kind`)
	if err != nil {
		return nil, fmt.Errorf("dns_feed_state : lecture : %w", err)
	}
	defer rows.Close()
	out := []DnsFeedState{}
	for rows.Next() {
		var s DnsFeedState
		if err := rows.Scan(&s.Kind, &s.Domains, &s.DomainCount, &s.UpdatedAt); err != nil {
			return nil, fmt.Errorf("dns_feed_state : scan : %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListDnsFeedState — façade Store (mode JSON → tranche vide, jamais une
// erreur bloquante : le planificateur publie simplement rien — c'est le
// repli des balayages Go internes qui couvre ce mode).
func (s *Store) ListDnsFeedState(ctx context.Context) ([]DnsFeedState, error) {
	if s.pg == nil {
		return nil, nil
	}
	return s.pg.ListDnsFeedState(ctx)
}

// DnsFeedDomainsOf — tranche des domaines d'une ligne (nil si vide).
func DnsFeedDomainsOf(s DnsFeedState) []string {
	if strings.TrimSpace(s.Domains) == "" {
		return nil
	}
	out := []string{}
	for _, l := range strings.Split(s.Domains, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}
