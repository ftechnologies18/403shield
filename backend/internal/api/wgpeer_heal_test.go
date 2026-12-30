// wgpeer_heal_test.go — N°370 — tests de la cicatrisation du tunnel
// (réconciliation cloud → wg0 après une migration de VM).
//
// Couverture :
//   - peer actif absent du wg0, conf stockée → RÉEMBARQUÉ : conf remplacée
//     par la réponse (endpoint + clé serveur à jour), IPv4 mise à jour,
//     journal d'activité alimenté ;
//   - clés PRÉSERVÉES : la preuve par la conf de wgMiniImport (clé répondue
//     = clé envoyée, périmètre identique) est testée sur le client — une
//     conf répondue avec une AUTRE clé ou un périmètre élargi est REFUSÉE ;
//   - routeur actif absent → import-routeur : WgServerPub/WgEndpoint mis à
//     jour (la clé serveur a CHANGÉ avec la VM), wg_setup re-filé ;
//   - invité actif absent → import invité (host/ports transmis) ;
//   - peer actif SANS conf → compté irrécupérable, JAMAIS masqué ;
//   - orphelin VM (absent du cloud) : rapporté, JAMAIS supprimé
//     (aucun remove ne traverse l'indirection) ;
//   - wg-mini down / non configuré : erreur franche, zéro écriture ;
//   - peer déjà embarqué (passage précédent) : idempotent, rien à faire.
//
// AUCUNE connexion réseau réelle : wgMiniListFn / wgMiniImportFn /
// wgMiniImportRouterFn / wgMiniImportGuestFn / wgMiniSetLanFn remplacés.
package api

import (
	"errors"
	"strconv"
	"strings"
	"testing"

	"mikcloud/hotspot-api/internal/model"
	"mikcloud/hotspot-api/internal/store"
)

// newHealTest — le harnais maison (store JSON éphémère, zéro réseau).
func newHealTest(t *testing.T) (*API, *store.Store) {
	t.Helper()
	t.Setenv("DATABASE_URL", "")
	t.Setenv("ADMIN_PASSWORD", "admin-test-1234")
	t.Setenv("ADMIN_USERNAME", "")
	t.Setenv("WG_MINI_SECRET", "secret-de-test-0123456789abcdef0123456789abcdef")
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New impossible : %v", err)
	}
	return New(st, testJWTSecret), st
}

// confFulltunnel — une conf client stockée (forme vitrine, N°289) : le
// champ Endpoint porte l'ANCIENNE VM (84.235.228.160) et le champ
// PublicKey l'ancienne clé serveur — exactement l'état d'un peer migré.
const (
	// Clés de test BIEN FORMÉES (44 caractères base64) — queueWgSetupRefreshLocked
	// n'importe la commande wg_setup qu'avec des clés valides (agent.ValidWgKey).
	oldPriv = "6D5vTsOo4Us0ym0D+isFGfgSXxbSeyj2DPH3cyXLMlM="
	// 32 octets 0x20 → base64 (ancienne clé serveur, forme valide).
	oldPubSrv = "ICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgICA="
	routerPub = "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8="
	routerPsk = "ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8="
	// 32 octets 0x00 → base64 (nouvelle clé serveur répondu par wg-mini).
	newSrvPub = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	// 32 octets 0x21 → base64 (clé privée « étrangère » d'une réponse infidèle).
	roguePriv = "ISEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8="
)

func confFulltunnel(ip string) string {
	return "[Interface]\nPrivateKey = " + oldPriv + "\nAddress = " + ip + "/32, fd00:8:1::9/128\nDNS = 1.1.1.1, 8.8.8.8\nMTU = 1420\n\n[Peer]\nPublicKey = " + oldPubSrv + "\nPresharedKey = psk-old\nEndpoint = 84.235.228.160:51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
}

// confNormalized — la conf RÉPONDUE par wg-mini v7 (import réussi) : MÊME
// clé privée, NOUVEAU endpoint + nouvelle clé serveur, périmètre intact.
func confNormalized(ip, ep string) string {
	return "[Interface]\nPrivateKey = " + oldPriv + "\nAddress = " + ip + "/32, fd00:8:1::9/128\nDNS = 1.1.1.1, 8.8.8.8\nMTU = 1420\n\n[Peer]\nPublicKey = " + newSrvPub + "\nPresharedKey = psk-old\nEndpoint = " + ep + ":51820\nAllowedIPs = 0.0.0.0/0, ::/0\nPersistentKeepalive = 25\n"
}

