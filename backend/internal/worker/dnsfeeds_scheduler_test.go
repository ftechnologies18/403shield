// dnsfeeds_scheduler_test.go — N°368 — tests du planificateur `dns.feeds` :
// décision pure du tick, payload références-seulement (la clé URLhaus ne
// traverse JAMAIS la file), publication de l'état persisté vers les agrégats
// atomiques du résolveur. Aucune infrastructure (store factice).
package worker

import (
	"context"
	"strings"
	"testing"
	"time"

	"mikcloud/hotspot-api/internal/dnsshield"
	"mikcloud/hotspot-api/internal/store"
)

// fakeFeedsStore — un JobsStore factice + une table dns_feed_state en main.
type fakeFeedsStore struct {
	fakeJobsStore
	rows    []store.DnsFeedState
	listErr bool
}

// ListDnsFeedState — la table en main (erreur pilotable par le test).
func (f *fakeFeedsStore) ListDnsFeedState(_ context.Context) ([]store.DnsFeedState, error) {
	if f.listErr {
		return nil, errString("lecture impossible (test)")
	}
	return f.rows, nil
}

// errString — mini-helper d'erreur littérale.
type errString string

func (e errString) Error() string { return string(e) }

func TestDnsFeedsTickDecision(t *testing.T) {
	cfg := DnsFeedsConfig{Interval: 6 * time.Hour}
	now := time.Now()
	publish := now.Add(-3 * time.Hour)
	// Un job en vol est TOUJOURS observé (jamais d'enfilage concurrent).
	if got := dnsFeedsTickDecision(true, publish, now, 0, cfg); got != dnsFeedsObserve {
		t.Fatalf("en vol : observe attendu, got %s", got)
	}
	// Intervalle NON échu + file vide : attente.
	if got := dnsFeedsTickDecision(false, publish, now, 0, cfg); got != dnsFeedsWait {
		t.Fatalf("intervalle non échu : wait attendu, got %s", got)
	}
	// Intervalle échu mais file occupée (pending du worker) : anti-empilement.
	if got := dnsFeedsTickDecision(false, now.Add(-7*time.Hour), now, 1, cfg); got != dnsFeedsWait {
		t.Fatalf("file occupée : wait attendu, got %s", got)
	}
	// Intervalle échu + file vide : enfilage.
	if got := dnsFeedsTickDecision(false, now.Add(-7*time.Hour), now, 0, cfg); got != dnsFeedsEnqueue {
		t.Fatalf("échu + vide : enqueue attendu, got %s", got)
	}
}

func TestDnsFeedsPayloadNeverCarriesSecrets(t *testing.T) {
	t.Setenv("URLHAUS_AUTH_KEY", "cle-secrete-123")
	t.Setenv("DNS_SHIELD_THREAT_FEEDS",
		"https://urlhaus-api.abuse.ch/v2/files/exports/cle-secrete-123/recent.csv,https://openphish.com/feed.txt")
	t.Setenv("DNS_SHIELD_ADULT_FEEDS", "https://adult.example/hosts")
	t.Setenv("DNS_SHIELD_BASE_FEEDS", "https://base.example/hosts")
	raw := dnsFeedsPayload()
	if raw["version"] != dnsFeedsVersion {
		t.Fatalf("version %d attendue, got %v", dnsFeedsVersion, raw["version"])
	}
	kinds := raw["kinds"].([]map[string]any)
	if len(kinds) != 3 {
		t.Fatalf("3 genres attendus (threats/adult/gambling), got %d", len(kinds))
	}
	// Le genre menaces : l'export authentifié est FILTRÉ (le worker le
	// reconstruit depuis SON env) ; les URLs publiques restent.
	threats := kinds[0]
	if threats["kind"] != "threats" {
		t.Fatalf("premier genre = threats attendu, got %v", threats["kind"])
	}
	urls := threats["urls"].([]string)
	if len(urls) != 1 || urls[0] != "https://openphish.com/feed.txt" {
		t.Fatalf("OpenPhish seul attendu (URLhaus authentifié filtré), got %v", urls)
	}
	// Adulte : flux env + base env.
	adult := kinds[1]
	if adult["urls"].([]string)[0] != "https://adult.example/hosts" {
		t.Fatalf("flux adulte env attendu")
	}
	if adult["base"].([]string)[0] != "https://base.example/hosts" {
		t.Fatalf("base env attendue")
	}
	// Jeux : défaut StevenBlack + base par défaut.
	gambling := kinds[2]
	if g := gambling["urls"].([]string)[0]; !strings.Contains(g, "gambling/hosts") {
		t.Fatalf("flux jeux StevenBlack attendu, got %s", g)
	}
	// Sans env : OpenPhish seul.
	t.Setenv("DNS_SHIELD_THREAT_FEEDS", "")
	t.Setenv("URLHAUS_AUTH_KEY", "")
	for _, u := range dnsFeedsPayload()["kinds"].([]map[string]any)[0]["urls"].([]string) {
		if strings.Contains(u, "urlhaus") || strings.Contains(u, "cle-secrete") {
			t.Fatalf("aucune URL authentifiée ne doit paraître sans clé : %s", u)
		}
	}
}

