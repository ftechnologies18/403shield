// wgmini.go — N°291 — client du mini-service hôte wg-mini (décision D3-a de
// N°289) : la SEULE porte du backend vers wg-peer.sh sur la VM de Marseille.
//
// Pourquoi un mini-service : le backend tourne dans un conteneur distroless
// — il ne peut ni sudo ni toucher /etc/wireguard. wg-mini (unité systemd
// root, même machine, bind 127.0.0.1:4020 — port à réserver au registre,
// conventions §8) expose add/remove/list/conf de wg-peer.sh. Aucune
// traversée réseau publique : le trafic reste dans la boucle locale.
//
// Authentification : HMAC-SHA256("<timestamp>.<body>", WG_MINI_SECRET) — le
// MÊME schéma que les webhooks GeniusPay entrants (X-Webhook-Signature,
// handlers_geniuspay.go), inversé côté émetteur ; wg-mini vérifie en temps
// constant avec une fenêtre d'horloge de ±120 s. Le secret vit dans l'env
// du backend (/etc/mikcloud/env 600 root, conventions §8 — jamais logué,
// jamais commité).
//
// Discipline de tests : wgMiniCallFn est un point d'indirection (les tests
// api le remplacent — AUCUN réseau réel en CI, même discipline que
// sendAccountEmail / deliverNotif / telegramSendFn).
package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"mikcloud/hotspot-api/internal/agent"
	"mikcloud/hotspot-api/internal/model"
)

// wgMiniTimeout — les gestes wg-peer.sh sont locaux (wg syncconf ≈ ms, la
// génération de clés ≈ ms) ; 12 s couvre largement, aligné sur notify.
var wgMiniHTTP = &http.Client{Timeout: 12 * time.Second}

// wgMiniCallFn — point d'indirection pour les tests.
var wgMiniCallFn = wgMiniCall

// wgMiniTarget — URL + secret du mini-service. WG_MINI_URL est optionnel
// (défaut http://127.0.0.1:4020 — le port du registre, décision D3-a) ;
// WG_MINI_SECRET est OBLIGATOIRE (absence = produit explicitement non
// configuré, message orienté exploitant).
func wgMiniTarget() (url, secret string, err error) {
	secret = strings.TrimSpace(os.Getenv("WG_MINI_SECRET"))
	if secret == "" {
		return "", "", errors.New("mini-service wg-mini non configuré (WG_MINI_SECRET absent) — installez-le sur la VM cf. deploy/oracle/wg-mini/README.md")
	}
	url = strings.TrimSpace(os.Getenv("WG_MINI_URL"))
	if url == "" {
		url = "http://127.0.0.1:4020"
	}
	return url, secret, nil
}

// wgMiniCall — un appel signé. Réponse attendue : enveloppe JSON
// {"ok":true,...} ou {"ok":false,"error":"..."} (message humain francophone
// de wg-mini / wg-peer.sh, sans secret).
func wgMiniCall(method, path string, payload any) ([]byte, error) {
	base, secret, err := wgMiniTarget()
	if err != nil {
		return nil, err
	}
	var body []byte
	if payload != nil {
		body, err = json.Marshal(payload)
		if err != nil {
			return nil, err
		}
	}
	ts := time.Now().UTC().Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%d.", ts)
	mac.Write(body)
	req, err := http.NewRequest(method, strings.TrimRight(base, "/")+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-WGMini-Timestamp", strconv.FormatInt(ts, 10))
	req.Header.Set("X-WGMini-Signature", hex.EncodeToString(mac.Sum(nil)))
	resp, err := wgMiniHTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wg-mini injoignable : %w — vérifiez le service systemd wg-mini sur la VM (systemctl status wg-mini)", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("wg-mini : réponse illisible : %w", err)
	}
	var env struct {
		OK    bool   `json:"ok"`
		Error string `json:"error,omitempty"`
	}
	_ = json.Unmarshal(raw, &env)
	if resp.StatusCode != http.StatusOK || !env.OK {
		if env.Error != "" {
			return nil, errors.New(env.Error)
		}
		return nil, fmt.Errorf("wg-mini a répondu %s", resp.Status)
	}
	return raw, nil
}

