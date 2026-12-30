// VpnPeer — N°291 — un peer WireGuard VENDU (produit « VPN client final »)
// hébergé sur le wg0 de la VM (Marseille), à côté des peers de GESTION des
// routeurs (tunnel N°285). C'est le chantier ⑦ de N°289 : « gère ET revend
// WireGuard sur le même écran ».
//
// Deux mondes partagent le même /24 — décision D4-a de N°289 : wg0
// partitionné par CONVENTION DE NOMMAGE, pas de wg1 dédié ni de security
// list supplémentaire en v1 :
//   - peers ROUTEURS (tunnel de gestion) : nommage côté VM router-*/r-*
//     (suggestion agent), registre = Router.WgPeerName (N°285) ;
//   - peers VPN VENDUS (ce fichier) : préfixe « vpn- » OBLIGATOIRE, le
//     registre cloud (table vpn_peers) est la SOURCE DE VÉRITÉ — le pool
//     10.8.0.2..254 est GLOBAL à la VM, la jauge de slots couvre les deux
//     registres (VpnPeerSlotsUsed) et le check de réconciliation compare
//     cloud ↔ wg-mini list (wg-peer.sh list).
//
// Cycle de vie : la création passe par le mini-service hôte wg-mini
// (127.0.0.1:4020, décision D3-a de N°289 — unité systemd root, secret
// HMAC, même machine que le backend, zéro traversée réseau publique) qui
// pilote wg-peer.sh add/remove. La conf client est générée CÔTÉ VM (la clé
// privée n'existe nulle part avant wg genkey), revient au cloud UNE fois
// par wg-mini, et est stockée CHIFFRÉE (secretbox, pattern WgPSK N°285) :
// décision D5-a — chiffré au repos + re-livraison Mail/Telegram à la
// demande, l'argument produit même face au « .conf auto SMS/email » du
// concurrent.
//
// Formes de produit (N°289 §3.1) : « fulltunnel » (P-B, sortie Internet par
// la VM — IP fixe FR) et « remote » (P-A, accès distant du gérant — LIVRÉ
// N°312 : supervision B2B de SES routeurs via le tunnel ; l'allowed-address
// du peer serveur est élargi PAR COMPTE avec les IP des peers remote,
// wgAllowedSourcesLocked — les peers fulltunnel et les comptes étrangers ne
// figurent JAMAIS dans la liste d'un routeur).
//
// Garde-fous P-B (N°289 §3.3) : plafond par compte (MaxVpnPeersPerAccount),
// jauge du pool global wg0, alerte egress documentée côté console, révocation
// = wg-peer.sh remove (syncconf à chaud, les autres peers restent intacts).
// Le plafond PAR FORMULE (plan) arrive avec l'éditeur de formules — v1 pose
// la borne constante, honnête et suffisante pour un lancement.
//
// N°311 — QUOTA MENSUEL DE TRAFIC par peer (le garde-fou egress manquant de
// N°289 §3.1 : un client full-tunnel qui consomme 24h/24 dépasserait le
// plafond du tier Always Free OCI (~10 To/mois) SANS jamais commettre un
// pic de débit détectable). Cumul échantillonné par le balayage
// api/vpnquota_sweep.go (15 min, deltas anti-reboot), fenêtre = mois
// calendaire UTC (le cycle de facturation OCI), révocation au dépassement
// (décisions D-a/D-b : setting plateforme + remove + notification).
package model

import (
	"crypto/rand"
	"encoding/hex"
	"regexp"
	"strings"
	"time"
)

// Formes de produit (kind).
const (
	// VpnKindFullTunnel — P-B « client final » : tout le trafic sort par la
	// VM. Livré en v1 (wg-peer.sh add, conf 0.0.0.0/0 + ::/0).
	VpnKindFullTunnel = "fulltunnel"
	// VpnKindRemote — P-A « accès distant du gérant » — LIVRÉ en N°312 :
	// supervision B2B de ses routeurs via le tunnel (conf client
	// 10.8.0.0/24, allowed-address du peer serveur élargi par compte —
	// cf. wgAllowedSourcesLocked, handlers_vpn.go).
	VpnKindRemote = "remote"
)

// États du peer (State).
const (
	VpnStatePending = "pending" // nom réservé au cloud, wg-mini add en vol
	VpnStateActive  = "active"  // conf générée côté VM, peer présent sur wg0
	VpnStateError   = "error"   // dernier geste wg-mini échoué (voir ErrorMsg)
)