func TestPublishDnsFeedsStatePublishesAggregates(t *testing.T) {
	// État propre : les agrégats sont des variables de package.
	now := time.Now().UTC()
	defer func() {
		dnsshield.SetThreatSet(nil, now)
		dnsshield.SetCategorySet(dnsshield.CategoryAdult, nil, now)
		dnsshield.SetCategorySet(dnsshield.CategoryGambling, nil, now)
	}()
	st := &fakeFeedsStore{rows: []store.DnsFeedState{
		{Kind: "threats", Domains: "malware.example\nphish.example", DomainCount: 2, UpdatedAt: now},
		{Kind: "adult", Domains: "adulte.example", DomainCount: 1, UpdatedAt: now},
		{Kind: "gambling", Domains: "paris.example", DomainCount: 1, UpdatedAt: now},
		{Kind: "genre-fantome", Domains: "x.example", DomainCount: 1, UpdatedAt: now},
	}}
	// L'instant servi = le plus grand updated_at des lignes (c'est lui qui
	// fait courir l'intervalle d'enfilage).
	rows := []store.DnsFeedState{
		{Kind: "threats", Domains: "a.example", DomainCount: 1, UpdatedAt: now.Add(-time.Hour)},
		{Kind: "adult", Domains: "b.example", DomainCount: 1, UpdatedAt: now},
	}
	got := publishDnsFeedsState(context.Background(), st)
	if !got.Equal(now) {
		t.Fatalf("l'instant servi = max updated_at attendu, got %v", got)
	}
	_ = rows
	if n, _ := dnsshield.ThreatStats(); n != 2 {
		t.Fatalf("menaces publiées = 2 attendu, got %d", n)
	}
	if !dnsshield.ThreatListed("malware.example") || dnsshield.ThreatListed("autre.example") {
		t.Fatalf("le set de menaces publié doit matcher l'état")
	}
	if !dnsshield.CategoryListed(dnsshield.CategoryAdult, "sous.adulte.example") {
		t.Fatalf("catégorie adulte publiée (avec suffixe parent)")
	}
	if !dnsshield.CategoryListed(dnsshield.CategoryGambling, "paris.example") {
		t.Fatalf("catégorie jeux publiée")
	}
	// Store en erreur : les agrégats en mémoire restent servis, pas de panique.
	broken := &fakeFeedsStore{listErr: true}
	publishDnsFeedsState(context.Background(), broken)
	if n, _ := dnsshield.ThreatStats(); n != 2 {
		t.Fatalf("un échec de lecture ne vide JAMAIS les agrégats servis, got %d", n)
	}
	// Table vide : instant ZÉRO — l'enfilage de rattrapage part immédiatement.
	empty := &fakeFeedsStore{}
	if got := publishDnsFeedsState(context.Background(), empty); !got.IsZero() {
		t.Fatalf("table vide : instant zéro attendu (enfilage immédiat), got %v", got)
	}
	if n, _ := dnsshield.ThreatStats(); n != 2 {
		t.Fatalf("table vide : agrégats inchangés attendus, got %d", n)
	}
}
