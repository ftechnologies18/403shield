// dnsfeeds_scheduler.go — N°368 — planificateur du rafraîchissement des
// listes du bouclier DNS PAR LE WORKER RUST (capacité `dns.feeds` v1).
//
// POURQUOI (le constat de prod du 30/12) : les balayages internes Go
// (N°343/359/366) téléchargent l'export URLhaus de 83 Mo DANS le processus
// qui sert DoH/DoT/UDP53 — sur une VM de 1 Go, le pic mémoire et la latence
// des listes au boot (première publication après le flux le plus lent)
// appartiennent désormais au worker, un processus isolé avec ses propres
// bornes. Le backend reste le PROPRIÉTAIRE de la mémoire du résolveur : il
// relit `dns_feed_state` et publie par substitution atomique
// (dnsshield.SetThreatSet / SetCategorySet — jamais un verrou sur le chemin
// des requêtes).
//
// CYCLE (tick 60 s — la confirmation ne peut plus attendre un intervalle
// entier, cf. la cicatrice « cadence 48 h » du planificateur backup) :
//  1. au BOOT : publier l'état PERSISTÉ (dns_feed_state) immédiatement —
//     un redémarrage ne laisse JAMAIS les listes vides pendant le premier
//     téléchargement du worker (le boot fast-path de N°366, mais durable) ;
//  2. si un job est en vol → lire son statut : done → PUBLIER (relire la
//     table), noter la publication ; failed → journaliser (l'état précédent
//     reste servi — fail-open du worker : union en cas d'échec partiel,
//     l'ancienne ligne si tout échoue) ;
//  3. si la file est vide ET que l'intervalle est ÉCHU → enfilé
//     (garde-fou anti-empilement : un job pending/processing suffit).
//
// FLAG : WORKER_CAP_DNS_FEEDS=on (bascule par capacité, doctrine N°358) ;
// OFF (défaut) = les balayages Go internes restent seuls en service —
// retour arrière immédiat par flag, aucune suppression du repli.
//
// CLAUSE RÉFÉRENCES-SEULEMENT (N°358) : le payload ne porte QUE des URLs
// PUBLIQUES ; l'export authentifié URLhaus (Auth-Key) est reconstruit par le
// worker depuis SON env — la clé ne traverse JAMAIS la file (comme
// BACKUP_KEY pour la sauvegarde).
package worker

import (
	"context"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"mikcloud/hotspot-api/internal/dnsshield"
	"mikcloud/hotspot-api/internal/store"
)

// Clés du contrat (cf. worker-rs/src/contract.rs).
const (
	dnsFeedsJobType    = "dns.feeds"
	dnsFeedsCapability = "dns_feeds"
	dnsFeedsVersion    = 1
)

// dnsFeedsTick — cadence du suivi (le statut du job en vol est observé
// chaque minute : une publication arrive < 60 s après le done du worker).
const dnsFeedsTick = time.Minute

// FeedsStore — l'étendue du planificateur (JobsStore + lecture de l'état).
type FeedsStore interface {
	JobsStore
	ListDnsFeedState(ctx context.Context) ([]store.DnsFeedState, error)
}

// DnsFeedsConfig — paramètres du planificateur.
type DnsFeedsConfig struct {
	// Interval — cadence D'ENFILAGE (WORKER_DNS_FEEDS_INTERVAL_HOURS, défaut
	// 6 h — les flux publics bougent au jour ; URLhaus demande un espacement
	// poli des téléchargements).
	Interval time.Duration
}

// DnsFeedsConfigFromEnv — lit l'env, valeurs invalides → défauts.
func DnsFeedsConfigFromEnv() DnsFeedsConfig {
	cfg := DnsFeedsConfig{Interval: 6 * time.Hour}
	if v, err := strconv.ParseFloat(os.Getenv("WORKER_DNS_FEEDS_INTERVAL_HOURS"), 64); err == nil && v > 0 {
		cfg.Interval = time.Duration(v * float64(time.Hour))
	}
	return cfg
}