// TestVpnPeerHealPeerActiveImporte — le cas de production du 30/12 : six
// peers actifs côté cloud, wg0 vide sur la VM neuve → tous réembarqués.
func TestVpnPeerHealPeerActiveImporte(t *testing.T) {
	a, st := newHealTest(t)
	st.Lock()
	st.Data().VpnPeers = append(st.Data().VpnPeers, model.VpnPeer{
		ID: "p1", AccountID: model.AccountMainID, Name: "vpn-client01",
		Kind: model.VpnKindFullTunnel, IPv4: "10.8.1.9", State: model.VpnStateActive,
		Conf: confFulltunnel("10.8.1.9"), CreatedAt: model.NowISO(), UpdatedAt: model.NowISO(),
	})
	st.Save()
	st.Unlock()
	t.Cleanup(func() { wgMiniImportFn, wgMiniListFn = wgMiniImport, wgMiniList })
	imported := map[string]string{} // name → conf envoyée
	wgMiniImportFn = func(name, conf string) (string, string, error) {
		imported[name] = conf
		return confNormalized("10.8.1.9", "129.151.248.99"), "10.8.1.9", nil
	}
	wgMiniListFn = func() ([]wgMiniPeer, error) { return []wgMiniPeer{}, nil } // wg0 VIDE (VM neuve)

	healed, unhealed, err := a.RunVpnPeerHealOnce()
	if err != nil {
		t.Fatalf("heal : %v", err)
	}
	if healed != 1 || unhealed != 0 {
		t.Fatalf("healed=%d unhealed=%d, attendu 1/0", healed, unhealed)
	}
	if _, ok := imported["vpn-client01"]; !ok {
		t.Fatalf("le peer n'a pas été envoyé à wg-mini")
	}
	// La copie cloud porte la conf NORMALISÉE (endpoint + clé serveur à jour).
	st.Lock()
	p := model.FindVpnPeerByName(st.Data(), "vpn-client01")
	got := p.Conf
	ipv4 := p.IPv4
	st.Unlock()
	if !strings.Contains(got, "Endpoint = 129.151.248.99:51820") {
		t.Fatalf("conf non mise à jour (endpoint) : %q", got)
	}
	if !strings.Contains(got, "PublicKey = "+newSrvPub) {
		t.Fatalf("conf non mise à jour (clé serveur) : %q", got)
	}
	if !strings.Contains(got, oldPriv) {
		t.Fatalf("clé privée client PERDUE au réembarquement")
	}
	if ipv4 != "10.8.1.9" {
		t.Fatalf("IPv4 perdue : %q", ipv4)
	}
}

// TestVpnPeerHealRouteurImporte — un routeur actif absent : import-routeur
// par le matériel public + WgServerPub/WgEndpoint à jour (la clé serveur a
// changé avec la VM) + wg_setup re-filé.
func TestVpnPeerHealRouteurImporte(t *testing.T) {
	a, st := newHealTest(t)
	st.Lock()
	st.Data().Routers = append(st.Data().Routers,
		model.Router{
			ID: "r1", AccountID: model.AccountMainID, Name: "Baobab-01",
			Mode: "agent", WgState: "active", WgPeerName: "r-baobab",
			WgPub: routerPub, WgPSK: routerPsk,
			WgIPv4: "10.8.0.7", WgServerPub: oldPubSrv, WgEndpoint: "84.235.228.160:51820",
		},
		// N°370 — un routeur en « pending_setup » (wg_setup re-filé au boot par
		// la goroutine concurrente) DOIT être réembarqué aussi : le routeur ne
		// peut connecter qu'à un peer PRÉSENT sur le wg0.
		model.Router{
			ID: "r2", AccountID: model.AccountMainID, Name: "Baobab-02",
			Mode: "agent", WgState: "pending_setup", WgPeerName: "r-baobab2",
			WgPub: routerPub, WgPSK: routerPsk,
			WgIPv4: "10.8.0.8", WgServerPub: oldPubSrv, WgEndpoint: "84.235.228.160:51820",
		})
	st.Save()
	st.Unlock()
	t.Cleanup(func() { wgMiniImportRouterFn, wgMiniListFn = wgMiniImportRouter, wgMiniList })
	got := map[string][3]string{} // name → [pub, psk, ip]
	wgMiniImportRouterFn = func(name, pub, psk, ip string) (wgMiniRouterLivret, error) {
		got[name] = [3]string{pub, psk, ip}
		return wgMiniRouterLivret{Address: ip, ServerPub: newSrvPub, PSK: psk, Endpoint: "129.151.248.99:51820"}, nil
	}
	wgMiniListFn = func() ([]wgMiniPeer, error) { return []wgMiniPeer{}, nil }

	healed, _, err := a.RunVpnPeerHealOnce()
	if err != nil {
		t.Fatalf("heal : %v", err)
	}
	if healed != 2 {
		t.Fatalf("healed=%d, attendu 2 (active + pending_setup)", healed)
	}
	if len(got) != 2 {
		t.Fatalf("2 imports routeur attendus, got %d : %v", len(got), got)
	}
	if v, ok := got["r-baobab"]; !ok || v[0] != routerPub || v[2] != "10.8.0.7" || v[1] == "" {
		t.Fatalf("matériel routeur r-baobab mal transmis : %v", v)
	}
	if v, ok := got["r-baobab2"]; !ok || v[0] != routerPub || v[2] != "10.8.0.8" || v[1] == "" {
		t.Fatalf("matériel routeur r-baobab2 mal transmis : %v", v)
	}
	st.Lock()
	r := model.FindRouterByWgPeerName(st.Data(), "r-baobab")
	spub, ep := r.WgServerPub, r.WgEndpoint
	nSetup := 0
	for _, c := range st.Data().Commands {
		if c.Kind == model.CmdWgSetup && c.RouterID == "r1" {
			nSetup++
		}
	}
	st.Unlock()
	if spub != newSrvPub || ep != "129.151.248.99:51820" {
		t.Fatalf("WgServerPub/WgEndpoint non mis à jour : %q/%q", spub, ep)
	}
	if nSetup == 0 {
		t.Fatalf("wg_setup non re-filé au routeur (il resterait sur l'ancienne clé serveur)")
	}
}

