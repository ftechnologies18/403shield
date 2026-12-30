// wgpeer_heal.go — N°370 — CICATRISATION DU TUNNEL : réconciliation
// cloud → VM après une (re)création de VM (migration Marseille →
// E2.Micro, reconstruction, remplacement disque). Le wg0 d'une VM neuve
// est VIDE alors que le registre cloud porte des peers ACTIFS : chaque
// client (routeur de gestion, peer vendu, invité) est DÉCONNECTÉ jusqu'à
// cicatrisation. Ce balayage referme la plaie AUTOMATIQUEMENT :
//
//  1. LISTER le wg0 réel (wg-mini /v1/list — la vérité VM, jamais la
//     copie cloud) ;
//  2. POUR CHAQUE peer ACTIF du cloud ABSENT du wg0, RÉEMBARQUER par le
//     matériel déjà connu :
//     - peer vendu / invité  : la conf client STOCKÉE (secretbox au
//     repos, claire en mémoire) → wg-mini /v1/import — la clé privée
//     du client est PRÉSERVÉE (extrait puis redérivé côté VM, jamais
//     régénéré) et la conf RÉPONDUE (endpoint + clé publique serveur
//     COURANTS) remplace la copie cloud : la réponse EST la preuve,
//     la re-livraison (reveal/QR/Mail/Telegram) sert la conf à jour ;
//     - routeur de gestion   : le matériel PUBLIC du cloud (WgPub — la
//     clé privée vit SUR le routeur — + WgPSK + WgIPv4) →
//     wg-mini /v1/import-router ; le livret répondu met à jour
//     WgServerPub/WgEndpoint puis le wg_setup existant est re-filé
//     (le routeur reçoit l'endpoint + la clé serveur à jour au
//     check-in suivant, ≤ 45 s) ;
//  3. LAN étendu (N°315) re-appliqué après l'import routeur (set-lan,
//     idempotent) ;
//  4. ORPHELINS (peers VM absents du cloud) : JAMAIS supprimés
//     automatiquement — rapportés au journal (un remove est un geste
//     d'exploitation, pas un effet de bord d'un balayage).
//
// FAIL-CLOSED HONNÊTE : un peer actif SANS conf stockée ne peut pas être
// réembarqué (la clé privée n'existe nulle part ailleurs) — compté,
// journalisé, jamais masqué : la console peut alors recréer le peer.
//
// PATRON des balayages maison (publicvpn_sweep N°301, wgsetup_heal N°344) :
// collecte sous verrou, gestes wg-mini HORS verrou, écritures re-verrouillées
// une à une, panique récupérée par les appelants (boot + balayage horaire).
package api

import (
	"fmt"
	"log"
	"sync"

	"mikcloud/hotspot-api/internal/agent"
	"mikcloud/hotspot-api/internal/model"
)

// vpnHealMu — UNE SEULE cicatrisation à la fois : le boot et le balayage
// horaire peuvent se chevaucher (VM lente, imports wg-peer.sh ~2 s par
// peer) — deux imports concurrents du MÊME peer doublonneraient le bloc
// [Peer] dans wg0.conf (cicatrice du 30/12 : 12 blocs pour 6 peers). Le
// verrou sérialise collecte+exécution ; le second passage (qui attend) ne
// retrouve ensuite que du déjà-embarqué — idempotent, zéro geste.
var vpnHealMu sync.Mutex

// healJob — un réembarquement à exécuter (matériel copié SOUS verrou —
// la conf est un texte, le pointeur ne traverse pas).
type healJob struct {
	kind   string // "peer" | "guest" | "router"
	name   string
	conf   string // peer/guest : la conf client stockée
	pub    string // router : clé publique du routeur
	psk    string // router : PSK du peer
	ip     string // router : adresse tunnel
	lan    string // router : LAN étendu (vide = aucun)
	host   string // guest : IP hôte
	ports  string // guest : ports pin-holés
	acc    string // compte (journal d'activité)
	reason string
}

