package dnsshield

import (
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"
)

// wire helpers — question « name TYPE IN » et réponse « name TYPE IN TTL A ip »
// (pointeur de compression 0xC00C vers la question).
func testQuery(id uint16, name string, qtype uint16, edns bool) []byte {
	b := []byte{byte(id >> 8), byte(id), 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	if edns {
		b[11] = 1 // ARCOUNT=1
	}
	for _, lab := range splitLabels(name) {
		b = append(b, byte(len(lab)))
		b = append(b, lab...)
	}
	b = append(b, 0, byte(qtype>>8), byte(qtype), 0, 1)
	if edns {
		b = append(b, 0, 0, 41, 0x10, 0, 0, 0, 0, 0x04, 0xD0, 0, 0) // OPT, UDP 1232
	}
	return b
}

func testResponse(id uint16, name string, qtype uint16, ttl uint32, rcode byte, ancount int, tc bool, ip net.IP) []byte {
	flags := uint16(0x8180)
	if tc {
		flags |= 0x0200
	}
	b := []byte{byte(id >> 8), byte(id), byte(flags >> 8), byte(flags&0xFF) | rcode, 0, 1, byte(ancount >> 8), byte(ancount), 0, 0, 0, 0}
	for _, lab := range splitLabels(name) {
		b = append(b, byte(len(lab)))
		b = append(b, lab...)
	}
	b = append(b, 0, byte(qtype>>8), byte(qtype), 0, 1)
	for i := 0; i < ancount; i++ {
		b = append(b, 0xC0, 0x0C, byte(qtype>>8), byte(qtype), 0, 1)
		b = binary.BigEndian.AppendUint32(b, ttl)
		b = binary.BigEndian.AppendUint16(b, 4)
		b = append(b, ip.To4()...)
	}
	return b
}

func splitLabels(name string) []string {
	out := []string{}
	cur := ""
	for _, c := range name {
		if c == '.' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(c)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

func TestCacheHitMissAndIDRewrite(t *testing.T) {
	c := NewCache(10)
	now := time.Now().UTC()
	c.now = func() time.Time { return now }
	calls := 0
	orig := Forward
	Forward = func(msg []byte) ([]byte, error) {
		calls++
		return testResponse(binary.BigEndian.Uint16(msg[0:2]), "example.com", 1, 300, 0, 1, false, net.IPv4(1, 2, 3, 4)), nil
	}
	defer func() { Forward = orig }()
	defaultCache = c
	defer func() { defaultCache = NewCache(DefaultCacheSize) }()

	q1 := testQuery(0x1234, "example.com", 1, false)
	r1, err := ForwardCached(q1)
	if err != nil || calls != 1 || binary.BigEndian.Uint16(r1[0:2]) != 0x1234 {
		t.Fatalf("premier passage : forward attendu, got calls=%d err=%v", calls, err)
	}
	q2 := testQuery(0xBEEF, "example.com", 1, false)
	r2, err := ForwardCached(q2)
	if err != nil || calls != 1 {
		t.Fatalf("deuxième passage : cache attendu, got calls=%d err=%v", calls, err)
	}
	if binary.BigEndian.Uint16(r2[0:2]) != 0xBEEF {
		t.Fatalf("l'ID du client doit être réécrit dans la réponse servie")
	}
	// La copie servie ne doit pas aliaser l'entrée du cache.
	r2[5] = 0xFF
	r3, _ := ForwardCached(q2)
	if r3[5] == 0xFF {
		t.Fatalf("la réponse servie doit être une copie indépendante")
	}
	// Type différent → absence ; EDNS différent → absence (jamais l'OPT d'un autre).
	if _, err := ForwardCached(testQuery(1, "example.com", 28, false)); err != nil || calls != 2 {
		t.Fatalf("AAAA doit manquer le cache, calls=%d", calls)
	}
	if _, err := ForwardCached(testQuery(1, "example.com", 1, true)); err != nil || calls != 3 {
		t.Fatalf("une question EDNS doit avoir sa propre clé, calls=%d", calls)
	}
	h, m, n := c.Stats()
	if h != 2 || m != 3 || n != 3 {
		t.Fatalf("stats attendues hits=2 (2e et 3e passage) misses=3 entries=3, got %d/%d/%d", h, m, n)
	}
}

func TestCacheExpiryAndNeverCacheNegatives(t *testing.T) {
	c := NewCache(10)
	now := time.Now().UTC()
	c.now = func() time.Time { return now }
	defaultCache = c
	defer func() { defaultCache = NewCache(DefaultCacheSize) }()
	q := testQuery(7, "ttl.example", 1, false)
	msg := testResponse(7, "ttl.example", 1, 30, 0, 1, false, net.IPv4(1, 1, 1, 1))
	c.Store(ParseQueryOrDie(q), q, msg)
	if _, ok := c.Lookup(ParseQueryOrDie(q), q); !ok {
		t.Fatalf("entrée attendue avant péremption")
	}
	now = now.Add(31 * time.Second)
	if _, ok := c.Lookup(ParseQueryOrDie(q), q); ok {
		t.Fatalf("entrée périmée (TTL 30 s) encore servie")
	}
	// Jamais en cache : NXDOMAIN, REFUSED, zéro réponse, tronqué, trop court.
	for _, bad := range [][]byte{
		testResponse(7, "ttl.example", 1, 300, 3, 0, false, nil),
		testResponse(7, "ttl.example", 1, 300, 5, 0, false, nil),
		testResponse(7, "ttl.example", 1, 300, 0, 0, false, nil),
		testResponse(7, "ttl.example", 1, 300, 0, 1, true, net.IPv4(1, 1, 1, 1)),
		[]byte{1, 2, 3},
	} {
		c.Store(ParseQueryOrDie(q), q, bad)
	}
	if _, _, n := c.Stats(); n != 0 {
		t.Fatalf("aucune réponse négative ne doit être cachée, entries=%d", n)
	}
	// Une erreur amont n'est jamais cachée et remonte telle quelle.
	orig := Forward
	Forward = func([]byte) ([]byte, error) { return nil, errors.New("amont ko") }
	defer func() { Forward = orig }()
	if _, err := ForwardCached(q); err == nil {
		t.Fatalf("l'erreur amont doit remonter")
	}
	// Question incompréhensible → forward pur (fail-open), sans panique.
	called := false
	Forward = func([]byte) ([]byte, error) { called = true; return nil, errors.New("x") }
	_, _ = ForwardCached([]byte{0, 0})
	if !called {
		t.Fatalf("un message invalide doit partir en forward pur")
	}
}

func TestCacheTTLClampAndBounds(t *testing.T) {
	q := testQuery(1, "a.example", 1, false)
	pq := ParseQueryOrDie(q)
	// TTL 1 → plancher 30 s ; TTL 100000 → plafond 6 h.
	c := NewCache(2)
	now := time.Now().UTC()
	c.now = func() time.Time { return now }
	c.Store(pq, q, testResponse(1, "a.example", 1, 1, 0, 1, false, net.IPv4(1, 1, 1, 1)))
	now = now.Add(29 * time.Second)
	if _, ok := c.Lookup(pq, q); !ok {
		t.Fatalf("TTL plancher 30 s attendu")
	}
	c2 := NewCache(2)
	c2.now = func() time.Time { return now }
	c2.Store(pq, q, testResponse(1, "a.example", 1, 100000, 0, 1, false, net.IPv4(1, 1, 1, 1)))
	now = now.Add(5 * time.Hour)
	if _, ok := c2.Lookup(pq, q); !ok {
		t.Fatalf("TTL plafond 6 h : encore vivant à 5 h")
	}
	now = now.Add(2 * time.Hour)
	if _, ok := c2.Lookup(pq, q); ok {
		t.Fatalf("TTL plafond 6 h : périmé à 7 h")
	}
	// Capacité : table pleine d'entrées vivantes → on refuse de cacher, sans
	// débordement ; entrées périmées → évacuées d'abord.
	c3 := NewCache(1)
	c3.now = func() time.Time { return now }
	c3.Store(pq, q, testResponse(1, "a.example", 1, 3600, 0, 1, false, net.IPv4(1, 1, 1, 1)))
	qb := testQuery(1, "b.example", 1, false)
	c3.Store(ParseQueryOrDie(qb), qb, testResponse(1, "b.example", 1, 3600, 0, 1, false, net.IPv4(1, 1, 1, 1)))
	if _, _, n := c3.Stats(); n != 1 {
		t.Fatalf("capacité 1 respectée, entries=%d", n)
	}
	now = now.Add(2 * time.Hour)
	c3.Store(ParseQueryOrDie(qb), qb, testResponse(1, "b.example", 1, 3600, 0, 1, false, net.IPv4(1, 1, 1, 1)))
	if _, _, n := c3.Stats(); n != 1 {
		t.Fatalf("l'entrée périmée doit être évacuée au remplissage, entries=%d", n)
	}
	// Réponse trop grande → jamais en cache.
	c4 := NewCache(5)
	big := testResponse(1, "c.example", 1, 3600, 0, 200, false, net.IPv4(1, 1, 1, 1))
	c4.Store(ParseQueryOrDie(qb), qb, big)
	if _, _, n := c4.Stats(); n != 0 && len(big) > CacheMaxResponse {
		t.Fatalf("une réponse > %d octets ne doit pas être cachée", CacheMaxResponse)
	}
}

// ParseQueryOrDie — le ParseQuery d'un message de test (toujours valide).
func ParseQueryOrDie(msg []byte) Question {
	q, err := ParseQuery(msg)
	if err != nil {
		panic(err)
	}
	return q
}
