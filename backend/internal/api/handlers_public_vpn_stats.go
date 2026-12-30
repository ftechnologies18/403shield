// handlers_public_vpn_stats.go — N°370 — TRANSPARENCE PUBLIQUE DU TUNNEL
// (GET /api/public/vpn/stats, anonyme, limité — miroir strict de
// handlePublicDnsStats N°367) : ce que le service VPN promet doit être
// VÉRIFIABLE SANS compte — l'endpoint servi, le nombre de peers réellement
// embarqués sur le wg0, la fraîcheur des handshakes (1 h / 24 h) et la
// santé du processus d'auto-cicatrisation. AUCUN secret : des agrégats et
// une empreinte de clé publique (12 hex — identifie la VM, n'ouvre rien).
//
// SOURCES (les deux vérités, jamais l'une seule) :
//   - wg-mini /v1/status (LIVE) : endpoint, peers embarqués, empreinte
//     serveur — si wg-mini est injoignable, les champs portent zéro et la
//     colonne live=false (jamais un mensonge par défaut) ;
//   - vpn_vm_state (photo du worker Rust vpn.reconcile) : fraîcheur des
//     handshakes et date du dernier échantillonnage ;
//   - le registre cloud (store) : peers vendus actifs, invités, tunnels
//     routeurs — la DÉRIVE cloud↔VM est visible dans la réponse même.
package api

import (
	"net/http"
	"time"

	"mikcloud/hotspot-api/internal/model"
)

func (a *API) handlePublicVpnStats(w http.ResponseWriter, r *http.Request) {
	if ok, retry := a.vpnStatus.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", itoa(retryAfter(retry)))
		writeErr(w, http.StatusTooManyRequests, "Trop de demandes — réessayez plus tard")
		return
	}
	now := time.Now().UTC()

	// ---- La vérité VM (live, 12 s de budget wg-mini — le même que tout appel) ----
	endpoint, peersOnVM, fp, wgVersion, live := "", 0, "", "", false
	if st, err := wgMiniStatusFn(); err == nil {
		endpoint, peersOnVM, fp, wgVersion, live = st.Endpoint, st.Peers, st.ServerPubFp, st.Version, true
	}

	// ---- La photo du worker (fraîcheur des handshakes) ----
	handshakes1h, handshakes24h := 0, 0
	var seenAt time.Time
	if rows, err := a.store.ListVpnVmState(r.Context()); err == nil {
		for i := range rows {
			hs := rows[i].HandshakeAt
			if hs == nil {
				continue
			}
			if hs.After(now.Add(-time.Hour)) {
				handshakes1h++
			}
			if hs.After(now.Add(-24 * time.Hour)) {
				handshakes24h++
			}
			if rows[i].SeenAt.After(seenAt) {
				seenAt = rows[i].SeenAt
			}
		}
	}

	// ---- Le registre cloud (la DÉRIVE est la donnée clé) ----
	activePeers, activeGuests, routerTunnels := 0, 0, 0
	a.store.Lock()
	db := a.store.Data()
	nowISO := model.NowISO()
	for i := range db.VpnPeers {
		if db.VpnPeers[i].State == model.VpnStateActive {
			activePeers++
		}
	}
	for i := range db.VpnGuests {
		g := &db.VpnGuests[i]
		if g.State == model.VpnGuestStateActive && !model.VpnGuestExpired(g, nowISO) {
			activeGuests++
		}
	}
	for i := range db.Routers {
		if db.Routers[i].Mode == "agent" && db.Routers[i].WgState == "active" && db.Routers[i].WgIPv4 != "" {
			routerTunnels++
		}
	}
	a.store.Unlock()

	writeJSONCacheable(w, r, http.StatusOK, map[string]any{
		"generatedAt":     now.Format(time.RFC3339),
		"live":            live,
		"endpoint":        endpoint,
		"serverPubFp":     fp,
		"wgMiniVersion":   wgVersion,
		"peersOnVm":       peersOnVM,
		"handshakes1h":    handshakes1h,
		"handshakes24h":   handshakes24h,
		"activePeers":     activePeers,
		"activeGuests":    activeGuests,
		"routerTunnels":   routerTunnels,
		"stateObservedAt": isoOrNil(seenAt),
	})
}