// RunDnsFeedsSchedulerForever — boucle (goroutine de main.go, UNIQUEMENT
// quand WORKER_CAP_DNS_FEEDS=on) : publication de l'état persisté au boot,
// puis tick 60 s.
func RunDnsFeedsSchedulerForever(ctx context.Context, st FeedsStore) {
	cfg := DnsFeedsConfigFromEnv()
	lastPublish := publishDnsFeedsState(ctx, st)
	lastID := ""
	log.Printf("worker/dns.feeds : planificateur actif (intervalle %s, état persisté publié au boot)",
		cfg.Interval.Round(time.Second))
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(dnsFeedsTick):
		}
		switch dnsFeedsTickDecision(lastID != "", lastPublish, time.Now(), pendingDnsFeeds(ctx, st), cfg) {
		case dnsFeedsObserve: // le job en vol est observé ci-dessous
		case dnsFeedsEnqueue:
			id, err := st.EnqueueJob(ctx, dnsFeedsJobType, dnsFeedsVersion, dnsFeedsCapability, "", dnsFeedsPayload())
			if err != nil {
				log.Printf("worker/dns.feeds : enfilage impossible (%v) — repris au tick suivant", err)
				continue
			}
			lastID = id
			log.Printf("worker/dns.feeds : rafraîchissement enfilé (%s)", id)
		default: // dnsFeedsWait
			// Observateur de fraîcheur (N°368) : un job terminé que ce
			// planificateur n'a PAS enfilé (rejeu administratif, course de
			// redémarrage, reaper) ne doit pas attendre 6 h pour être
			// PUBLIÉ — si l'état en base est plus frais que la dernière
			// publication, on publie immédiatement (idempotent : publier
			// deux fois le même état ne change rien).
			if fresherDnsFeedState(ctx, st, lastPublish) {
				lastPublish = publishDnsFeedsState(ctx, st)
				log.Printf("worker/dns.feeds : état plus frais détecté — publié (%s)", lastPublish.Round(time.Second))
			}
			continue
		}
		// Observation du job en vol (statut lu EN BASE, jamais réseau).
		if lastID == "" {
			continue
		}
		j, err := st.JobStatus(ctx, lastID)
		if err != nil {
			continue // lu au tick suivant
		}
		if j.Status == store.JobDone {
			lastID = ""
			lastPublish = publishDnsFeedsState(ctx, st)
			log.Printf("worker/dns.feeds : rafraîchissement confirmé (%s)", j.ResultRef)
		} else if j.Status == store.JobFailed {
			lastID = ""
			lastPublish = time.Now()
			// L'état précédent reste servi (fail-open du worker).
			log.Printf("worker/dns.feeds : ÉCHEC confirmé (%s) — l'état précédent reste servi", j.LastError)
		}
		// pending/processing : observé au tick suivant.
	}
}

// dnsFeedsDecision — issue d'un tick (testable).
type dnsFeedsDecision string

const (
	dnsFeedsObserve dnsFeedsDecision = "observe" // un job est en vol
	dnsFeedsEnqueue dnsFeedsDecision = "enqueue" // intervalle échu, file vide
	dnsFeedsWait    dnsFeedsDecision = "wait"    // rien à faire
)

// dnsFeedsTickDecision — la décision pure d'un tick : un job en vol est
// TOUJOURS observé (jamais d'enfilage concurrent) ; sans job, l'enfilage
// exige l'intervalle échu ET une file vide (anti-empilement).
func dnsFeedsTickDecision(inFlight bool, lastPublish, now time.Time, pending int, cfg DnsFeedsConfig) dnsFeedsDecision {
	if inFlight {
		return dnsFeedsObserve
	}
	if pending > 0 {
		return dnsFeedsWait
	}
	if now.Sub(lastPublish) >= cfg.Interval {
		return dnsFeedsEnqueue
	}
	return dnsFeedsWait
}

// pendingDnsFeeds — le nombre de jobs dns.feeds en attente (0 si erreur —
// la décision retombe sur l'attente).
func pendingDnsFeeds(ctx context.Context, st FeedsStore) int {
	n, err := st.CountPendingJobs(ctx, dnsFeedsJobType)
	if err != nil {
		return 0
	}
	return n
}

