// categories.go — N°359 — CATÉGORIES VIVANTES « adulte » et « jeux d'argent »
// du bouclier DNS : là où le N°339 ne livrait que des graines écrites à la
// main (12 et 8 domaines — une liste de DÉPART honnête, le fichier engine.go
// l'a toujours dit), ce fichier donne aux deux catégories du niveau « family »
// la même mécanique que les menaces du N°343 : un agrégat EN MÉMOIRE,
// reconstruit des flux publics au démarrage puis périodiquement (le
// balayage vit dans api/dns_categories_sweep.go), publié par substitution
// atomique (atomic.Pointer — jamais un verrou sur le chemin des requêtes),
// jamais persisté (rebuildable), fail-open (un flux injoignable ne vide
// JAMAIS la catégorie publiée).
//
// FORMAT D'ENTRÉE : le format « hosts » des listes communautaires
// (« 0.0.0.0 domaine » ou « 127.0.0.1 domaine », une ou plusieurs cibles par
// ligne, commentaires « # ») ET le format un-domaine-par-ligne. Les IP
// (l'adresse de gauche) ne sont jamais des noms : elles sont ignorées par le
// validateur de domaine. La liste de BASE d'un éditeur (publicité/pisteurs)
// est SOUSTRAITE des alternates catégoriels — « alternate = base + catégorie »
// est la convention StevenBlack ; sans la soustraction, le niveau family
// bloquerait aussi la publicité, un changement de périmètre produit que
// personne n'a demandé ( SubtractDomains est PUR et testé).
//
// MATCH : égalité exacte OU suffixe parent (« a.example.com » suit
// « example.com »), exactement ThreatListed — une seule sémantique de
// « le blocage d'un domaine couvre ses sous-domaines » dans tout le produit.
package dnsshield

import (
	"bufio"
	"io"
	"strings"
	"sync/atomic"
	"time"
)

// Catégories connues (le niveau « family » en consulte deux).
const (
	CategoryAdult    = "adult"
	CategoryGambling = "gambling"
)

// MaxCategoryDomains — borne mémoire par catégorie (~200 000 noms ≈ 10 Mo :
// les listes communautaires « adulte » font ~100 000 lignes une fois la base
// soustraite ; au-delà, l'éditeur a changé de nature — on tronque en gardant
// l'ordre du flux plutôt que de croître sans borne sur une VM de 1 Go).
const MaxCategoryDomains = 200000

// hostsFeedLineLimit — une ligne hosts honnête fait < 2 Ko.
const hostsFeedLineLimit = 4096

// categoryState — l'instantané servi aux requêtes (substitution atomique).
type categoryState struct {
	set   map[string]struct{}
	count int
	at    time.Time
}

// Les deux agrégats (un par catégorie) — pointeurs atomiques distincts.
var (
	categoryAdultCurrent    atomic.Pointer[categoryState]
	categoryGamblingCurrent atomic.Pointer[categoryState]
)

// categorySlot — le pointeur de la catégorie (nil = catégorie inconnue).
func categorySlot(kind string) *atomic.Pointer[categoryState] {
	switch kind {
	case CategoryAdult:
		return &categoryAdultCurrent
	case CategoryGambling:
		return &categoryGamblingCurrent
	}
	return nil
}

// SetCategorySet — publie un agrégat pour la catégorie (normalisation :
// minuscules, point final retiré, validation stricte, dédup, borne
// MaxCategoryDomains). Retour : le nombre de noms publiés.
func SetCategorySet(kind string, domains []string, at time.Time) int {
	slot := categorySlot(kind)
	if slot == nil {
		return 0
	}
	set := make(map[string]struct{}, len(domains))
	n := 0
	for _, d := range domains {
		if n >= MaxCategoryDomains {
			break
		}
		d = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
		if !validThreatDomain(d) {
			continue
		}
		if _, dup := set[d]; dup {
			continue
		}
		set[d] = struct{}{}
		n++
	}
	slot.Store(&categoryState{set: set, count: n, at: at})
	return n
}