// RunVpnPeerHealOnce — un passage complet. Retour : (réembarqués,
// irrécupérables, erreur d'infrastructure). Une erreur wg-mini/global
// interrompt SANS écriture (le passage suivant réessaie — le balayage
// horaire publicvpn_sweep et le boot l'appellent).
func (a *API) RunVpnPeerHealOnce() (healed, unhealed int, err error) {
	vpnHealMu.Lock()
	defer vpnHealMu.Unlock()
	if !wgMiniConfigured() {
		return 0, 0, fmt.Errorf("wg-mini non configuré (WG_MINI_SECRET absent) — cicatrisation impossible")
	}

	// ---- 1. La vérité VM (hors verrou — appel réseau) ----
	vm, lerr := wgMiniListFn()
	if lerr != nil {
		return 0, 0, fmt.Errorf("wg-mini list injoignable : %w", lerr)
	}
	vmSet := map[string]bool{}
	vmIP := map[string]string{}
	for _, p := range vm {
		vmSet[p.Name] = true
		vmIP[p.Name] = p.IP
	}

	// ---- 2. Collecte cloud (verrou) ----
	jobs := []healJob{}
	inCloud := map[string]bool{}
	irreparable := []string{}
	a.store.Lock()
	db := a.store.Data()
	for i := range db.VpnPeers {
		p := &db.VpnPeers[i]
		inCloud[p.Name] = true
		if p.State != model.VpnStateActive {
			continue
		}
		if vmSet[p.Name] {
			continue // déjà embarqué (peut-être par un passage précédent)
		}
		if p.Conf == "" {
			irreparable = append(irreparable, p.Name+" (conf cloud absente)")
			continue
		}
		jobs = append(jobs, healJob{kind: "peer", name: p.Name, conf: p.Conf, acc: p.AccountID,
			reason: "peer actif absent du wg0 — réembarqué par sa conf stockée (clés clients préservées)"})
	}
	for i := range db.VpnGuests {
		g := &db.VpnGuests[i]
		inCloud[g.Name] = true
		if g.State != model.VpnGuestStateActive || vmSet[g.Name] {
			continue
		}
		if g.Conf == "" {
			irreparable = append(irreparable, g.Name+" (conf cloud absente)")
			continue
		}
		jobs = append(jobs, healJob{kind: "guest", name: g.Name, conf: g.Conf, host: g.HostIP, ports: g.Ports, acc: g.AccountID,
			reason: "invité actif absent du wg0 — réembarqué par sa conf stockée (pin-holes reconstruits)"})
	}
	for i := range db.Routers {
		r := &db.Routers[i]
		if r.WgPeerName == "" {
			continue
		}
		inCloud[r.WgPeerName] = true
		if vmSet[r.WgPeerName] || r.Mode != "agent" {
			continue // déjà embarqué, ou pas un routeur agent
		}
		// N°370 (cicatrice du 30/12 19:38) — le peer doit VIVRE sur le wg0 dès
		// que le matériel existe, MÊME en « pending_setup » : le wg_setup re-filé
		// au boot retourne l'état du routeur AVANT que ce heal ne passe (goroutine
		// concurrente) et le routeur ne peut connecter qu'à un peer PRÉSENT. Seuls
		// « off » (vide) et « pending_keygen » (pas encore de clé publique côté
		// routeur) sont hors périmètre.
		if r.WgState == "" || r.WgState == "pending_keygen" {
			continue
		}
		if r.WgPub == "" || r.WgIPv4 == "" || r.WgPSK == "" {
			irreparable = append(irreparable, r.WgPeerName+" (matériel routeur incomplet — re-provisionnement console requis)")
			continue
		}
		jobs = append(jobs, healJob{kind: "router", name: r.WgPeerName, pub: r.WgPub, psk: r.WgPSK, ip: r.WgIPv4, lan: r.WgLan, acc: r.AccountID,
			reason: "tunnel routeur absent du wg0 — réembarqué par le matériel public du cloud (clé du routeur préservée)"})
	}
	a.store.Unlock()

	// ---- 3. Exécution HORS verrou (un échec n'arrête pas les autres) ----
	type healResult struct {
		job    healJob
		conf   string
		ip     string
		livret wgMiniRouterLivret
		err    error
	}
	results := []healResult{}
	for _, j := range jobs {
		var res healResult
		res.job = j
		switch j.kind {
		case "peer":
			res.conf, res.ip, res.err = wgMiniImportFn(j.name, j.conf)
		case "guest":
			res.conf, res.ip, res.err = wgMiniImportGuestFn(j.name, j.conf, j.host, j.ports)
		case "router":
			res.livret, res.err = wgMiniImportRouterFn(j.name, j.pub, j.psk, j.ip)
			if res.err == nil && j.lan != "" {
				// LAN étendu (N°315) : re-appliqué APRÈS l'import (idempotent,
				// collision refusée côté VM — un échec de LAN n'invalide pas
				// l'import, il est journalisé).
				if lerr := wgMiniSetLanFn(j.name, j.lan); lerr != nil {
					log.Printf("vpn heal : LAN %s de %s re-appliqué en échec : %v", j.lan, j.name, lerr)
				}
			}
		}
		results = append(results, res)
	}

	// ---- 4. Écritures re-verrouillées (la ligne peut avoir bougé) ----
	for _, res := range results {
		j := res.job
		if res.err != nil {
			log.Printf("vpn heal : %s %s : %v", j.kind, j.name, res.err)
			continue
		}
		a.store.Lock()
		db = a.store.Data()
		switch j.kind {
		case "peer":
			if p := model.FindVpnPeerByName(db, j.name); p != nil && p.State == model.VpnStateActive {
				p.Conf = res.conf
				if res.ip != "" {
					p.IPv4 = res.ip
				}
				p.ErrorMsg = ""
				p.UpdatedAt = model.NowISO()
				a.logActivity(db, p.AccountID, "vpn", j.name+" : "+j.reason)
				healed++
			}
		case "guest":
			if g := model.FindVpnGuestByName(db, j.name); g != nil && g.State == model.VpnGuestStateActive {
				g.Conf = res.conf
				if res.ip != "" {
					g.IPv4 = res.ip
				}
				g.ErrorMsg = ""
				g.UpdatedAt = model.NowISO()
				a.logActivity(db, g.AccountID, "vpn", j.name+" : "+j.reason)
				healed++
			}
		case "router":
			if r := model.FindRouterByWgPeerName(db, j.name); r != nil && r.Mode == "agent" &&
				(r.WgState == "active" || r.WgState == "pending_setup") {
				r.WgServerPub = res.livret.ServerPub // la clé serveur a CHANGÉ avec la VM
				r.WgEndpoint = res.livret.Endpoint
				r.WgError = ""
				// N°370 — UN wg_setup À JOUR doit partir vers le routeur, dans
				// tous les états : un cmd EN FILE (re-filé au boot par la goroutine
				// concurrente AVANT que ce heal ne mette la clé à jour) porte les
				// ANCIENNES valeurs — payload réécrit ; PAS de commande (l'inflight
				// a péri avec l'ancienne VM, cf. cicatrice 19:56 — un cmd « sent »
				// vers un endpoint mort bloque queueWgSetupRefreshLocked à jamais) —
				// un wg_setup neuf est enfilé. Sans cela, un routeur pending_setup
				// reste muet indéfiniment (sa conf pointe l'ancienne VM).
				wgValsOK := func(host string, port int, perr error) bool {
					return perr == nil && agent.ValidWgIPv4(r.WgIPv4) &&
						agent.ValidWgKey(r.WgServerPub) && agent.ValidWgKey(r.WgPSK)
				}
				cmd := pendingCommandOfKind(db, r.ID, model.CmdWgSetup)
				host, port, perr := parseEndpointWG(r.WgEndpoint)
				switch {
				case cmd == nil && wgValsOK(host, port, perr):
					queueCommandLocked(db, r.AccountID, r.ID, model.CmdWgSetup,
						agent.WgSetupPayloadFrom(r.WgServerPub, r.WgPSK, agent.WgIPv4WithPrefix(r.WgIPv4), host, port, wgAllowedSourcesLocked(db, r.AccountID)))
					r.WgState = "pending_setup"
				case cmd != nil && cmd.Status == "queued" && wgValsOK(host, port, perr):
					cmd.Payload = agent.WgSetupPayloadFrom(r.WgServerPub, r.WgPSK, agent.WgIPv4WithPrefix(r.WgIPv4), host, port, wgAllowedSourcesLocked(db, r.AccountID))
				}
				a.logActivity(db, r.AccountID, "vpn", j.name+" : "+j.reason+" — wg_setup à jour (endpoint + clé serveur courants)")
				healed++
			}
		}
		a.store.Save()
		a.store.Unlock()
	}

	// ---- 5. Orphelins VM : rapport SANS suppression ----
	for name := range vmSet {
		if !inCloud[name] {
			log.Printf("vpn heal : peer VM %s SANS registre cloud (orphan) — à retirer à la main (wg-peer.sh remove %s) si confirmé obsolète", name, name)
		}
	}

	// ---- 6. Routeurs SANS commande wg_setup vivante (cicatrice du 30/12
	// 20:02) : un peer présent sur le wg0 ne suffit pas — le ROUTEUR doit
	// avoir reçu la vérité à jour. Un « pending_setup » sans commande en
	// file/vol est un état ORPHELIN (le routeur attend un config qui ne
	// viendra jamais : l'inflight est parti vers l'ancienne VM) ; un
	// « active » dont l'endpoint diffère de la VM COURANTE (wg-mini /v1/
	// status) pointe l'ancien monde. Dans les deux cas : wg_setup neuf avec
	// les valeurs du registre (déjà à jour après l'import) — aucune
	// traversée réseau, tout est en base. wg-mini muet → le passage est
	// sauté (fail-open, retenté à l'heure suivante).
	if st, serr := wgMiniStatusFn(); serr == nil && st.Endpoint != "" {
		a.store.Lock()
		db = a.store.Data()
		nRefresh := 0
		for i := range db.Routers {
			r := &db.Routers[i]
			if r.Mode != "agent" || r.WgPeerName == "" || r.WgPub == "" || r.WgIPv4 == "" || r.WgPSK == "" {
				continue
			}
			if r.WgState != "active" && r.WgState != "pending_setup" {
				continue
			}
			if pendingCommandOfKind(db, r.ID, model.CmdWgSetup) != nil {
				continue // une commande vivante existe : la convergence suffit
			}
			host, port, perr := parseEndpointWG(r.WgEndpoint)
			endpointStale := perr != nil || host != st.Endpoint || port != 51820
			if r.WgState == "active" && !endpointStale {
				continue // actif ET à jour : rien à faire
			}
			if !agent.ValidWgIPv4(r.WgIPv4) || !agent.ValidWgKey(r.WgServerPub) || !agent.ValidWgKey(r.WgPSK) {
				continue // valeurs avariées : ne JAMAIS bloquer le geste (doctrine queueWgSetupRefreshLocked)
			}
			queueCommandLocked(db, r.AccountID, r.ID, model.CmdWgSetup,
				agent.WgSetupPayloadFrom(r.WgServerPub, r.WgPSK, agent.WgIPv4WithPrefix(r.WgIPv4), st.Endpoint, 51820, wgAllowedSourcesLocked(db, r.AccountID)))
			r.WgState = "pending_setup"
			r.WgError = ""
			nRefresh++
			a.logActivity(db, r.AccountID, "router",
				"Tunnel WireGuard re-livré sur «"+r.Name+"» (cicatrisation : endpoint "+st.Endpoint+" — application au prochain check-in, ≤ 45 s)")
		}
		a.store.Save()
		a.store.Unlock()
		if nRefresh > 0 {
			log.Printf("vpn heal : %d routeur(s) sans commande vivante — wg_setup re-filé avec la vérité de la VM", nRefresh)
		}
	}

	unhealed = len(irreparable)
	for _, it := range irreparable {
		log.Printf("vpn heal : %s irrécupérable — %s", it, "conf/clé absente du cloud : recréez le peer (la clé privée n'existe nulle part ailleurs)")
	}
	return healed, unhealed, nil
}

// RunVpnPeerHealBoot — le passage de DÉMARRAGE (goroutine main.go) : une VM
// recréée est cicatrisée dès le boot, sans attendre l'heure suivante. Panique
// récupérée (la goroutine ne meurt jamais en silence — N°74).
func (a *API) RunVpnPeerHealBoot() {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("vpn heal (boot) : panique récupérée (le balayage horaire reprendra) : %v", r)
		}
	}()
	healed, unhealed, err := a.RunVpnPeerHealOnce()
	switch {
	case err != nil:
		log.Printf("vpn heal (boot) : passage non applicable : %v (le balayage horaire retente)", err)
	case healed == 0 && unhealed == 0:
		log.Printf("vpn heal (boot) : wg0 conforme au registre cloud — rien à cicatriser")
	default:
		log.Printf("vpn heal (boot) : %d peer(s) réembarqué(s), %d irrécupérable(s)", healed, unhealed)
	}
}
