// cache.go — N°361 — CACHE RÉSOLVEUR du bouclier DNS : la réponse amont est
// servie de mémoire tant que son TTL le permet. Trois canaux (DoH, DoT,
// UDP/53) partagent UN cache de processus — la même question posée par le
// téléphone du père puis par la tablette du fils ne part qu'une fois vers
// l'amont (1.1.1.1 / 8.8.8.8 / 9.9.9.9) : moins de latence sur un lien 3G
// cher, moins de dépendance aux anycast, et une résistance douce aux pannes
// amont (une réponse encore en cache traverse une coupure de quelques
// secondes sans que l'utilisateur ne voie « pas d'Internet »).
//
// CONTRAT HONNÊTE (ce que le cache ne fait JAMAIS) :
//   - il ne cache que des réponses COMPLÈTES et positives : QR=1, RCODE=0,
//     au moins une réponse, TTL extrait de la section réponse (minimum des
//     enregistrements, OPT type 41 ignoré — son « TTL » est la taille EDNS) ;
//     un NXDOMAIN, un REFUSED, une erreur amont, une troncature (TC) ou un
//     message incompréhensible ne sont JAMAIS mis en mémoire ;
//   - le TTL est borné [30 s ; 6 h] : en dessous, un enregistrement très
//     volatile (bascule CDN) redevient vite vivant ; au-dessus, une erreur de
//     publication d'un éditeur ne survit pas à la journée ;
//   - l'identifiant de transaction est TOUJOURS réécrit avec celui de la
//     question du client (RFC 1035 §4.1.1 : la réponse doit porter l'ID de
//     la requête) — le reste du message est identique pour une même question ;
//   - la clé inclut nom, type, classe implicite (IN), RD et présence d'EDNS
//     dans la question : un client sans EDNS ne reçoit jamais l'OPT d'un
//     autre ;
//   - taille bornée (10 000 entrées, réponse ≤ 4 Ko) : une VM de 1 Go ne
//     devient pas un résolveur-cache sans limite — au-delà, on évicta les
//     entrées expirées puis on refuse de cacher (jamais de débordement) ;
//   - FAIL-OPEN : la moindre erreur de parsing retombe sur le forward pur.
package dnsshield

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"time"
)

// Bornes du cache.
const (
	CacheMinTTL        = 30 * time.Second
	CacheMaxTTL        = 6 * time.Hour
	CacheMaxResponse   = 4096
	DefaultCacheSize   = 10000
	cacheMaxRRsToParse = 512 // une réponse honnête fait < 100 RR ; au-delà : pas de cache
)

// cacheKey — une question normalisée.
type cacheKey struct {
	name  string
	qtype uint16
	rd    bool
	edns  bool
}

// cacheEntry — une réponse positive et sa date de péremption.
type cacheEntry struct {
	resp []byte
	exp  time.Time
}

// Cache — la table (RWMutex : lecture concurrente, écriture exclusive — le
// chemin CHAUD est une lecture ; les écritures sont rares : une par absence).
type Cache struct {
	mu     sync.RWMutex
	m      map[cacheKey]cacheEntry
	max    int
	now    func() time.Time
	hits   uint64
	misses uint64
}

// NewCache — une table de capacité max (> 0 ; sinon la valeur par défaut).
func NewCache(max int) *Cache {
	if max <= 0 {
		max = DefaultCacheSize
	}
	return &Cache{m: make(map[cacheKey]cacheEntry, 1024), max: max, now: time.Now}
}

// defaultCache — LE cache du processus (partagé par les trois canaux).
var defaultCache = NewCache(DefaultCacheSize)

// keyOf — la clé d'une question (EDNS = la question porte une section
// additionnelle non vide — l'OPT est le seul usage réel dans un stub resolver).
func keyOf(q Question, msg []byte) cacheKey {
	edns := false
	if len(msg) >= 12 {
		edns = binary.BigEndian.Uint16(msg[10:12]) > 0
	}
	return cacheKey{name: q.Name, qtype: q.Qtype, rd: q.RD, edns: edns}
}

// Lookup — la réponse en cache si elle existe et vit encore (copie avec l'ID
// du client réécrit). Sinon ok=false (et le compteur d'absences avance).
func (c *Cache) Lookup(q Question, msg []byte) ([]byte, bool) {
	k := keyOf(q, msg)
	c.mu.RLock()
	e, ok := c.m[k]
	c.mu.RUnlock()
	if !ok {
		atomic.AddUint64(&c.misses, 1)
		return nil, false
	}
	if c.now().After(e.exp) {
		c.mu.Lock()
		delete(c.m, k)
		c.mu.Unlock()
		atomic.AddUint64(&c.misses, 1)
		return nil, false
	}
	resp := append([]byte(nil), e.resp...)
	if len(msg) >= 2 && len(resp) >= 2 {
		resp[0], resp[1] = msg[0], msg[1]
	}
	atomic.AddUint64(&c.hits, 1)
	return resp, true
}

