// dns_threats_sweep.go — N°343 — BALAYAGE PÉRIODIQUE DES LISTES DE MENACES
// du bouclier DNS : reconstruire l'agrégat URLhaus/OpenPhish au démarrage
// puis toutes les 6 h (les flux gratuits sont publiés au mieux quelques
// fois par jour — 6 h suivent leur rythme sans les marteler ; URLhaus
// demande explicitement un espacement poli des téléchargements).
//
// MÉCANIQUE (patron des balayages maison — retention N°64, vpnquota N°311) :
//  1. TÉLÉCHARGER chaque flux HORS verrou (le set de menaces ne vit PAS
//     dans le store : aucune contention avec les requêtes DNS — l'état est
//     un agrégat en mémoire, rebuildable, jamais persisté) ;
//  2. AGRÉGER les hôtes (dnsshield.ParseThreatFeed, dédup inter-flux) ;
//  3. PUBLIER par substitution atomique (dnsshield.SetThreatSet).
//
// FAIL-OPEN À GÉOMÉTRIE HONNÊTE (la promesse threats.go : « un flux
// injoignable ne vide JAMAIS le set ») :
//   - tous les flux OK      → remplacement frais (les délistages — faux
//     positifs corrigés — s'appliquent : c'est le cas courant) ;
//   - ÉCHEC PARTIEL         → UNION du frais avec le dernier agrégat publié
//     (la couverture ne régresse jamais parce qu'un éditeur a été indisponible
//     un cycle ; le délistage attendra le prochain passage complet — pour une
//     liste de phishing, un faux négatif de 6 h coûte plus cher qu'un faux
//     positif provisoire, et l'allowlist perso dépasse toujours tout) ;
//   - tous en échec         → l'ancien set reste servi tel quel, échec tracé.
//
// AUCUN réseau en CI : dnsThreatFetchFn est une variable de package
// (pattern wgMiniListFn / dnsshield.Forward — discipline maison
// d'indirection) ; les tests la remplacent.
package api

import (
	"bytes"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"mikcloud/hotspot-api/internal/dnsshield"
)

// dnsThreatsSweepInterval — cadence du balayage : 6 h (rythme des flux
// gratuits + politesse envers les éditeurs ; la fraîcheur d'une liste de
// phishing se joue au jour, pas à la minute).
const dnsThreatsSweepInterval = 6 * time.Hour

// dnsThreatsDefaultFeeds — historique (avant N°362) : URLhaus texte + OpenPhish.
// Conservé pour mémoire — la liste par défaut vit désormais dans
// dnsThreatFeeds (URLhaus exige une Auth-Key depuis le 21/10/2026).
const dnsThreatsDefaultFeeds = "https://openphish.com/feed.txt"

// dnsThreatFetchTimeout / dnsThreatFetchLimit — bornes d'un téléchargement :
// les flux font quelques Mo ; 30 s et 64 Mo laissent la place aux mauvais
// jours sans accepter l'infini.
const (
	// N°366 — l'export URLhaus authentifié (recent.csv) pèse ~83 Mo : 30 s / 64 Mo
	// le condamnaient au timeout. 180 s / 128 Mo laissent la place aux mauvais
	// jours (un corps > 128 Mo serait refusé — un flux honnête n'approche pas
	// cette borne) ; le téléchargement est parallèle (voir RunDnsThreatsSweep).
	dnsThreatFetchTimeout = 180 * time.Second
	dnsThreatFetchLimit   = 128 << 20
)

// dnsThreatUserAgent — identité honnête exigée par les éditeurs de flux
// (abuse.ch demande un UA distinguable — jamais un UA de navigateur maquillé).
const dnsThreatUserAgent = "403shield-dns/1.0 (+https://403shield.ftci.fr; contact: freelancetechnologies.ci@gmail.com)"

// dnsThreatFetchFn — le téléchargeur (injectable, discipline maison).
var dnsThreatFetchFn = dnsThreatFetchHTTP

// dnsThreatLastMu / dnsThreatLast — mémoire du dernier agrégat publié (pour
// l'UNION en cas d'échec partiel — la couverture ne régresse jamais).
var (
	dnsThreatLastMu sync.Mutex
	dnsThreatLast   []string
)