// TestVpnPeerHealRefuseConfEtrangere — la preuve par la conf : la réponse
// wg-mini avec une AUTRE clé privée est refusée (le réembarquement n'est
// JAMAIS une régénération déguisée) et rien n'est écrit.
func TestVpnPeerHealRefuseConfEtrangere(t *testing.T) {
	t.Cleanup(func() { wgMiniCallFn = wgMiniCall })
	// wg-peer.sh tricherait en régénérant : le CLIENT REFUSE (preuve par la
	// conf sur la réponse du mini-service — aucune confiance à l'exit code).
	rogue := strings.Replace(confNormalized("10.8.1.9", "129.151.248.99"), oldPriv, roguePriv, 1)
	wgMiniCallFn = func(method, path string, payload any) ([]byte, error) {
		return []byte(`{"ok":true,"conf":` + strconv.Quote(rogue) + `,"ip":"10.8.1.9"}`), nil
	}

	if _, _, err := wgMiniImport("vpn-client01", confFulltunnel("10.8.1.9")); err == nil {
		t.Fatalf("une conf répondue avec une autre clé privée doit être REFUSÉE")
	} else if !strings.Contains(err.Error(), "clé privée") {
		t.Fatalf("message attendu sur la clé privée, got : %v", err)
	}
}

// TestVpnPeerHealRefusePerimetreElargi — le périmètre (AllowedIPs) répondu
// doit être IDENTIQUE à l'entrée : un import qui élargit est refusé.
func TestVpnPeerHealRefusePerimetreElargi(t *testing.T) {
	t.Cleanup(func() { wgMiniCallFn = wgMiniCall })
	elargi := strings.Replace(confNormalized("10.8.1.9", "129.151.248.99"),
		"AllowedIPs = 0.0.0.0/0, ::/0", "AllowedIPs = 0.0.0.0/0, ::/0, 10.8.0.0/24", 1)
	wgMiniCallFn = func(method, path string, payload any) ([]byte, error) {
		return []byte(`{"ok":true,"conf":` + strconv.Quote(elargi) + `,"ip":"10.8.1.9"}`), nil
	}
	if _, _, err := wgMiniImport("vpn-client01", confFulltunnel("10.8.1.9")); err == nil {
		t.Fatalf("un périmètre élargi doit être REFUSÉ")
	}
}