// VpnPeer — ligne du registre des peers VPN vendus (table « vpn_peers »).
type VpnPeer struct {
	ID        string `json:"id"`
	AccountID string `json:"accountId"`
	// Name — nom du peer CÔTÉ VM (wg-peer.sh) : préfixe « vpn- » obligatoire
	// (convention D4-a), unique à l'échelle GLOBALE du wg0 (pool partagé
	// avec les routeurs — unicité vérifiée contre les deux registres).
	Name string `json:"name"`
	// Label — nom commercial affecté par le gérant (« Téléphone client Ali »).
	// Vide = l'UI replie sur le nom VM. Même borne que les postes cyber
	// (SanitizeDeviceName, 48 caractères).
	Label string `json:"label"`
	// Kind — forme de produit (VpnKindFullTunnel en v1).
	Kind string `json:"kind"`
	// IPv4 — adresse tunnel allouée côté VM (10.8.0.N, informationnelle :
	// la vérité d'allocation reste wg-peer.sh sur la VM).
	IPv4 string `json:"ipv4"`
	// State — cycle de vie (pending/active/error).
	State string `json:"state"`
	// ErrorMsg — dernier échec wg-mini (affiché console ; ne contient JAMAIS
	// de secret : wg-mini ne logue ni ne renvoie de conf).
	ErrorMsg string `json:"errorMsg,omitempty"`
	// Conf — la configuration client COMPLÈTE (PrivateKey + PresharedKey
	// incluses). JAMAIS sérialisée (json:"-" — secrets hors JSON, double
	// barrière avec le seal/unseal du store, pattern WgPSK N°285) :
	// chiffrée au repos (secretbox, D5-a), re-livrable à la demande
	// (reveal console + Mail/Telegram).
	Conf string `json:"-"`
	// QuotaMonth — N°311 — mois calendaire UTC « YYYY-MM » du cumul en cours
	// (le compteur repart à zéro au changement de mois : la fenêtre d'abus
	// correspond au cycle de facturation egress OCI). Vide = jamais échantillonné.
	QuotaMonth string `json:"quotaMonth,omitempty"`
	// QuotaBytes — N°311 — cumul du mois courant (rx+tx confondus, octets).
	// Proxy honnête de la contribution au egress facturé : pour un full-tunnel,
	// wg tx ≈ réponses servies au client (sortie facturée) et wg rx ≈ requêtes
	// renvoyées vers Internet (sortie facturée aussi après décapsulage).
	QuotaBytes int64 `json:"quotaBytes"`
	// QuotaLast — N°311 — dernier échantillon BRUT du compteur cumulé wg (la
	// base des deltas du balayage). Hors JSON : détail interne sans valeur pour
	// les clients de l'API — et SÛR pour la synchro car l'invariant du delta
	// (QuotaLast ne change que si QuotaBytes ou QuotaMonth change aussi) garantit
	// que l'empreinte FNV de la ligne bouge à CHAQUE mutation persistée ; un
	// QuotaLast stal en base après un saut de hash manqué ne peut produire qu'un
	// delta NÉGATIF au sample suivant → rebase (jamais de surcomptage).
	QuotaLast int64 `json:"-"`
	// CreatedAt / UpdatedAt — RFC3339 (model.NowISO).
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// VpnPeerLabel — libellé d'affichage : le nom du gérant, sinon le nom VM.
func VpnPeerLabel(p VpnPeer) string {
	if p.Label != "" {
		return p.Label
	}
	return p.Name
}

// vpnPeerNameRe — nommage VM des peers vendus : préfixe « vpn- » + minuscules
// (même règle de caractères que wg-peer.sh et agent.ValidWgPeerName, sans
// underscores ni points : AUCUN caractère d'échappement ne peut traverser
// exec — la défense est aux DEUX bords, cloud et wg-mini).
var vpnPeerNameRe = regexp.MustCompile(`^vpn-[a-z0-9][a-z0-9-]{2,26}$`)

// ValidVpnPeerName — discipline de nommage côté cloud.
func ValidVpnPeerName(name string) bool {
	return vpnPeerNameRe.MatchString(name)
}

// NewVpnPeerName — un nom VM tiré au hasard (12 hex comme les IDs : 48 bits
// d'entropie ; la boucle d'unicité de l'appelant re-tire en cas de heur
// exacte — improbable et bénin : le tirage précède la réservation).
func NewVpnPeerName() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		// secours horloge — encodé hex : reste dans l'alphabet du nom.
		return "vpn-" + hex.EncodeToString([]byte(time.Now().UTC().Format("150405.000000000")))
	}
	return "vpn-" + hex.EncodeToString(b)
}

// FindVpnPeerScoped — retrouve le peer d'un compte par son ID exact (nil si
// absent ou appartenant à un autre compte — l'isolation multi-tenant se
// vérifie à CHAQUE résolution, même discipline que FindCyberPosteScoped).
func FindVpnPeerScoped(db *DB, id, accountID string) *VpnPeer {
	if id == "" {
		return nil
	}
	for i := range db.VpnPeers {
		if db.VpnPeers[i].ID == id && db.VpnPeers[i].AccountID == accountID {
			return &db.VpnPeers[i]
		}
	}
	return nil
}

