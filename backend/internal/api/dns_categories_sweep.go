// dns_categories_sweep.go — N°359 — BALAYAGE PÉRIODIQUE DES CATÉGORIES
// « ADULTE » ET « JEUX D'ARGENT » du bouclier DNS : reconstruire les deux
// agrégats (dnsshield/categories.go) au démarrage puis toutes les 12 h, par
// le même patron que les menaces du N°343 (téléchargement HORS verrou, agrégat
// en mémoire jamais persisté, publication par substitution atomique,
// fail-open : aucun flux disponible → l'agrégat précédent reste servi).
//
// SOURCES PAR DÉFAUT — les listes communautaires StevenBlack : un fichier
// « alternate » (porn / gambling) est TOUJOURS « base + catégorie » (la
// publicité et les traceurs y sont inclus). La base est donc téléchargée
// UNE fois et SOUSTRAITE des deux alternates (dnsshield.SubtractDomains) :
// le niveau « family » bloque l'adulte et les jeux, PAS la publicité — le
// périmètre produit ne change pas. Les trois URL sont remplaçables par env
// (DNS_SHIELD_ADULT_FEEDS, DNS_SHIELD_GAMBLING_FEEDS, DNS_SHIELD_BASE_FEEDS
// — listes à virgules) ; tout format « hosts » ou « un domaine par ligne »
// est accepté (dnsshield.ParseHostsFeed).
//
// CADENCE : 12 h (ces listes bougent au jour ; ~8 Mo cumulés par passage —
// GitHub sert les fichiers bruts avec gzip).
package api

import (
	"bytes"
	"log"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"mikcloud/hotspot-api/internal/dnsshield"
)

// dnsCategoriesSweepInterval — cadence du balayage des catégories.
const dnsCategoriesSweepInterval = 12 * time.Hour

// Sources par défaut (format hosts, GitHub raw).
const (
	dnsAdultDefaultFeeds    = "https://raw.githubusercontent.com/StevenBlack/hosts/master/alternates/porn/hosts"
	dnsGamblingDefaultFeeds = "https://raw.githubusercontent.com/StevenBlack/hosts/master/alternates/gambling/hosts"
	dnsBaseDefaultFeeds     = "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts"
)

// dnsFeedList — une liste d'URLs depuis l'env (virgules) ou le défaut.
func dnsFeedList(env, def string) []string {
	v := strings.TrimSpace(os.Getenv(env))
	if v == "" {
		v = def
	}
	out := []string{}
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// RunDnsCategoriesSweepForever — boucle (goroutine de main.go) : rattrapage
// au démarrage puis passage toutes les 12 h ; panique récupérée.
func (a *API) RunDnsCategoriesSweepForever() {
	sweep := func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("bouclier DNS catégories : panique récupérée (reprise au passage suivant) : %v\n%s", r, debug.Stack())
			}
		}()
		a.RunDnsCategoriesSweep()
	}
	sweep()
	for range time.Tick(dnsCategoriesSweepInterval) {
		sweep()
	}
}

// RunDnsCategoriesSweep — un passage. Retour : (adulte publiés, jeux publiés,
// ok). Ne touche JAMAIS le store.
func (a *API) RunDnsCategoriesSweep() (int, int, bool) {
	started := time.Now()
	// 1. La base (publicité/traceurs) : optionnelle — un échec ici ne
	//    retire que la soustraction (les alternates incluent alors la base,
	//    c'est le comportement historique des listes, jamais une panne).
	base := []string{}
	baseFailed := 0
	for _, u := range dnsFeedList("DNS_SHIELD_BASE_FEEDS", dnsBaseDefaultFeeds) {
		body, err := dnsThreatFetchFn(u)
		if err != nil {
			baseFailed++
			log.Printf("bouclier DNS catégories : liste de base injoignable (%s) : %v", dnsFeedLabel(u), err)
			continue
		}
		base = append(base, dnsshield.ParseHostsFeed(bytes.NewReader(body))...)
	}
	if baseFailed > 0 {
		log.Printf("bouclier DNS catégories : base partielle (%d flux en échec) — soustraction incomplète", baseFailed)
	}

	adult := a.dnsFetchCategory("DNS_SHIELD_ADULT_FEEDS", dnsAdultDefaultFeeds, base, "adulte", dnsshield.CategoryAdult)
	gambling := a.dnsFetchCategory("DNS_SHIELD_GAMBLING_FEEDS", dnsGamblingDefaultFeeds, base, "jeux d'argent", dnsshield.CategoryGambling)
	log.Printf("bouclier DNS catégories : adulte %d, jeux %d, base %d noms soustraite (%s)",
		adult, gambling, len(base), time.Since(started).Round(time.Millisecond))
	return adult, gambling, true
}

// dnsFetchCategory — télécharge les flux d'une catégorie, agréege, soustrait
// la base, publie. Tous les flux en échec → l'agrégat précédent reste servi
// (retour -1 pour le distinguer d'une catégorie vide).
func (a *API) dnsFetchCategory(env, def string, base []string, label, kind string) int {
	feeds := dnsFeedList(env, def)
	if len(feeds) == 0 {
		return -1
	}
	merged := []string{}
	seen := map[string]bool{}
	failed := 0
	for _, u := range feeds {
		body, err := dnsThreatFetchFn(u)
		if err != nil {
			failed++
			log.Printf("bouclier DNS catégories : flux %s injoignable (%s) : %v", label, dnsFeedLabel(u), err)
			continue
		}
		for _, d := range dnsshield.ParseHostsFeed(bytes.NewReader(body)) {
			if !seen[d] {
				seen[d] = true
				merged = append(merged, d)
			}
		}
	}
	if failed == len(feeds) {
		log.Printf("bouclier DNS catégories : %s — aucun flux disponible, l'agrégat précédent reste servi", label)
		return -1
	}
	return dnsshield.SetCategorySet(kind, dnsshield.SubtractDomains(merged, base), time.Now().UTC())
}