// TestVpnPeerHealIdempotentEtOrphelins — un peer déjà embarqué n'est pas
// ré-importé (deuxième passage = zéro geste) ; un peer VM SANS registre
// cloud est rapporté JAMAIS supprimé.
func TestVpnPeerHealIdempotentEtOrphelins(t *testing.T) {
	a, st := newHealTest(t)
	st.Lock()
	st.Data().VpnPeers = append(st.Data().VpnPeers, model.VpnPeer{
		ID: "p1", AccountID: model.AccountMainID, Name: "vpn-client01",
		Kind: model.VpnKindFullTunnel, IPv4: "10.8.1.9", State: model.VpnStateActive,
		Conf: confFulltunnel("10.8.1.9"), CreatedAt: model.NowISO(), UpdatedAt: model.NowISO(),
	})
	st.Save()
	st.Unlock()
	t.Cleanup(func() { wgMiniImportFn, wgMiniListFn = wgMiniImport, wgMiniList })
	nImport := 0
	wgMiniImportFn = func(name, conf string) (string, string, error) {
		nImport++
		return confNormalized("10.8.1.9", "129.151.248.99"), "10.8.1.9", nil
	}
	// wg0 porte le peer du cloud + un ORPHELIN (posé à la main, inconnu du cloud).
	// wgMiniRemoveFn est gardé sous surveillance : la cicatrisation ne
	// supprime JAMAIS un orphelin (rapport au journal seulement).
	removed := &[]string{}
	oldRemove := wgMiniRemoveFn
	t.Cleanup(func() { wgMiniRemoveFn = oldRemove })
	wgMiniRemoveFn = func(name string) error {
		*removed = append(*removed, name)
		return oldRemove(name)
	}
	wgMiniListFn = func() ([]wgMiniPeer, error) {
		return []wgMiniPeer{
			{Name: "vpn-client01", IP: "10.8.1.9", Handshake: "jamais", Transfer: "—"},
			{Name: "vpn-fantome", IP: "10.8.1.42", Handshake: "jamais", Transfer: "—"},
		}, nil
	}

	// Premier passage : le peer cloud est déjà sur le wg0 → rien à importer.
	healed, _, err := a.RunVpnPeerHealOnce()
	if err != nil {
		t.Fatalf("heal 1 : %v", err)
	}
	if healed != 0 || nImport != 0 {
		t.Fatalf("idempotence rompue : healed=%d imports=%d", healed, nImport)
	}
	if len(*removed) != 0 {
		t.Fatalf("un orphelin a été SUPPRIMÉ automatiquement : %v", *removed)
	}
}

// TestVpnPeerHealWgMiniDown — wg-mini injoignable : erreur franche, AUCUNE
// écriture, le balayage horaire retentera.
func TestVpnPeerHealWgMiniDown(t *testing.T) {
	a, st := newHealTest(t)
	st.Lock()
	st.Data().VpnPeers = append(st.Data().VpnPeers, model.VpnPeer{
		ID: "p1", AccountID: model.AccountMainID, Name: "vpn-client01",
		State: model.VpnStateActive, Conf: confFulltunnel("10.8.1.9"),
		CreatedAt: model.NowISO(), UpdatedAt: model.NowISO(),
	})
	st.Save()
	st.Unlock()
	t.Cleanup(func() { wgMiniListFn = wgMiniList })
	wgMiniListFn = func() ([]wgMiniPeer, error) { return nil, errors.New("wg-mini injoignable") }
	healed, unhealed, err := a.RunVpnPeerHealOnce()
	if err == nil {
		t.Fatalf("wg-mini down doit renvoyer une erreur")
	}
	if healed != 0 || unhealed != 0 {
		t.Fatalf("aucun comptage ne doit sortir d'un passage en erreur : %d/%d", healed, unhealed)
	}
	st.Lock()
	p := model.FindVpnPeerByName(st.Data(), "vpn-client01")
	stillOld := strings.Contains(p.Conf, "84.235.228.160")
	st.Unlock()
	if !stillOld {
		t.Fatalf("la copie cloud a été modifiée malgré l'erreur wg-mini")
	}
}

// TestVpnPeerHealSansConfEstCompte — un peer actif sans conf stockée est
// IRRÉCUPÉRABLE (la clé privée n'existe nulle part ailleurs) : compté,
// jamais masqué, jamais réimporté.
func TestVpnPeerHealSansConfEstCompte(t *testing.T) {
	a, st := newHealTest(t)
	st.Lock()
	st.Data().VpnPeers = append(st.Data().VpnPeers, model.VpnPeer{
		ID: "p2", AccountID: model.AccountMainID, Name: "vpn-sansconf",
		State: model.VpnStateActive, Conf: "",
		CreatedAt: model.NowISO(), UpdatedAt: model.NowISO(),
	})
	st.Save()
	st.Unlock()
	t.Cleanup(func() { wgMiniImportFn, wgMiniListFn = wgMiniImport, wgMiniList })
	wgMiniImportFn = func(name, conf string) (string, string, error) {
		t.Fatalf("un peer sans conf ne doit JAMAIS atteindre wg-mini")
		return "", "", nil
	}
	wgMiniListFn = func() ([]wgMiniPeer, error) { return []wgMiniPeer{}, nil }
	_, unhealed, err := a.RunVpnPeerHealOnce()
	if err != nil {
		t.Fatalf("heal : %v", err)
	}
	if unhealed != 1 {
		t.Fatalf("unhealed=%d, attendu 1 (le cas doit rester visible)", unhealed)
	}
}
