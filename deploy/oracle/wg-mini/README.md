# wg-mini — passerelle locale WireGuard de MikCloud (N°291 v2 : N°307, v3 : N°312, v4 : N°313, v5 : N°315, v6 : N°342, v7 : N°370)

Le backend MikCloud tourne dans un conteneur distroless : il ne peut ni
`sudo` ni toucher `/etc/wireguard`. **wg-mini** est une unité systemd ROOT
sur la MÊME VM qui expose les gestes de `wg-peer.sh` au backend, en boucle
locale exclusivement (127.0.0.1:4020 — **port à réserver au registre**,
conventions §8). C'est la brique qui rend le VPN WireGuard **vendable**
depuis la console (chantier ⑦ de N°289) et, depuis la v2 (N°307), le
tunnel de renfort des routeurs **100 % automatique** (zéro valeur
technique à saisir par le gérant).

| Endpoint | Rôle | wg-peer.sh |
|---|---|---|
| `POST /v1/add {"name":"vpn-…","kind":"fulltunnel\|remote"}` | génère clés + conf client CÔTÉ VM (v3 : **kind optionnel** ; v4 : remote = segments `10.8.0.0/24, 10.8.2.0/24` — preuve par la conf côté backend) | `add <nom> [forme]` |
| `POST /v1/add-router {"name":"r-…","pub":"…="}` | **v2** : embarque le peer ROUTEUR (clé publique fournie par le routeur) et retourne le livret (address/server_pub/psk/endpoint) | `add-router <nom> <pub>` |
| `POST /v1/remove {"name":"vpn-…\|r-…"}` | retire le peer (B2C **ou** routeur — révocation auto au démontage), syncconf à chaud | `remove <nom>` |
| `POST /v1/set-lan {"name":"r-…","lan":"192.168.88.0/24"}` | **v5 (N°315, D-B1 brique 2)** : étend l'AllowedIPs du PEER ROUTEUR dans wg0.conf (la VM route le LAN vers ce routeur) — preuve par la conf RELUE (`allowed` renvoyé, cidr vérifié) | `set-lan <nom> <cidr>` |
| `POST /v1/lan-extend {"name":"vpn-…","lan":"192.168.88.0/24"}` | **v5 (N°315)** : étend la CONF CLIENTE d'un peer remote (`AllowedIPs = 10.8.0.0/24, 10.8.2.0/24, <lan>`) et renvoie la conf FRAÎCHE intégrale (le backend remplace sa copie chiffrée) | `lan-extend <nom> <cidr>` |
| `GET /v1/conf?name=vpn-…` | relit une conf (re-livraison) | — (cat 600 root) |
| `GET /v1/list` | réconciliation cloud ↔ VM (check D4) | `list` |
| `POST /v1/import {"name":"vpn-…","conf":"…","guestHost":"","guestPorts":""}` | **v7 (N°370)** : RÉEMBARQUE un peer client depuis sa conf stockée (cicatrisation après migration de VM — clés clients PRÉSERVÉES, conf répondue normalisée : endpoint + clé serveur courants ; preuve par la conf côté backend) ; `guestHost`+`guestPorts` reconstruisent le pin-hole invité | `import <nom> [host ports]` (conf sur STDIN) |
| `POST /v1/import-router {"name":"r-…","pub":"…=","psk":"…=","ip":"10.8.0.N"}` | **v7 (N°370)** : RÉEMBARQUE un peer ROUTEUR depuis le matériel public du cloud (la clé privée du routeur vit SUR le routeur) — livret régénéré (endpoint/clé serveur courants) | `import-router <nom> <pub> <psk> <ip>` |
| `GET /v1/status` | **v7 (N°370)** : état SERVEUR (endpoint servi, peers embarqués, empreinte SHA256 12 hex de la clé publique) — matière des statistiques publiques anonymes | `status` |
| `GET /v1/ping` | santé (dot console, version) | — |

Tout est signé **HMAC-SHA256** (`X-WGMini-Timestamp` + `X-WGMini-Signature`
sur `<ts>.<body>`, fenêtre ±120 s, comparaison temps constant) — le même
schéma que les webhooks GeniusPay du backend, inversé. Les peers `vpn-*`
restent réservés au B2C ; les peers ROUTEURS (tunnel de gestion N°285)
arrivent via `/v1/add-router` **sans** préfixe `vpn-` (espaces de noms
distincts, `remove` accepte les deux).


## v5 (N°315) — Accès Pro / LAN étendu (design D-B1)