// dnsThreatFeeds — la liste des flux (env ou défauts).
//
// N°362 — URLhaus a fermé ses exports texte hérités le 21/10/2026 (HTTP 410,
// « legacy file exports are no longer available » — la vraie cause de
// l'« unexpected EOF » historique, le statut était masqué). Sans clé, le
// défaut est OpenPhish seul ; avec une clé gratuite (auth.abuse.ch) posée
// dans URLHAUS_AUTH_KEY, l'export authentifié (CSV, format
// https://urlhaus-api.abuse.ch/v2/files/exports/<clé>/recent.csv —
// URLHAUS_EXPORT_URL remplace l'URL entière si l'éditeur la déplace)
// rejoint les défauts. La clé ne paraît JAMAIS dans un journal
// (dnsFeedLabel).
func dnsThreatFeeds() []string {
	env := strings.TrimSpace(os.Getenv("DNS_SHIELD_THREAT_FEEDS"))
	if env == "" {
		feeds := []string{}
		if key := urlhausAuthKey(); key != "" {
			export := strings.TrimSpace(os.Getenv("URLHAUS_EXPORT_URL"))
			if export == "" {
				export = "https://urlhaus-api.abuse.ch/v2/files/exports/" + key + "/recent.csv"
			}
			feeds = append(feeds, export)
		}
		feeds = append(feeds, "https://openphish.com/feed.txt")
		env = strings.Join(feeds, ",")
	}
	out := []string{}
	for _, s := range strings.Split(env, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// urlhausAuthKey — la clé abuse.ch (env), jamais journalisée.
func urlhausAuthKey() string {
	return strings.TrimSpace(os.Getenv("URLHAUS_AUTH_KEY"))
}

// dnsFeedLabel — une URL de flux journalisable : la clé URLhaus y est
// remplacée par « *** ».
func dnsFeedLabel(u string) string {
	if key := urlhausAuthKey(); key != "" {
		return strings.ReplaceAll(u, key, "***")
	}
	return u
}

// dnsThreatFetchHTTP — un GET borné par flux, AVEC REPRISE (3 tentatives,
// espacées 2 s puis 4 s : un flux communautaire qui tousse une fois ne
// vide pas la liste de menaces pour 6 h).
func dnsThreatFetchHTTP(url string) ([]byte, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
		body, err := dnsThreatFetchOnce(url)
		if err == nil {
			return body, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// dnsThreatFetchOnce — UNE tentative : le statut HTTP est dit HONNÊTEMENT
// (plus jamais « unexpected EOF » pour un 410/429/500).
func dnsThreatFetchOnce(url string) ([]byte, error) {
	client := &http.Client{Timeout: dnsThreatFetchTimeout}
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", dnsThreatUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("statut HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, dnsThreatFetchLimit))
}

// RunDnsThreatsSweepForever — boucle (goroutine de main.go) : rattrapage au
// démarrage puis passage toutes les 6 h ; panique récupérée (N°74 — la
// goroutine ne meurt jamais en silence).
func (a *API) RunDnsThreatsSweepForever() {
	sweep := func() {
		defer func() {
			if r := recover(); r != nil {
				log.Printf("bouclier DNS menaces : panique récupérée (reprise au passage suivant) : %v\n%s", r, debug.Stack())
			}
		}()
		a.RunDnsThreatsSweep()
	}
	sweep()
	for range time.Tick(dnsThreatsSweepInterval) {
		sweep()
	}
}

// RunDnsThreatsSweep — un passage : télécharge, agrège, publie. Ne touche
// JAMAIS le store (aucun verrou, aucune écriture — l'état vit dans le
// package dnsshield).
func (a *API) RunDnsThreatsSweep() {
	started := time.Now()
	feeds := dnsThreatFeeds()
	if len(feeds) == 0 {
		return
	}
	// N°366 — téléchargement PARALLÈLE : chaque flux dans sa goroutine, les
	// corps sont libérés dès parsing (un export de 83 Mo ne coexiste pas avec
	// les autres). Le temps du passage devient max(flux) au lieu de sum(flux).
	type fetched struct {
		body []byte
		err  error
	}
	results := make([]fetched, len(feeds))
	arrived := make(chan int, len(feeds))
	for i, u := range feeds {
		// La réception sur « arrived » établit la précédence mémoire : le
		// corps écrit par la goroutine est lu par la boucle d'absorption
		// APRÈS l'envoi — sans course.
		go func(i int, u string) {
			defer func() {
				if r := recover(); r != nil {
					results[i] = fetched{err: fmt.Errorf("panique récupérée : %v", r)}
				}
				arrived <- i
			}()
			body, err := dnsThreatFetchFn(u)
			results[i] = fetched{body: body, err: err}
		}(i, u)
	}
	seen := map[string]bool{}
	merged := []string{}
	failed := []string{}
	// Première publication (N°366) : dès qu'un flux est rentré, on SERT — au
	// boot, un export de 83 Mo (URLhaus) à 100 Ko/s ne doit pas laisser la
	// liste de menaces vide pendant un quart d'heure. La publication finale
	// ci-dessous (union en cas d'échec partiel) remplace ensuite ce socle.
	first := true
	arrivedCount := 0
	for range feeds { // chaque goroutine rend la main exactement une fois
		i := <-arrived
		arrivedCount++
		u := feeds[i]
		if results[i].err != nil {
			failed = append(failed, u)
			log.Printf("bouclier DNS menaces : flux injoignable (%s) : %v", dnsFeedLabel(u), results[i].err)
			continue
		}
		for _, h := range dnsshield.ParseThreatFeed(bytes.NewReader(results[i].body)) {
			if !seen[h] {
				seen[h] = true
				merged = append(merged, h)
			}
		}
		results[i].body = nil // corps libéré dès l'absorption
		if first {
			first = false
			if n := dnsshield.SetThreatSet(append([]string(nil), merged...), time.Now().UTC()); n > 0 {
				log.Printf("bouclier DNS menaces : première publication (%d domaines, %d/%d flux rentrés)", n, arrivedCount, len(feeds))
			}
		}
	}
	if len(failed) == len(feeds) {
		// Tous en échec : l'ancien set reste servi (fail-open total).
		log.Printf("bouclier DNS menaces : aucun flux disponible — l'agrégat précédent reste servi")
		return
	}

	dnsThreatLastMu.Lock()
	if len(failed) > 0 && len(dnsThreatLast) > 0 {
		// Échec partiel : UNION avec le dernier publié (la couverture ne
		// régresse jamais — délistages reportés au prochain passage complet).
		for _, h := range dnsThreatLast {
			if !seen[h] {
				seen[h] = true
				merged = append(merged, h)
			}
		}
	}
	published := append([]string(nil), merged...)
	dnsThreatLast = published
	dnsThreatLastMu.Unlock()

	n := dnsshield.SetThreatSet(published, time.Now().UTC())
	if len(failed) == 0 {
		log.Printf("bouclier DNS menaces : %d domaines publiés (%d flux, %s)",
			n, len(feeds), time.Since(started).Round(time.Millisecond))
	} else {
		log.Printf("bouclier DNS menaces : %d domaines publiés (union — %d/%d flux ok, %s)",
			n, len(feeds)-len(failed), len(feeds), time.Since(started).Round(time.Millisecond))
	}
}