// CategoryListed — le nom demandé appartient-il à la catégorie ? Égalité
// exacte ou suffixe parent ; une catégorie vide (jamais chargée) ne bloque
// rien (fail-open — les graines du moteur restent la ligne de fond).
func CategoryListed(kind, domain string) bool {
	slot := categorySlot(kind)
	if slot == nil {
		return false
	}
	st := slot.Load()
	if st == nil || len(st.set) == 0 {
		return false
	}
	d := strings.TrimSuffix(strings.ToLower(domain), ".")
	if d == "" {
		return false
	}
	if _, ok := st.set[d]; ok {
		return true
	}
	// Suffixe parent : « a.example.com » suit « example.com ». On tente
	// chaque parent ( coupure au point ) — un nom fait ≤ 127 labels, le coût
	// est négligeable devant une requête DNS.
	for {
		i := strings.IndexByte(d, '.')
		if i < 0 {
			return false
		}
		d = d[i+1:]
		if _, ok := st.set[d]; ok {
			return true
		}
	}
}

// CategoryStats — taille et date de publication d'une catégorie (0 si jamais
// chargée) — nourrit la console et les statistiques publiques.
func CategoryStats(kind string) (count int, at time.Time) {
	slot := categorySlot(kind)
	if slot == nil {
		return 0, time.Time{}
	}
	st := slot.Load()
	if st == nil {
		return 0, time.Time{}
	}
	return st.count, st.at
}

// ParseHostsFeed — extrait les DOMAINES d'un flux « hosts » ou « un domaine
// par ligne ». PUR : aucune I/O, le lecteur est fourni. Chaque ligne :
//   - vide ou « # commentaire » → ignorée ;
//   - « 0.0.0.0 a.com b.com » → a.com, b.com (l'adresse de gauche est une IP :
//     jamais un nom — le validateur l'écarte de toute façon, on la saute
//     explicitement pour ne pas dépendre de cette coïncidence) ;
//   - « a.com » → a.com.
//
// Minuscules, point final retiré, doublons ignorés, ordre conservé.
func ParseHostsFeed(r io.Reader) []string {
	out := []string{}
	seen := map[string]bool{}
	sc := bufio.NewScanner(io.LimitReader(r, 64<<20))
	sc.Buffer(make([]byte, 0, hostsFeedLineLimit), hostsFeedLineLimit)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		// Le premier champ est une adresse (hosts) ou déjà un domaine (liste
		// nue) : on le saute s'il ressemble à une IP, sinon on le garde.
		for i, f := range fields {
			if i == 0 && looksLikeIP(f) {
				continue
			}
			d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(f), "."))
			// Un nom à un seul label (« localhost », « broadcasthost ») est du
			// bruit de fichier hosts : une question DNS réelle porte toujours
			// un point. On ne garde que des noms pleinement qualifiés.
			if !strings.Contains(d, ".") || !validThreatDomain(d) || seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// looksLikeIP — « 0.0.0.0 », « ::1 », « fe80::1 », « 127.0.0.1 » (dotted quad
// ou au moins deux-points) ; tout le reste est traité comme un nom.
func looksLikeIP(s string) bool {
	if strings.Contains(s, ":") {
		return true
	}
	dots := strings.Count(s, ".")
	if dots != 3 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && c != '.' {
			return false
		}
	}
	return true
}

// SubtractDomains — la différence ensembliste liste − base, PUR : garde
// l'ordre de liste, retire tout nom présent dans base. C'est le geste qui
// transforme un « alternate = base + catégorie » en catégorie pure.
func SubtractDomains(list, base []string) []string {
	if len(base) == 0 {
		return append([]string(nil), list...)
	}
	remove := make(map[string]struct{}, len(base))
	for _, b := range base {
		remove[strings.ToLower(strings.TrimSuffix(strings.TrimSpace(b), "."))] = struct{}{}
	}
	out := make([]string, 0, len(list))
	for _, d := range list {
		if _, gone := remove[d]; gone {
			continue
		}
		out = append(out, d)
	}
	return out
}