Deux routes nouvelles pour les briques 2 et 3 du design D-B1 :

- `POST /v1/set-lan` : wg-peer.sh `set-lan` étend l'AllowedIPs du **peer
  ROUTEUR** dans wg0.conf (« 10.8.0.N/32, <lan> ») — la VM route le
  sous-réseau LAN vers ce routeur (cryptokey routing). Collision refusée
  (un préfixe = un routeur), tout `10.8.0.0/16` interdit, /24 privé
  RFC1918 exigé — validé aux TROIS frontières (cloud, mini, script).
- `POST /v1/lan-extend` : wg-peer.sh `lan-extend` réécrit l'AllowedIPs de
  la **conf cliente** d'un peer remote (les deux segments + le LAN, les
  autres LAN déjà étendus préservés) puis la conf fraîche est RELUE et
  renvoyée INTEGRALEMENT — le backend remplace sa copie chiffrée par cette
  vérité VM (preuve par la conf, discipline v3/v4).

Un wg-mini v4 répond 404 sur ces routes : le backend traduit en consigne
exploitant (workflow `ops-wg-mini-install`, hot upgrade ~1 s).

## v3 (N°312) — forme « remote » : l'accès distant du gérant

`/v1/add` accepte un champ `kind` **optionnel** (`fulltunnel` par défaut — tout
backend et tout appel antérieur fonctionne à l'identique). `remote` génère une
conf client `AllowedIPs = 10.8.0.0/24` (le sous-réseau tunnel UNIQUEMENT :
le gérant supervise SES routeurs par leur IP `10.8.0.M` — Winbox/API/SSH —
sans DNS via le tunnel). L'élargissement `allowed-address` du peer serveur
CÔTÉ ROUTEUR est piloté par le cloud (payload `allowedSources` de `wg_setup`,
par compte, paresseux) — rien à faire côté VM.

**IMPORTANT — la preuve par la conf** : un `wg-peer.sh` antérieur IGNORE le
3e argument et rend une conf full-tunnel (`0.0.0.0/0`). Le backend N°312
vérifie la conf renvoyée (`AllowedIPs = 10.8.0.0/24` attendu pour `remote`)
et REFUSE + nettoie sinon — un `ops-wg-mini-install` (qui repose wg-peer.sh
ET le binaire, puis RESTART et prouve la version) est alors requis. Jamais de
produit en trompe-l'œil.

## v2 (N°307) — automatisation du renfort routeur

Avant : le gérant devait coller 4 valeurs techniques (adresse, clé serveur,
PSK, endpoint) lues dans un livret SSH par l'exploitant — rédhibitoire sans
notion réseau. Depuis la v2 + backend N°307 : le rapport de `wg_keygen`
enchaîne tout seul — `/v1/add-router` embarque le peer sur le wg0, le livret
est consommé par le backend et `wg_setup` part au routeur sur le canal agent
TLS (≤ 45 s par étape). Au démontage, `/v1/remove` révoque le peer serveur
automatiquement.

**IMPORTANT — ordre de mise à jour** : déployez d'abord cette v2 sur la VM
(hot upgrade ci-dessous, ~1 s), le backend N°307 dégrade proprement tant
qu'il voit un v1 (message « mettez à jour wg-mini en v2 » côté console,
voie experte wg-params inchangée). Vérification :

```bash
curl -s http://127.0.0.1:4020/v1/ping   # 401 attendu SANS signature
# avec signature : {"ok":true,"service":"wg-mini","version":"v5"}
```

## Installation (recette §8, ~10 minutes)

```bash
# 1. Compiler (sur la VM ou en cross depuis n'importe où)
cd wg-mini && GOOS=linux GOARCH=amd64 go build -o wg-mini .
#    puis poser le binaire :
sudo install -m 755 wg-mini /usr/local/bin/wg-mini

# 2. Le secret (64 hex) — JAMAIS dans un chat, un log ou un commit
sudo install -d -m 700 /etc/mikcloud
sudo sh -c 'umask 077 && printf "WG_MINI_SECRET=%s\n" "$(openssl rand -hex 32)" > /etc/mikcloud/wg-mini.env'
sudo chmod 600 /etc/mikcloud/wg-mini.env
#    REPRENDRE LA MÊME VALEUR dans l'env du backend (WG_MINI_SECRET,
#    cf. deploy/oracle/env.example) — c'est le partage de secret HMAC.

# 3. Unité systemd
sudo install -m 644 wg-mini.service /etc/systemd/system/wg-mini.service
sudo systemctl daemon-reload && sudo systemctl enable --now wg-mini

# 4. Vérifications de santé
systemctl status wg-mini --no-pager
ss -ltnp | rg 4020            # doit être 127.0.0.1:4020 UNIQUEMENT
curl -s http://127.0.0.1:4020/v1/ping   # 401 attendu SANS signature
journalctl -u wg-mini -n 20 --no-pager
```

