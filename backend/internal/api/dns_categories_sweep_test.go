// dns_categories_sweep_test.go — N°359 — tests du balayage des catégories :
// AUCUN réseau (dnsThreatFetchFn stubbé), la soustraction base − alternate,
// le fail-open (tous les flux en échec → l'agrégat précédent reste servi),
// et le rapport d'agrégat N°363 (dnsProfileReport est pur).
package api

import (
	"errors"
	"testing"
	"time"

	"mikcloud/hotspot-api/internal/dnsshield"
	"mikcloud/hotspot-api/internal/model"
)

func dnsCategoriesReset(t *testing.T) {
	t.Helper()
	now := time.Now().UTC()
	dnsshield.SetCategorySet(dnsshield.CategoryAdult, nil, now)
	dnsshield.SetCategorySet(dnsshield.CategoryGambling, nil, now)
	old := dnsThreatFetchFn
	t.Cleanup(func() {
		dnsThreatFetchFn = old
		dnsshield.SetCategorySet(dnsshield.CategoryAdult, nil, now)
		dnsshield.SetCategorySet(dnsshield.CategoryGambling, nil, now)
	})
}

func TestDnsCategoriesSweepSubtractsBase(t *testing.T) {
	a, _ := newTunnelTest(t)
	dnsCategoriesReset(t)
	t.Setenv("DNS_SHIELD_BASE_FEEDS", "https://base.test/hosts")
	t.Setenv("DNS_SHIELD_ADULT_FEEDS", "https://adult.test/hosts")
	t.Setenv("DNS_SHIELD_GAMBLING_FEEDS", "https://gambling.test/hosts")
	dnsThreatFetchFn = func(url string) ([]byte, error) {
		switch url {
		case "https://base.test/hosts":
			return []byte("# base\n0.0.0.0 ads.example\n127.0.0.1 tracker.example\n"), nil
		case "https://adult.test/hosts":
			return []byte("0.0.0.0 ads.example\n0.0.0.0 adult.example\n127.0.0.1 tracker.example www.adult2.example\n"), nil
		case "https://gambling.test/hosts":
			return []byte("0.0.0.0 ads.example\n0.0.0.0 bet.example\n"), nil
		}
		return nil, errors.New("inconnu (test)")
	}
	adult, gambling, ok := a.RunDnsCategoriesSweep()
	if !ok {
		t.Fatalf("passage déclaré en échec")
	}
	if adult != 2 || gambling != 1 {
		t.Fatalf("adulte=2 (adult.example, www.adult2.example) et jeux=1 attendus après soustraction de la base, got %d/%d", adult, gambling)
	}
	if dnsshield.CategoryListed(dnsshield.CategoryAdult, "ads.example") || dnsshield.CategoryListed(dnsshield.CategoryAdult, "tracker.example") {
		t.Fatalf("la publicité de la base ne doit PAS rejoindre la catégorie adulte")
	}
	if !dnsshield.CategoryListed(dnsshield.CategoryAdult, "adult.example") || !dnsshield.CategoryListed(dnsshield.CategoryAdult, "x.www.adult2.example") {
		t.Fatalf("les noms de l'alternate, moins la base, doivent être listés (avec leurs sous-domaines)")
	}
	if !dnsshield.CategoryListed(dnsshield.CategoryGambling, "bet.example") {
		t.Fatalf("la catégorie jeux doit être publiée")
	}
}

func TestDnsCategoriesSweepFailOpen(t *testing.T) {
	a, _ := newTunnelTest(t)
	dnsCategoriesReset(t)
	now := time.Now().UTC()
	dnsshield.SetCategorySet(dnsshield.CategoryAdult, []string{"ancien.example"}, now)
	t.Setenv("DNS_SHIELD_BASE_FEEDS", "https://base.test/hosts")
	t.Setenv("DNS_SHIELD_ADULT_FEEDS", "https://adult.test/hosts")
	t.Setenv("DNS_SHIELD_GAMBLING_FEEDS", "https://gambling.test/hosts")
	dnsThreatFetchFn = func(string) ([]byte, error) { return nil, errors.New("réseau ko (test)") }
	adult, gambling, _ := a.RunDnsCategoriesSweep()
	if adult != -1 || gambling != -1 {
		t.Fatalf("tous flux en échec → -1 attendu, got %d/%d", adult, gambling)
	}
	if !dnsshield.CategoryListed(dnsshield.CategoryAdult, "ancien.example") {
		t.Fatalf("fail-open : l'agrégat précédent doit rester servi")
	}
	// Base en échec mais alternate OK → catégorie publiée SANS soustraction
	// (comportement historique des listes : mieux vaut trop bloquer que rien).
	dnsThreatFetchFn = func(url string) ([]byte, error) {
		if url == "https://adult.test/hosts" {
			return []byte("0.0.0.0 ads.example\n0.0.0.0 adult.example\n"), nil
		}
		return nil, errors.New("ko")
	}
	adult, _, _ = a.RunDnsCategoriesSweep()
	if adult != 2 {
		t.Fatalf("base absente : l'alternate est pris tel quel (2 noms), got %d", adult)
	}
}

func TestDnsProfileReportAggregates(t *testing.T) {
	now := time.Now().UTC()
	db := &model.DB{DnsProfiles: []model.DnsProfile{{ID: "dp-1", Name: "Tablette", Level: model.DnsLevelFamily, Status: model.DnsProfileActive}}}
	mk := func(d, action string, ago int) model.DnsEvent {
		return model.DnsEvent{ID: "de-" + d + action, ProfileID: "dp-1", Domain: d, Action: action,
			CreatedAt: now.AddDate(0, 0, -ago).Format(time.RFC3339)}
	}
	db.DnsEvents = []model.DnsEvent{
		mk("a.example", model.DnsEventBlocked, 0), mk("a.example", model.DnsEventBlocked, 0),
		mk("b.example", model.DnsEventLookalike, 1), mk("c.example", model.DnsEventCurfew, 2),
		mk("old.example", model.DnsEventBlocked, 40), // hors fenêtre 30 j
		{ID: "de-x", ProfileID: "dp-2", Domain: "other.example", Action: model.DnsEventBlocked, CreatedAt: now.Format(time.RFC3339)},
	}
	rep := dnsProfileReport(db, &db.DnsProfiles[0], 30, now)
	if rep["total"].(int) != 4 {
		t.Fatalf("4 événements dans la fenêtre attendus, got %d", rep["total"])
	}
	byAction := rep["byAction"].(map[string]int)
	if byAction[model.DnsEventBlocked] != 2 || byAction[model.DnsEventLookalike] != 1 || byAction[model.DnsEventCurfew] != 1 {
		t.Fatalf("totaux par action attendus 2/1/1, got %v", byAction)
	}
	top := rep["topDomains"].([]dnsReportDomain)
	if len(top) != 3 || top[0].Domain != "a.example" || top[0].Count != 2 {
		t.Fatalf("top domaines attendu [a.example×2, b, c], got %+v", top)
	}
	perDay := rep["perDay"].([]map[string]any)
	if len(perDay) != 30 || perDay[29]["count"].(int) != 2 {
		t.Fatalf("30 jours attendus, 2 blocages aujourd'hui, got %d jours / %+v", len(perDay), perDay[29])
	}
}