// FindVpnPeerByID — retrouve un peer par son ID exact SANS périmètre de
// compte (N°315, Accès Pro : le compte est apparié par e-mail et re-vérifié
// par l'APPELANT — tunnelProPeersLocked revérifie AccountID lui-même ; ce
// finder ne sert qu'à tester l'EXISTENCE du peer d'une commande, jamais à
// exposer des données d'un autre compte).
func FindVpnPeerByID(db *DB, id string) *VpnPeer {
	if id == "" {
		return nil
	}
	for i := range db.VpnPeers {
		if db.VpnPeers[i].ID == id {
			return &db.VpnPeers[i]
		}
	}
	return nil
}

// VpnPeerNameTaken — le nom est-il déjà pris, TOUT COMPTE CONFONDU ? Le pool
// wg0 est global à la VM : un nom vpn-* réservé par un autre compte bloque,
// ET les peers de gestion routeurs (Router.WgPeerName) ET les invités
// (N°342 — même namespace vpn-*, même unicité globale wg0).
func VpnPeerNameTaken(db *DB, name string) bool {
	for i := range db.VpnPeers {
		if db.VpnPeers[i].Name == name {
			return true
		}
	}
	for i := range db.VpnGuests {
		if db.VpnGuests[i].Name == name {
			return true
		}
	}
	for i := range db.Routers {
		if db.Routers[i].WgPeerName == name {
			return true
		}
	}
	return false
}

// MaxVpnPeersPerAccount — plafond de peers VPN par compte (garde-fou P-B v1 :
// borne constante large pour un lancement ; le plafond PAR FORMULE suivra
// avec l'éditeur de formules — cf. N°289 §3.3).
const MaxVpnPeersPerAccount = 25

// VpnWg0PoolSize — capacité GLOBALE du pool tunnel : 4 segments /24 sur wg0
// (N°313 gestion/B2C/remote + N°342 invités) — soit 4 × 253 adresses
// (le .1 de chaque segment est la gateway, réservée). Garde-fou CLOUD grossier
// et volontairement prudent : la vraie borne par segment vit dans wg-peer.sh
// (alloc par préfixe, échec propre « pool X.0/24 épuisé ») ; ce compteur
// global ne sert qu'à couper le runaway avant la VM. Les routeurs n'allouent
// que le segment gestion, les fulltunnel le segment B2C, les remote le
// segment remote, les invités le segment invités — le compteur surestime
// donc la pression d'un segment (jamais l'inverse : échec honnête côté VM
// si un segment sature).
const VpnWg0PoolSize = 1012

// DefaultWgVpnMonthlyQuotaGB — N°311 — quota mensuel de trafic par peer VPN
// vendu, en Go (rx+tx confondus), quand la plateforme n'a rien réglé :
// borne constante honnête pour un lancement (50 Go ≈ navigation intensive
// un mois, loin des habitudes d'un revendeur de tickets journaliers) ; le
// plafond PAR FORMULE suivra avec l'éditeur de formules — même doctrine que
// MaxVpnPeersPerAccount. 0 = illimité (pilotable via
// settings.platform_wg_vpn_quota_gb).
const DefaultWgVpnMonthlyQuotaGB = 50

// VpnQuotaMonthKey — N°311 — la clé du mois calendaire UTC courant
// (« 2026-10 ») : la fenêtre de cumul alignée sur le cycle de facturation
// egress OCI, indépendante du fuseau du gérant (la VM facture en UTC).
func VpnQuotaMonthKey(t time.Time) string {
	return t.UTC().Format("2006-01")
}

// VpnPeerSlotsUsed — adresses tunnel réservées, tous registres confondus :
// chaque ligne VpnPeer (pending comprise — le nom est réservé), chaque
// invité (même namespace, N°342) PLUS chaque routeur équipé du tunnel de
// gestion (WgIPv4). Jauge honnête du pool.
func VpnPeerSlotsUsed(db *DB) int {
	used := len(db.VpnPeers) + len(db.VpnGuests)
	for i := range db.Routers {
		if strings.TrimSpace(db.Routers[i].WgIPv4) != "" {
			used++
		}
	}
	return used
}

// FindVpnPeerByName — retrouve un peer par son nom VM exact (N°370,
// cicatrisation : le nom est la clé de réconciliation cloud ↔ wg0 — unicité
// GLOBALE garantie par VpnPeerNameTaken à la création).
func FindVpnPeerByName(db *DB, name string) *VpnPeer {
	if name == "" {
		return nil
	}
	for i := range db.VpnPeers {
		if db.VpnPeers[i].Name == name {
			return &db.VpnPeers[i]
		}
	}
	return nil
}