// publishDnsFeedsState — relit dns_feed_state et publie chaque genre par
// substitution atomique (SetThreatSet pour `threats`, SetCategorySet pour
// `adult`/`gambling`). Retour : l'instant de DERNIÈRE PUBLICATION = le plus
// grand updated_at servi (date d'écriture du worker) — c'est LUI qui fait
// courir l'intervalle. Table vide ou illisible → instant ZÉRO : l'enfilage
// de rattrapage part immédiatement (jamais 6 h de vide au premier
// démarrage ou sur une table absente).
func publishDnsFeedsState(ctx context.Context, st FeedsStore) time.Time {
	rows, err := st.ListDnsFeedState(ctx)
	if err != nil {
		log.Printf("worker/dns.feeds : lecture dns_feed_state impossible (%v) — les agrégats en mémoire restent servis", err)
		return time.Time{}
	}
	if len(rows) == 0 {
		return time.Time{}
	}
	now := time.Now().UTC()
	for _, r := range rows {
		domains := store.DnsFeedDomainsOf(r)
		switch r.Kind {
		case "threats":
			n := dnsshield.SetThreatSet(domains, now)
			log.Printf("worker/dns.feeds : menaces publiées (%d domaines, %s)", n, r.UpdatedAt.Round(time.Second))
		case dnsshield.CategoryAdult, dnsshield.CategoryGambling:
			n := dnsshield.SetCategorySet(r.Kind, domains, now)
			log.Printf("worker/dns.feeds : catégorie %s publiée (%d domaines, %s)", r.Kind, n, r.UpdatedAt.Round(time.Second))
		default:
			log.Printf("worker/dns.feeds : genre inconnu dans dns_feed_state (%s) — ignoré", r.Kind)
		}
	}
	// L'instant servi : le plus grand updated_at (tous genres confondus).
	last := time.Time{}
	for _, r := range rows {
		if r.UpdatedAt.After(last) {
			last = r.UpdatedAt
		}
	}
	return last
}

// dnsFeedsPayload — le contrat v1 : UN ORDONNÉ de genres avec leurs URLs
// PUBLIQUES (l'export authentifié URLhaus est reconstruit par le worker
// depuis SON env — la clé ne traverse jamais la file ; toute URL portant la
// clé est FBLTRÉE ici par défense en profondeur).
func dnsFeedsPayload() map[string]any {
	return map[string]any{
		"version": dnsFeedsVersion,
		"kinds": []map[string]any{
			{
				"kind": "threats",
				"urls": dnsFeedsPublicThreatURLs(),
			},
			{
				"kind": "adult",
				"urls": dnsFeedsEnvList("DNS_SHIELD_ADULT_FEEDS", "https://raw.githubusercontent.com/StevenBlack/hosts/master/alternates/porn/hosts"),
				"base": dnsFeedsBaseList(),
			},
			{
				"kind": "gambling",
				"urls": dnsFeedsEnvList("DNS_SHIELD_GAMBLING_FEEDS", "https://raw.githubusercontent.com/StevenBlack/hosts/master/alternates/gambling/hosts"),
				"base": dnsFeedsBaseList(),
			},
		},
	}
}

// dnsFeedsPublicThreatURLs — les flux de menaces PUBLIQUS : l'env
// DNS_SHIELD_THREAT_FEEDS (s'il est posé) filtré de toute URL authentifiée
// (URLhaus exports — la clé du worker reconstruit cette source), sinon
// OpenPhish seul (miroir de dnsThreatFeeds, N°362).
func dnsFeedsPublicThreatURLs() []string {
	env := strings.TrimSpace(os.Getenv("DNS_SHIELD_THREAT_FEEDS"))
	if env == "" {
		env = "https://openphish.com/feed.txt"
	}
	out := []string{}
	for _, s := range strings.Split(env, ",") {
		if s = strings.TrimSpace(s); s == "" {
			continue
		}
		if dnsFeedsURLIsPrivate(s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// dnsFeedsURLIsPrivate — une URL qui porte un secret (clé URLhaus dans le
// chemin, ou host urlhaus-api.abuse.ch) ne doit JAMAIS rejoindre la file.
func dnsFeedsURLIsPrivate(u string) bool {
	if strings.Contains(u, "urlhaus-api.abuse.ch/v2/files/exports") {
		return true
	}
	if key := strings.TrimSpace(os.Getenv("URLHAUS_AUTH_KEY")); key != "" && strings.Contains(u, key) {
		return true
	}
	return false
}

// dnsFeedsEnvList — une liste d'URLs depuis l'env (virgules) ou le défaut.
func dnsFeedsEnvList(env, def string) []string {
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

// dnsFeedsBaseList — la liste de BASE (publicité/traceurs) soustraite des
// alternates catégoriels (N°359 : « alternate = base + catégorie »).
func dnsFeedsBaseList() []string {
	return dnsFeedsEnvList("DNS_SHIELD_BASE_FEEDS", "https://raw.githubusercontent.com/StevenBlack/hosts/master/hosts")
}

// fresherDnsFeedState — vrai si une ligne dns_feed_state est plus récente que
// la dernière publication SERVIE (et que la table existe).
func fresherDnsFeedState(ctx context.Context, st FeedsStore, lastPublish time.Time) bool {
	rows, err := st.ListDnsFeedState(ctx)
	if err != nil || len(rows) == 0 {
		return false
	}
	for _, r := range rows {
		if r.UpdatedAt.After(lastPublish) {
			return true
		}
	}
	return false
}