### Smoke test bout en bout (optionnel, avec la clé du backend)

```bash
S=$(sudo grep -oP '(?<=WG_MINI_SECRET=).*' /etc/mikcloud/wg-mini.env)
TS=$(date +%s); BODY='{"name":"vpn-smoketest"}'
SIG=$(printf '%s.%s' "$TS" "$BODY" | openssl dgst -sha256 -hmac "$S" -hex | sed 's/^.* //')
curl -s -X POST http://127.0.0.1:4020/v1/add -H "Content-Type: application/json" \
     -H "X-WGMini-Timestamp: $TS" -H "X-WGMini-Signature: $SIG" -d "$BODY" | head -c 300
# puis le ménage (même signature sur /v1/remove) — NE PAS coller la conf nulle part
```

## Mise à jour (hot upgrade)

`wg-mini` n'engendre AUCUNE re-dépense. **Voie recommandée (N°308)** : le
workflow `ops-wg-mini-install` du dépôt (GitHub → Actions → Run workflow,
branche main, ~2 min de run) — il reconstruit depuis main, pose le binaire,
**RESTART le service** et **PROUVE la version** par un ping signé
(`{"version":"v5"}` attendu — run ROUGE sinon). Il repose AUSSI
`/opt/wireguard/wg-peer.sh` depuis `deploy/oracle/wg-peer.sh` (v5 : 3e/4e
argument de `add`) — les deux briques montent ensemble, même run.

⚠️ Piège documenté (N°308) : un simple `systemctl enable --now` ne
redémarre PAS un service déjà actif — poser le binaire v5 sans restart
laisse le processus v2 répondre depuis son inode orphelin (tout semble
vert, la voie royale reste éteinte). La preuve de version signée est LE
juge de paix : le ping SANS signature (401) ne dit rien de la version.

Voie manuelle (SSH, équivalente) : recompiler → `sudo install -m 755
wg-mini /usr/local/bin/wg-mini && sudo systemctl restart wg-mini` (~1 s),
puis vérifier le ping signé :

```bash
S=$(sudo grep -oP '(?<=WG_MINI_SECRET=).*' /etc/mikcloud/wg-mini.env)
TS=$(date +%s)
SIG=$(printf '%s.%s' "$TS" '' | openssl dgst -sha256 -hmac "$S" -hex | sed 's/^.* //')
curl -s -H "X-WGMini-Timestamp: $TS" -H "X-WGMini-Signature: $SIG" \
     http://127.0.0.1:4020/v1/ping   # → {"ok":true,"service":"wg-mini","version":"v5"}
```

`wg-peer.sh` reste re-posé à chaque dispatch ops (discipline §9 inchangée) :
wg-mini appelle TOUJOURS le script disque, jamais une copie figée.

## Rollback

`sudo systemctl disable --now wg-mini` : la console affiche « VM injoignable »
(dot rouge + messages `wg_mini_error`), les peers EXISTANTS du wg0 continuent
de router (aucun état destructif), la création/révocation est suspendue.
Aucun rollback du backend n'est requis (le backend dégrade proprement).

## Registre des ports (à tenir à jour — cf. HANDOFF-INSTALL-BACKEND.md)

| Port | Service | Notes |
|---|---|---|
| **4020/tcp (127.0.0.1)** | **wg-mini** | unité systemd root, env-file 600 root, MemoryMax 100M |

## Garde-fous intégrés

- bind 127.0.0.1 uniquement — testable : `ss -ltnp | rg 4020` ;
- HMAC obligatoire sur TOUT endpoint (ping inclus) ;
- regex de nom stricte côté mini ET côté cloud (`vpn-*` B2C sur /add, SANS
  préfixe sur /add-router, /remove accepte les deux) — exec sans shell ;
- clé publique routeur re-validée par la même regex que wg-peer.sh ;
- confs et livrets jamais logués (logs = op + nom + durée + statut) ;
- timeouts script 20 s / client 10 s (backend), corps ≤ 8 Ko ;
- `MemoryMax=100M` + `CPUQuota=20%` face au PostgreSQL primaire (§8.4).
