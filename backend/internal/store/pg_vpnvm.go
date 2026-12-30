// pg_vpnvm.go — N°370 — état OBSERVÉ du tunnel WireGuard, écrit par le
// worker Rust (capacité `vpn.reconcile`) : la table `vpn_vm_state` est le
// canal de retour du worker vers le backend (miroir de dns_feed_state N°368
// — le backend relit la table pour les statistiques publiques et la
// détection de dérive ; il ne fait JAMAIS confiance à une copie cloud pour
// dire ce qui vit réellement sur le wg0).
//
// Lignes écrites par worker-rs/src/vpnreconcile.rs (une PHOTO par passage :
// les peers disparus du wg0 sont retirés — jamais de trace fantôme). AUCUN
// secret : nom VM, famille, adresse tunnel, instant du dernier handshake et
// compteurs cumulés — du public par construction.
package store

import (
	"context"
	"fmt"
	"time"
)

// VpnVmState — un peer RÉEL du wg0, vu par le dernier passage du worker.
type VpnVmState struct {
	// Name — nom VM du peer (convention D4-a : « vpn-* » vendus/invités,
	// le reste = routeurs de gestion).
	Name string
	// Kind — famille dérivée côté worker : « vpn » | « router ».
	Kind string
	// IPv4 — adresse tunnel (10.8.X.N).
	IPv4 string
	// HandshakeAt — instant du dernier handshake (nil = jamais).
	HandshakeAt *time.Time
	// RxBytes / TxBytes — compteurs cumulés wg (deltas anti-reboot gérés
	// côté Go par vpnquota_sweep — ces valeurs ne servent qu'à l'affichage).
	RxBytes int64
	TxBytes int64
	// SeenAt — date du dernier passage du worker qui a vu ce peer.
	SeenAt time.Time
}

// ListVpnVmState — la photo des peers réels (lecture unique du handler de
// statistiques ; tri par nom pour un journal déterministe).
func (p *PG) ListVpnVmState(ctx context.Context) ([]VpnVmState, error) {
	rows, err := p.db.QueryContext(ctx, `
                SELECT name, kind, ipv4, handshake_at, rx_bytes, tx_bytes, seen_at
                FROM vpn_vm_state ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("vpn_vm_state : lecture : %w", err)
	}
	defer rows.Close()
	out := []VpnVmState{}
	for rows.Next() {
		var s VpnVmState
		if err := rows.Scan(&s.Name, &s.Kind, &s.IPv4, &s.HandshakeAt, &s.RxBytes, &s.TxBytes, &s.SeenAt); err != nil {
			return nil, fmt.Errorf("vpn_vm_state : scan : %w", err)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ListVpnVmState — façade Store (mode JSON → tranche vide, jamais une erreur
// bloquante : les statistiques publiques affichent simplement l'état cloud).
func (s *Store) ListVpnVmState(ctx context.Context) ([]VpnVmState, error) {
	if s.pg == nil {
		return nil, nil
	}
	return s.pg.ListVpnVmState(ctx)
}