// Store — met en mémoire une réponse amont si elle est éligible (positive,
// complète, TTL borné, taille bornée) ; ne fait RIEN sinon (jamais d'erreur
// remontée : le cache est une optimisation, pas un chemin critique).
func (c *Cache) Store(q Question, msg, resp []byte) {
	if len(resp) < 12 || len(resp) > CacheMaxResponse {
		return
	}
	flags := binary.BigEndian.Uint16(resp[2:4])
	if flags&0x8000 == 0 || flags&0x0200 != 0 { // QR=1 requis ; TC=1 → pas de cache
		return
	}
	if resp[3]&0x0F != 0 { // RCODE NOERROR uniquement
		return
	}
	if binary.BigEndian.Uint16(resp[6:8]) == 0 { // au moins une réponse
		return
	}
	ttl, ok := minAnswerTTL(resp)
	if !ok {
		return
	}
	if ttl < uint32(CacheMinTTL/time.Second) {
		ttl = uint32(CacheMinTTL / time.Second)
	}
	if ttl > uint32(CacheMaxTTL/time.Second) {
		ttl = uint32(CacheMaxTTL / time.Second)
	}
	k := keyOf(q, msg)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.m[k]; !exists && len(c.m) >= c.max {
		// Éviction paresseuse : d'abord les périmées ; si la table déborde
		// encore, on refuse de cacher (une entrée refusée coûte un aller-
		// retour amont ; un débordement coûterait la mémoire de la VM).
		now := c.now()
		for kk, ee := range c.m {
			if now.After(ee.exp) {
				delete(c.m, kk)
			}
		}
		if len(c.m) >= c.max {
			return
		}
	}
	c.m[k] = cacheEntry{resp: append([]byte(nil), resp...), exp: c.now().Add(time.Duration(ttl) * time.Second)}
}

// Stats — hits, misses, entrées vivantes (console + statistiques publiques).
func (c *Cache) Stats() (hits, misses uint64, entries int) {
	hits = atomic.LoadUint64(&c.hits)
	misses = atomic.LoadUint64(&c.misses)
	c.mu.RLock()
	entries = len(c.m)
	c.mu.RUnlock()
	return hits, misses, entries
}

// ForwardCached — le forward du produit : cache puis amont. Une question
// incompréhensible part en forward pur (fail-open, doctrine wire.go). Les
// erreurs amont ne sont JAMAIS mises en cache.
func ForwardCached(msg []byte) ([]byte, error) {
	q, err := ParseQuery(msg)
	if err != nil {
		return Forward(msg)
	}
	if resp, ok := defaultCache.Lookup(q, msg); ok {
		return resp, nil
	}
	resp, err := Forward(msg)
	if err != nil {
		return nil, err
	}
	defaultCache.Store(q, msg, resp)
	return resp, nil
}

// CacheStats — l'état du cache du processus.
func CacheStats() (hits, misses uint64, entries int) {
	return defaultCache.Stats()
}

// minAnswerTTL — le plus petit TTL de la section ANSWER (OPT ignoré). Parcours
// du format wire avec pointeurs de compression (RFC 1035 §4.1.4) ; ok=false si
// le message est incohérent — l'appelant ne cache pas.
func minAnswerTTL(msg []byte) (uint32, bool) {
	if len(msg) < 12 {
		return 0, false
	}
	anc := int(binary.BigEndian.Uint16(msg[6:8]))
	if anc == 0 || anc > cacheMaxRRsToParse {
		return 0, false
	}
	off := 12
	// Question : un nom (jamais compressé) + type + classe.
	for {
		if off >= len(msg) {
			return 0, false
		}
		l := msg[off]
		if l&0xC0 == 0xC0 {
			off += 2
			break
		}
		off++
		if l == 0 {
			break
		}
		off += int(l)
	}
	off += 4
	minTTL := ^uint32(0)
	for i := 0; i < anc; i++ {
		// Nom du RR : pointeur ou labels.
		if off >= len(msg) {
			return 0, false
		}
		if msg[off]&0xC0 == 0xC0 {
			off += 2
		} else {
			for {
				if off >= len(msg) {
					return 0, false
				}
				l := msg[off]
				off++
				if l == 0 {
					break
				}
				if l&0xC0 == 0xC0 {
					off++
					break
				}
				off += int(l)
			}
		}
		if off+10 > len(msg) {
			return 0, false
		}
		rtype := binary.BigEndian.Uint16(msg[off : off+2])
		ttl := binary.BigEndian.Uint32(msg[off+4 : off+8])
		rdlen := int(binary.BigEndian.Uint16(msg[off+8 : off+10]))
		if rtype != 41 && ttl < minTTL {
			minTTL = ttl
		}
		off += 10 + rdlen
	}
	if minTTL == ^uint32(0) {
		return 0, false
	}
	return minTTL, true
}
