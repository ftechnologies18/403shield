package dnsshield

import (
	"strings"
	"testing"
	"time"

	"mikcloud/hotspot-api/internal/model"
)

func TestParseHostsFeed(t *testing.T) {
	raw := `# Titre
127.0.0.1 localhost
0.0.0.0 Example.COM
0.0.0.0 a.example.org b.example.org
::1 localhost6
plain.net
bad..domain
0.0.0.0 example.com
`
	got := ParseHostsFeed(strings.NewReader(raw))
	want := []string{"example.com", "a.example.org", "b.example.org", "plain.net"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSubtractDomains(t *testing.T) {
	base := []string{"Ads.com", "tracker.net"}
	list := []string{"ads.com", "keep.org", "tracker.net", "Other.org"}
	got := SubtractDomains(list, base)
	if strings.Join(got, ",") != "keep.org,Other.org" {
		t.Fatalf("got %v", got)
	}
	if got := SubtractDomains(list, nil); len(got) != 4 {
		t.Fatalf("base vide : liste intacte attendue, got %v", got)
	}
}

func TestCategorySetAndListed(t *testing.T) {
	now := time.Now().UTC()
	if n := SetCategorySet("unknown", []string{"x.com"}, now); n != 0 {
		t.Fatalf("catégorie inconnue : 0 attendu, got %d", n)
	}
	if n := SetCategorySet(CategoryAdult, []string{" Xnxx.COM. ", "xnxx.com", "bad domain", "site.org"}, now); n != 2 {
		t.Fatalf("2 noms valides attendus (dédup + invalide écarté), got %d", n)
	}
	if !CategoryListed(CategoryAdult, "xnxx.com") || !CategoryListed(CategoryAdult, "video.XNXX.com.") {
		t.Fatalf("exact et suffixe parent doivent être listés")
	}
	if CategoryListed(CategoryAdult, "notxnxx.com") {
		t.Fatalf("un nom qui CONTIENT la racine sans être un sous-domaine ne doit pas être listé")
	}
	if CategoryListed(CategoryGambling, "xnxx.com") {
		t.Fatalf("les catégories sont distinctes")
	}
	c, at := CategoryStats(CategoryAdult)
	if c != 2 || !at.Equal(now) {
		t.Fatalf("stats attendues 2/%v, got %d/%v", now, c, at)
	}
	// Fail-open : une catégorie jamais chargée ne bloque rien.
	if CategoryListed(CategoryGambling, "anything.org") {
		t.Fatalf("catégorie vide → rien de listé")
	}
}

func TestDecideUsesLiveCategories(t *testing.T) {
	now := time.Now().UTC()
	SetCategorySet(CategoryAdult, []string{"adulte-exemple.net"}, now)
	SetCategorySet(CategoryGambling, []string{"paris-exemple.net"}, now)
	defer func() {
		SetCategorySet(CategoryAdult, nil, now)
		SetCategorySet(CategoryGambling, nil, now)
	}()
	family := &model.DnsProfile{Level: model.DnsLevelFamily}
	if v, why := DecideDetailed(family, "www.adulte-exemple.net", now); v != VerdictBlock || why != ReasonAdult {
		t.Fatalf("family doit bloquer la catégorie adulte vivante, got %d/%s", v, why)
	}
	if v, why := DecideDetailed(family, "paris-exemple.net", now); v != VerdictBlock || why != ReasonGambling {
		t.Fatalf("family doit bloquer la catégorie jeux vivante, got %d/%s", v, why)
	}
	threats := &model.DnsProfile{Level: model.DnsLevelThreats}
	if v, _ := DecideDetailed(threats, "www.adulte-exemple.net", now); v != VerdictAllow {
		t.Fatalf("threats ne bloque PAS les catégories famille, got %d", v)
	}
	off := &model.DnsProfile{Level: model.DnsLevelOff}
	if v, _ := DecideDetailed(off, "www.adulte-exemple.net", now); v != VerdictAllow {
		t.Fatalf("off ne filtre pas, got %d", v)
	}
	// L'allowlist dépasse la catégorie (ordre figé du moteur).
	exempt := &model.DnsProfile{Level: model.DnsLevelFamily, AllowRules: "adulte-exemple.net"}
	if v, _ := DecideDetailed(exempt, "www.adulte-exemple.net", now); v != VerdictAllow {
		t.Fatalf("l'allowlist doit dépasser la catégorie, got %d", v)
	}
}