// wgMiniPeer — une ligne de wg-peer.sh list (réconciliée, D4).
type wgMiniPeer struct {
	Name      string `json:"name"`
	IP        string `json:"ip"`
	Handshake string `json:"handshake"`
	Transfer  string `json:"transfer"`
}

// wgMiniAdd — wg-peer.sh add <name> [kind] : génère clés + conf client
// CÔTÉ VM et renvoie la conf (une seule traversée cloud ; la clé privée
// n'a jamais existé ailleurs). N°312 — kind = forme de produit
// (fulltunnel par défaut | remote : supervision B2B du gérant).
// PREUVE PAR LA CONF (défense en profondeur — jamais de confiance aveugle à
// la version de la VM) : la conf renvoyée est VÉRIFIÉE contre la forme
// demandée. N°313 — remote v4 : « AllowedIPs = 10.8.0.0/24, 10.8.2.0/24 »
// (routeurs du segment gestion + son propre segment remote), SANS
// 0.0.0.0/0 ; fulltunnel → « 0.0.0.0/0 ». Un wg-mini/wg-peer.sh ANTÉRIEUR
// (v3 : remote = « 10.8.0.0/24 » seul ; v2- : full-tunnel systématique)
// rend une conf non conforme : le refus est EXPLICITE (geste exploitant
// ops-wg-mini-install) — jamais un produit en trompe-l'œil.
func wgMiniAdd(name, kind string) (conf, ip string, err error) {
	if kind == "" {
		kind = model.VpnKindFullTunnel
	}
	if kind != model.VpnKindFullTunnel && kind != model.VpnKindRemote {
		return "", "", fmt.Errorf("forme de peer inconnue : %q", kind)
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/add", map[string]string{"name": name, "kind": kind})
	if err != nil {
		return "", "", err
	}
	var env struct {
		Conf string `json:"conf"`
		IP   string `json:"ip"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", "", fmt.Errorf("wg-mini : réponse add illisible : %w", err)
	}
	if strings.TrimSpace(env.Conf) == "" {
		return "", "", errors.New("wg-mini : conf client vide — vérifiez wg-peer.sh sur la VM")
	}
	if kind == model.VpnKindRemote {
		if !strings.Contains(env.Conf, "AllowedIPs = 10.8.0.0/24, 10.8.2.0/24") || strings.Contains(env.Conf, "0.0.0.0/0") {
			return "", "", errors.New("wg-mini/wg-peer.sh antérieur aux segments du pool (N°313) — lancez le workflow ops-wg-mini-install (repose wg-peer.sh v4 + wg-mini v4 puis RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
	} else if !strings.Contains(env.Conf, "0.0.0.0/0") {
		return "", "", errors.New("wg-mini : conf full-tunnel inattendue (AllowedIPs sans 0.0.0.0/0) — vérifiez wg-peer.sh sur la VM")
	}
	return env.Conf, env.IP, nil
}

// wgMiniRemove — wg-peer.sh remove <name> : retire le bloc [Peer] du
// wg0.conf + syncconf à chaud (les autres peers restent intacts) + supprime
// les livrables.
func wgMiniRemove(name string) error {
	_, err := wgMiniCallFn(http.MethodPost, "/v1/remove", map[string]string{"name": name})
	return err
}

// wgMiniConf — relit la conf d'un peer existant (re-livraison D5-a si la
// copie cloud a été perdue — self-healing au premier reveal).
func wgMiniConf(name string) (string, error) {
	raw, err := wgMiniCallFn(http.MethodGet, "/v1/conf?name="+url.QueryEscape(name), nil)
	if err != nil {
		return "", err
	}
	var env struct {
		Conf string `json:"conf"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", fmt.Errorf("wg-mini : réponse conf illisible : %w", err)
	}
	return env.Conf, nil
}

// wgMiniList — wg-peer.sh list (réconciliation cloud ↔ VM, check D4).
func wgMiniList() ([]wgMiniPeer, error) {
	raw, err := wgMiniCallFn(http.MethodGet, "/v1/list", nil)
	if err != nil {
		return nil, err
	}
	var env struct {
		Peers []wgMiniPeer `json:"peers"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("wg-mini : réponse list illisible : %w", err)
	}
	return env.Peers, nil
}

// wgMiniPing — health check (status de la console : dot VM joignable).
func wgMiniPing() error {
	_, err := wgMiniCallFn(http.MethodGet, "/v1/ping", nil)
	return err
}

// wgMiniRouterLivret — N°307 — les 4 valeurs du livret .router.txt retournées
// par /v1/add-router (address, server_pub, psk, endpoint). La PSK et la clé
// publique serveur transittent UNIQUEMENT sur la boucle locale signée HMAC —
// même frontière de confiance que le cat SSH du livret par l'exploitant en
// N°285, sans l'exploitant.
type wgMiniRouterLivret struct {
	Address   string
	ServerPub string
	PSK       string
	Endpoint  string
}

// wgMiniAddRouter — N°307 — wg-peer.sh add-router <name> <pub> : embarque le
// peer ROUTEUR côté VM (la clé publique vient du routeur — générée sur
// l'appareil par wg_keygen, la clé privée ne quitte jamais le routeur),
// alloue l'adresse 10.8.0.N et génère la PSK, puis retourne le livret.
// wg-mini v2 requis (v1 → 404 : message de mise à jour explicite).
func wgMiniAddRouter(name, routerPub string) (wgMiniRouterLivret, error) {
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/add-router", map[string]string{"name": name, "pub": routerPub})
	if err != nil {
		// v1 répond 404 sur la route inconnue : traduire en consigne exploitant.
		if strings.Contains(err.Error(), "404") {
			return wgMiniRouterLivret{}, errors.New("wg-mini v1 détecté sur la VM — mettez à jour wg-mini en v2 pour l'automatisation du renfort (cf. deploy/oracle/wg-mini/README.md, hot upgrade ~1 s)")
		}
		return wgMiniRouterLivret{}, err
	}
	var env struct {
		Address   string `json:"address"`
		ServerPub string `json:"serverPub"`
		PSK       string `json:"psk"`
		Endpoint  string `json:"endpoint"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return wgMiniRouterLivret{}, fmt.Errorf("wg-mini : réponse add-router illisible : %w", err)
	}
	if env.Address == "" || env.ServerPub == "" || env.PSK == "" || env.Endpoint == "" {
		return wgMiniRouterLivret{}, errors.New("wg-mini : livret routeur incomplet — vérifiez wg-peer.sh sur la VM")
	}
	return wgMiniRouterLivret{Address: env.Address, ServerPub: env.ServerPub, PSK: env.PSK, Endpoint: env.Endpoint}, nil
}

// wgMiniConfigured — l'automatisation N°307 du renfort (add-router +
// révocation automatique) n'est active que si le mini-service est configuré
// (WG_MINI_SECRET présent dans l'env du backend). Absent → la voie experte
// N°285 (livret wg-peer.sh collé à la main) reste LA voie, inchangée.
func wgMiniConfigured() bool {
	return strings.TrimSpace(os.Getenv("WG_MINI_SECRET")) != ""
}

// wgMiniSetLan — N°315 (D-B1 brique 2) — wg-peer.sh set-lan <name> <lan> :
// étend l'AllowedIPs du PEER ROUTEUR dans wg0.conf («10.8.0.N/32, <lan>») —
// la VM route le sous-réseau LAN vers ce routeur (cryptokey routing wg0).
// PREUVE PAR LA CONF (discipline v3/v4) : la réponse porte l'AllowedIPs RELU
// dans wg0.conf après le geste (« allowed ») — vérifié ICI aussi (le cidr
// doit y figurer) avant de croire le geste : trois frontières valident
// (cloud avant l'appel, wg-mini après le geste, backend sur la réponse).
// Une VM v4 répond 404 sur la route → consigne exploitant explicite.
func wgMiniSetLan(name, lan string) error {
	if !agent.ValidWgPeerName(name) || strings.HasPrefix(name, "vpn-") {
		return fmt.Errorf("nom de peer routeur invalide : %q", name)
	}
	if !agent.ValidWgLanCIDR(lan) {
		return fmt.Errorf("sous-réseau LAN invalide : %q (/24 privé RFC1918 attendu, hors 10.8.0.0/16)", lan)
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/set-lan", map[string]string{"name": name, "lan": lan})
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return errors.New("wg-mini v4 détecté sur la VM — le LAN étendu exige wg-peer.sh/wg-mini v5 : lancez le workflow ops-wg-mini-install (repose v5 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return err
	}
	var env struct {
		Allowed string `json:"allowed"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return fmt.Errorf("wg-mini : réponse set-lan illisible : %w", err)
	}
	lanPresent := false
	for _, it := range strings.Split(env.Allowed, ",") {
		if strings.TrimSpace(it) == lan {
			lanPresent = true
			break
		}
	}
	if !lanPresent {
		return fmt.Errorf("wg-mini : AllowedIPs relu sans le sous-réseau demandé (%q) — vérifiez wg-peer.sh sur la VM", env.Allowed)
	}
	return nil
}

// wgMiniLanExtend — N°315 — wg-peer.sh lan-extend <name> <lan> : réécrit
// l'AllowedIPs de la CONF CLIENTE d'un peer remote (10.8.0.0/24,
// 10.8.2.0/24, <lan> — autres LAN préservés) et RETOURNE la conf fraîche
// relue côté VM : le cloud remplace sa copie chiffrée par cette vérité — la
// réponse EST la preuve (cidr présent, forme remote intacte, JAMAIS
// 0.0.0.0/0 — vérifié côté VM ET ici, double preuve par la conf).
func wgMiniLanExtend(name, lan string) (conf, ip string, err error) {
	if !agent.ValidWgPeerName(name) {
		return "", "", fmt.Errorf("nom de peer invalide : %q", name)
	}
	if !agent.ValidWgLanCIDR(lan) {
		return "", "", fmt.Errorf("sous-réseau LAN invalide : %q (/24 privé RFC1918 attendu, hors 10.8.0.0/16)", lan)
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/lan-extend", map[string]string{"name": name, "lan": lan})
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return "", "", errors.New("wg-mini v4 détecté sur la VM — le LAN étendu exige wg-peer.sh/wg-mini v5 : lancez le workflow ops-wg-mini-install (repose v5 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return "", "", err
	}
	var env struct {
		Conf string `json:"conf"`
		IP   string `json:"ip"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", "", fmt.Errorf("wg-mini : réponse lan-extend illisible : %w", err)
	}
	if strings.TrimSpace(env.Conf) == "" {
		return "", "", errors.New("wg-mini : conf client vide après extension — vérifiez wg-peer.sh sur la VM")
	}
	if !strings.Contains(env.Conf, "AllowedIPs = 10.8.0.0/24, 10.8.2.0/24") || !strings.Contains(env.Conf, lan) || strings.Contains(env.Conf, "0.0.0.0/0") {
		return "", "", errors.New("wg-mini : conf sans l'extension LAN attendue (forme remote + cidr, jamais 0.0.0.0/0) — vérifiez wg-peer.sh sur la VM")
	}
	return env.Conf, env.IP, nil
}

// wgMiniGuestAdd — N°342 — wg-peer.sh add-guest <name> <host> <ports> :
// pose le peer INVITÉ sur le segment 10.8.3.0/24 et renvoie la conf (une
// seule traversée cloud, clés générées côté VM — même discipline que
// wgMiniAdd). PREUVE PAR LA CONF, TROISIÈME FRONTIÈRE (après wg-mini v6 et
// wg-peer.sh v6) : la ligne AllowedIPs de la conf renvoyée doit être
// EXACTEMENT « <host>/32 » — ni 0.0.0.0/0 (un invité n'a pas de sortie
// Internet), ni un segment (10.8.0.0/24 routeurs, 10.8.2.0/24 appareils Pro
// du compte) : un périmètre élargi est REFUSÉ, jamais un produit en
// trompe-l'œil. Une VM v5 répond 404 sur la route → consigne exploitant
// explicite (ops-wg-mini-install).
func wgMiniGuestAdd(name, host, ports string) (conf, ip string, err error) {
	if !model.ValidVpnPeerName(name) {
		return "", "", fmt.Errorf("nom de peer invalide : %q", name)
	}
	if !model.ValidGuestHostIP(host) {
		return "", "", fmt.Errorf("IP hôte invalide : %q (attendu : l'adresse tunnel 10.8.2.x d'un appareil Pro)", host)
	}
	if !model.ValidGuestPorts(ports) {
		return "", "", fmt.Errorf("ports invalides : %q (1 à 6 ports en csv, ex. 25565 ou 3000,80,443)", ports)
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/guest-add", map[string]string{"name": name, "host": host, "ports": ports})
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return "", "", errors.New("wg-mini v5 détecté sur la VM — l'Accès Invité exige wg-peer.sh/wg-mini v6 : lancez le workflow ops-wg-mini-install (repose v6 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return "", "", err
	}
	var env struct {
		Conf string `json:"conf"`
		IP   string `json:"ip"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", "", fmt.Errorf("wg-mini : réponse guest-add illisible : %w", err)
	}
	if strings.TrimSpace(env.Conf) == "" {
		return "", "", errors.New("wg-mini : conf invité vide — vérifiez wg-peer.sh sur la VM")
	}
	// Preuve par la conf : AllowedIPs = host/32 EXACTEMENT (item unique).
	allowed := ""
	for _, line := range strings.Split(env.Conf, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "AllowedIPs = ") {
			allowed = strings.TrimSpace(strings.TrimPrefix(line, "AllowedIPs = "))
			break
		}
	}
	want := host + "/32"
	if allowed != want {
		return "", "", fmt.Errorf("wg-mini : conf invité non conforme (AllowedIPs = %q, attendu %q) — vérifiez wg-peer.sh sur la VM", allowed, want)
	}
	return env.Conf, env.IP, nil
}

// wgMiniPingFn — indirection pour les tests (même discipline).
var wgMiniPingFn = wgMiniPing

// wgMiniListFn — indirection pour les tests.
var wgMiniListFn = wgMiniList

// wgMiniStatusInfo — N°370 — l'état SERVEUR du tunnel (wg-peer.sh status) :
// l'endpoint servi dans les confs, le nombre de peers embarqués et
// l'empreinte de la clé publique serveur. Statistiques publiques et
// diagnostics ; AUCUN secret dans la réponse (empreinte 12 hex, jamais la
// clé).
type wgMiniStatusInfo struct {
	Endpoint    string
	Peers       int
	ServerPubFp string
	Version     string
}

// wgMiniStatus — GET /v1/status (v7 — une VM v6 répond 404 : consigne
// exploitant explicite, même discipline que les routes v4/v5/v6).
func wgMiniStatus() (wgMiniStatusInfo, error) {
	raw, err := wgMiniCallFn(http.MethodGet, "/v1/status", nil)
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return wgMiniStatusInfo{}, errors.New("wg-mini v6 détecté sur la VM — /v1/status exige la v7 : lancez le workflow ops-wg-mini-install (repose v7 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return wgMiniStatusInfo{}, err
	}
	var env struct {
		Endpoint    string `json:"endpoint"`
		Peers       int    `json:"peers"`
		ServerPubFp string `json:"serverPubFp"`
		Version     string `json:"version"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return wgMiniStatusInfo{}, fmt.Errorf("wg-mini : réponse status illisible : %w", err)
	}
	return wgMiniStatusInfo{Endpoint: env.Endpoint, Peers: env.Peers, ServerPubFp: env.ServerPubFp, Version: env.Version}, nil
}

// confPrivateKey — la ligne PrivateKey d'une conf client (référence à la
// preuve d'import : la clé RÉPONDUE doit être la clé ENVOYÉE — le
// réembarquement préserve les clés clients, jamais une régénération).
func confPrivateKey(conf string) string {
	for _, line := range strings.Split(conf, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "PrivateKey = ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "PrivateKey = "))
		}
	}
	return ""
}

// confAllowedIPs — la ligne AllowedIPs COMPLÈTE d'une conf client (preuve
// d'import : le périmètre RÉPONDU doit être IDENTIQUE à l'envoyé — un item
// ajouté (élargissement) comme retiré (rétrécissement) est un refus ; la
// preuve par le premier item seul laisserait passer « 0.0.0.0/0, ::/0 » →
// « 0.0.0.0/0, ::/0, <LAN d'un autre> »).
func confAllowedIPs(conf string) string {
	for _, line := range strings.Split(conf, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "AllowedIPs = ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "AllowedIPs = "))
		}
	}
	return ""
}

// confFirstAllowed — le premier item AllowedIPs d'une conf client (preuve
// INVITÉ : l'hôte /32 EXACTement en tête — même discipline que guest-add).
func confFirstAllowed(conf string) string {
	v := confAllowedIPs(conf)
	if i := strings.Index(v, ","); i > 0 {
		v = strings.TrimSpace(v[:i])
	}
	return v
}

// wgMiniImport — N°370 — POST /v1/import : RÉEMBARQUE un peer client EXISTANT
// depuis sa conf stockée (migration de VM — les clés clients sont
// PRÉSERVÉES : la clé privée arrive sur la boucle locale signée HMAC, même
// frontière de confiance que add qui la fait sortir au provisionnement).
// PREUVE PAR LA CONF (discipline v3/v4/lan-extend) : la conf RÉPONDUE doit
// (1) porter la MÊME PrivateKey que celle envoyée, (2) un Endpoint
// présent, (3) le MÊME premier item AllowedIPs — le périmètre du produit
// n'est jamais élargi par un réembarquement.
func wgMiniImport(name, conf string) (string, string, error) {
	if !model.ValidVpnPeerName(name) {
		return "", "", fmt.Errorf("nom de peer invalide : %q", name)
	}
	want := confPrivateKey(conf)
	if want == "" {
		return "", "", errors.New("conf stockée sans PrivateKey — réembarquement impossible (le peer doit être recréé)")
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/import", map[string]string{"name": name, "conf": conf})
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return "", "", errors.New("wg-mini v6 détecté sur la VM — l'import exige wg-peer.sh/wg-mini v7 : lancez le workflow ops-wg-mini-install (repose v7 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return "", "", err
	}
	var env struct {
		Conf string `json:"conf"`
		IP   string `json:"ip"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", "", fmt.Errorf("wg-mini : réponse import illisible : %w", err)
	}
	if strings.TrimSpace(env.Conf) == "" {
		return "", "", errors.New("wg-mini : conf vide après import — vérifiez wg-peer.sh sur la VM")
	}
	if got := confPrivateKey(env.Conf); got != want {
		return "", "", errors.New("wg-mini : conf répondue avec une AUTRE clé privée — import refusé (réembarquement = clés clients préservées, jamais une régénération)")
	}
	if !strings.Contains(env.Conf, "Endpoint = ") || strings.Contains(env.Conf, "Endpoint = :51820") {
		return "", "", errors.New("wg-mini : conf répondue sans endpoint — posez wg-peer.sh reip <ip-public> sur la VM")
	}
	if first := confAllowedIPs(conf); first != "" && confAllowedIPs(env.Conf) != first {
		return "", "", fmt.Errorf("wg-mini : périmètre modifié par l'import (%q → %q) — refusé", first, confAllowedIPs(env.Conf))
	}
	return env.Conf, env.IP, nil
}

// wgMiniImportGuest — N°370 — POST /v1/import avec les champs INVITÉ :
// réembarque un peer invité depuis sa conf stockée ET reconstruit le
// pin-hole (sidecar .guest + chaîne mikcloud-guests — la mémoire des
// pin-holes vit côté VM, elle a péri avec l'ancienne VM). PREUVE : la conf
// répondue porte le MÊME PrivateKey ET l'hôte en premier AllowedIPs
// (identique à l'entrée — un périmètre élargi est REFUSÉ).
func wgMiniImportGuest(name, conf, host, ports string) (string, string, error) {
	if !model.ValidVpnPeerName(name) {
		return "", "", fmt.Errorf("nom de peer invalide : %q", name)
	}
	if !model.ValidGuestHostIP(host) {
		return "", "", fmt.Errorf("IP hôte invalide : %q", host)
	}
	if !model.ValidGuestPorts(ports) {
		return "", "", fmt.Errorf("ports invalides : %q", ports)
	}
	want := confPrivateKey(conf)
	if want == "" {
		return "", "", errors.New("conf stockée sans PrivateKey — réembarquement impossible")
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/import", map[string]string{
		"name": name, "conf": conf, "guestHost": host, "guestPorts": ports,
	})
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return "", "", errors.New("wg-mini v6 détecté sur la VM — l'import exige wg-peer.sh/wg-mini v7 : lancez le workflow ops-wg-mini-install (repose v7 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return "", "", err
	}
	var env struct {
		Conf string `json:"conf"`
		IP   string `json:"ip"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return "", "", fmt.Errorf("wg-mini : réponse import (invité) illisible : %w", err)
	}
	if strings.TrimSpace(env.Conf) == "" {
		return "", "", errors.New("wg-mini : conf invité vide après import — vérifiez wg-peer.sh sur la VM")
	}
	if got := confPrivateKey(env.Conf); got != want {
		return "", "", errors.New("wg-mini : conf répondue avec une AUTRE clé privée — import refusé")
	}
	if wantAllowed := host + "/32"; confFirstAllowed(env.Conf) != wantAllowed {
		return "", "", fmt.Errorf("wg-mini : conf invité non conforme après import (AllowedIPs = %q, attendu %q)", confFirstAllowed(env.Conf), wantAllowed)
	}
	return env.Conf, env.IP, nil
}

// wgMiniImportRouter — N°370 — POST /v1/import-router : RÉEMBARQUE un peer
// ROUTEUR depuis le matériel public du cloud (WgPub — la clé privée vit
// SUR le routeur et n'a jamais quitté l'appareil — + WgPSK + WgIPv4). Le
// livret répondu doit porter l'adresse demandée (preuve par le livret,
// discipline add-router N°307).
func wgMiniImportRouter(name, pub, psk, ip string) (wgMiniRouterLivret, error) {
	if !agent.ValidWgPeerName(name) {
		return wgMiniRouterLivret{}, fmt.Errorf("nom de peer routeur invalide : %q", name)
	}
	raw, err := wgMiniCallFn(http.MethodPost, "/v1/import-router", map[string]string{"name": name, "pub": pub, "psk": psk, "ip": ip})
	if err != nil {
		if strings.Contains(err.Error(), "404") {
			return wgMiniRouterLivret{}, errors.New("wg-mini v6 détecté sur la VM — l'import routeur exige wg-peer.sh/wg-mini v7 : lancez le workflow ops-wg-mini-install (repose v7 + RESTART, ~2 min — cf. deploy/oracle/wg-mini/README.md)")
		}
		return wgMiniRouterLivret{}, err
	}
	var env struct {
		Address   string `json:"address"`
		ServerPub string `json:"serverPub"`
		PSK       string `json:"psk"`
		Endpoint  string `json:"endpoint"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return wgMiniRouterLivret{}, fmt.Errorf("wg-mini : réponse import-router illisible : %w", err)
	}
	if env.Address == "" || env.ServerPub == "" || env.PSK == "" || env.Endpoint == "" {
		return wgMiniRouterLivret{}, errors.New("wg-mini : livret routeur incomplet après import — vérifiez wg-peer.sh sur la VM")
	}
	if env.Address != ip {
		return wgMiniRouterLivret{}, fmt.Errorf("wg-mini : livret répond avec l'adresse %q (attendu %q) — vérifiez wg-peer.sh sur la VM", env.Address, ip)
	}
	return wgMiniRouterLivret{Address: env.Address, ServerPub: env.ServerPub, PSK: env.PSK, Endpoint: env.Endpoint}, nil
}

// wgMiniStatusFn / wgMiniImportFn / wgMiniImportRouterFn /
// wgMiniImportGuestFn — indirections pour les tests (même discipline que le
// bloc historique).
var (
	wgMiniStatusFn       = wgMiniStatus
	wgMiniImportFn       = wgMiniImport
	wgMiniImportRouterFn = wgMiniImportRouter
	wgMiniImportGuestFn  = wgMiniImportGuest
)

// wgMiniAddFn / wgMiniRemoveFn / wgMiniConfFn / wgMiniAddRouterFn /
// wgMiniSetLanFn / wgMiniLanExtendFn / wgMiniGuestAddFn — indirections pour
// les tests.
var (
	wgMiniAddFn       = wgMiniAdd
	wgMiniRemoveFn    = wgMiniRemove
	wgMiniConfFn      = wgMiniConf
	wgMiniAddRouterFn = wgMiniAddRouter
	wgMiniSetLanFn    = wgMiniSetLan
	wgMiniLanExtendFn = wgMiniLanExtend
	wgMiniGuestAddFn  = wgMiniGuestAdd
)
