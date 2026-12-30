// lookalike.go — N°360 — LE BOUCLIER ARGENT MOBILE : détection des domaines
// USURPANT les marques que les Africains paient au quotidien (Orange Money,
// MTN MoMo, Moov Money, Wave, Ecobank, NSIA, Coris, BICICI, Western Union,
// MoneyGram, Ria…). Le phishing « à l'ère de l'IA » n'est plus une faute
// d'orthographe grossière : c'est une page clonée en quelques secondes, servie
// depuis un domaine qui RESSEMBLE à la marque — « orange-money-secure.com »,
// « 0rangemoney.net », « wave-verification.xyz ». Le DNS est le seul endroit
// où on l'attrape AVANT que la page ne se charge, sur n'importe quel téléphone.
//
// DÉCISION (PURE — aucune I/O, aucune liste distante : les marques sont un
// petit ensemble fermé, écrit ici, lisible et corrigeable en source) :
//  1. le nom demandé est ramené à son DOMAINE ENREGISTRABLE (dernier label
//     = suffixe public naïf ; « co/com/net/org/gov/edu/ac » + pays → 3 labels)
//     et à son LABEL (le nom « nu » de l'organisation, minuscules) ;
//  2. si le domaine enregistrable est un domaine OFFICIEL connu de la marque
//     → ALLOW (jamais un faux positif sur le vrai site) ;
//  3. SINON, le label est SUSPECT s'il satisfait l'UNE des règles :
//     A. label == jeton sur un suffixe ABUSÉ (.xyz .top .tk .icu .click
//     .live .online .site .store …), ou jeton + 1-3 chiffres sur TOUT
//     suffixe (« ecobank2.com ») ;
//     B. label contient le jeton ET un mot sensible (money, paiement,
//     verify, secure, compte, wallet, otp, recharge, transfert…) —
//     le lexique de l'arnaque, sur TOUT suffixe ;
//     C. variante proche du jeton : UNE édition d'écart pour les jetons
//     ≥ 6 caractères (« orangemonney »), ou égalité après normalisation
//     des confusables (0→o, 1→l, 3→e, 4→a, 5→s, 7→t, 8→b, @→a, $→s)
//     pour les jetons ≥ 4 (« 0range », « wav3 », « m0ov ») ;
//     et il n'est PAS un domaine officiel.
//
// FAUX POSITIFS — le cadrage honnête : « orange » est un fruit, « wave » un
// mot anglais. Les règles B et C exigent un indice FORT (mot sensible ou
// proximité orthographique) ; la règle A exige un suffixe abusé ou un suffixe
// numérique. « orangefruit.com », « waveapps.com » (comptabilité) passent.
// La liste des domaines officiels est volontairement GÉNÉREUSE (les sites de
// pays des marques) : rater une usurpation coûte moins cher que de couper le
// vrai site d'une banque.
package dnsshield

import "strings"

// brandRule — une marque protégée : son JETON (écriture compacte, sans
// séparateur) et ses domaines OFFICIELS (exemptions — jamais bloqués).
type brandRule struct {
	Token string
	Legit []string
}

// mobileMoneyBrands — les marques que l'Afrique de l'Ouest paie au quotidien
// (opérateurs mobiles et argent mobile, banques, transferts internationaux).
// Domaines officiels connus à date de rédaction — liste de défense, à
// compléter par l'exploitant (une omission expose ; un excès est inoffensif :
// un domaine officiel erroné ne fait que retirer une protection).
var mobileMoneyBrands = []brandRule{
	{"orange", []string{"orange.com", "orange.fr", "orange.ci", "orange.sn", "orange.cm",
		"orange.ml", "orange.bf", "orange.tn", "orange.ma", "orange.dz", "orange.cd",
		"orange.ne", "orange.tg", "orange-money.com", "orangemoney.com"}},
	{"orangemoney", []string{"orangemoney.com", "orange-money.com", "orange.com"}},
	{"orangebank", []string{"orangebank.com", "orange-bank.com"}},
	{"mtn", []string{"mtn.com", "mtn.ci", "mtn.sn", "mtn.cm", "mtn.gh", "mtn.ng", "mtn.za",
		"mtnonline.com", "mtnbusiness.com", "mtnmomo.com", "momo.mtn.com"}},
	{"momo", []string{"mtnmomo.com", "momo.mtn.com", "mtn.com"}},
	{"mtnmomo", []string{"mtnmomo.com", "momo.mtn.com", "mtn.com"}},
	{"moov", []string{"moov-africa.com", "moovafrica.com", "moov.ci", "moov.sn", "moov.bf",
		"moov.ne", "moov.tg", "moovmoney.com", "moov-money.com"}},
	{"moovmoney", []string{"moovmoney.com", "moov-money.com", "moov-africa.com"}},
	{"moovafrica", []string{"moovafrica.com", "moov-africa.com"}},
	{"wave", []string{"wave.com", "wave.sn", "wave.ci", "waveapps.com", "wavecast.com",
		"waveguard.com", "wavemoney.us"}},
	{"ecobank", []string{"ecobank.com", "ecobank-ci.com", "ecobankgroup.com"}},
	{"nsia", []string{"nsia.com", "nsia.ci", "nsia-banque.com", "nsiabanque.com", "nsia.fr"}},
	{"coris", []string{"coris-bank.com", "corisbank.com", "corisbankci.com", "coris.ci"}},
	{"bceao", []string{"bceao.org", "bceao.int"}},
	{"bicici", []string{"bicici.com", "bicici.ci", "sgci.com", "societegenerale.ci",
		"societegenerale.com"}},
	{"westernunion", []string{"westernunion.com", "westernunion.fr", "wu.com"}},
	{"moneygram", []string{"moneygram.com", "moneygram.fr"}},
	{"worldremit", []string{"worldremit.com", "worldremit.fr"}},
	{"paypal", []string{"paypal.com", "paypal.fr", "paypal-objects.com"}},
}

// sensitiveWords — le lexique de l'arnaque (règle B) : sous-chaînes
// minuscules, sans accents (les labels DNS sont en ASCII — « securise » dit
// « sécurisé » une fois l'accent retiré).
var sensitiveWords = []string{
	"money", "monnaie", "cash", "pay", "paiement", "payment", "wallet",
	"portefeuille", "compte", "account", "recharge", "transfert", "transfer",
	"envoi", "retrait", "withdraw", "depot", "otp", "code", "pin",
	"plafond", "limite", "kyc", "identite", "bonus", "cadeau", "gain", "promo",
	"secure", "securise", "security", "verif", "valid", "confirm", "unlock",
	"debloc", "reset", "recuper", "recover", "support", "service", "aide",
	"help", "client", "portal", "portail", "espace", "login", "connexion",
	"signin", "auth", "update", "miseajour", "alerte", "alert", "suspension",
	"bloque", "suspendu", "urgence",
}

// abusedTLDs — les suffixes bon marché de l'industrie du phishing (règle A) :
// la marque EXACTE sur l'un de ces suffixes est une usurpation jusqu'à preuve
// du contraire (aucune banque africaine ne s'appelle « ecobank.xyz »).
var abusedTLDs = map[string]bool{
	"xyz": true, "top": true, "tk": true, "ml": true, "ga": true, "cf": true,
	"gq": true, "icu": true, "buzz": true, "click": true, "link": true,
	"live": true, "online": true, "site": true, "space": true, "store": true,
	"tech": true, "website": true, "work": true, "club": true, "vip": true,
	"win": true, "bid": true, "stream": true, "download": true, "racing": true,
	"party": true, "review": true, "science": true, "host": true, "date": true,
	"faith": true, "cricket": true, "loan": true, "men": true, "mom": true,
	"pw": true, "cc": true, "su": true, "rest": true, "monster": true,
	"cfd": true, "sbs": true, "cam": true, "today": true, "cyou": true,
	"bond": true, "lol": true, "uno": true,
}

// publicSuffixSecondLabel — quand l'avant-dernier label est l'un de ceux-ci,
// le domaine enregistrable compte TROIS labels (« example.co.uk »).
var publicSuffixSecondLabel = map[string]bool{
	"co": true, "com": true, "net": true, "org": true, "gov": true, "edu": true,
	"ac": true,
}

// LookalikeBrand — la marque usurpée par ce nom, ou "" si le nom est sain.
// Le nom entrant est en minuscules sans point final (ParseQuery normalise ;
// ici on re-normalise par défense).
func LookalikeBrand(qname string) string {
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(qname), "."))
	if d == "" || len(d) > 253 {
		return ""
	}
	labels := strings.Split(d, ".")
	if len(labels) < 2 {
		return ""
	}
	// Domaine enregistrable + label + suffixe.
	var registrable, label, tld string
	if len(labels) >= 3 && publicSuffixSecondLabel[labels[len(labels)-2]] {
		registrable = strings.Join(labels[len(labels)-3:], ".")
		label = labels[len(labels)-3]
		tld = strings.Join(labels[len(labels)-2:], ".")
	} else {
		registrable = strings.Join(labels[len(labels)-2:], ".")
		label = labels[len(labels)-2]
		tld = labels[len(labels)-1]
	}
	// 2. Domaine officiel → sain.
	for i := range mobileMoneyBrands {
		for _, l := range mobileMoneyBrands[i].Legit {
			if registrable == l {
				return ""
			}
		}
	}
	// Jeton compact (sans séparateurs) du label et sa forme confusables
	// normalisée — la comparaison se fait sur l'une OU l'autre.
	compact := collapse(label)
	norm := normalizeConfusables(compact)
	for i := range mobileMoneyBrands {
		b := &mobileMoneyBrands[i]
		// Porte d'entrée : le label contient le jeton, ou sa forme normalisée
		// le contient, ou il en est une variante proche (règle C, jeton long).
		near := len(b.Token) >= 8 && len(norm) >= 5 && editDistanceAtMost1(norm, b.Token)
		if !strings.Contains(compact, b.Token) && !strings.Contains(norm, b.Token) && !near {
			continue
		}
		// Confusables exacts (« m0ov », « 0rangemoney », « wav3 ») : usurpation
		// sur TOUT suffixe — un mot légitime ne s'écrit pas avec des chiffres.
		if compact != b.Token && norm == b.Token {
			return b.Token
		}
		// A. marque exacte sur suffixe abusé, ou marque + chiffres partout.
		if compact == b.Token {
			if abusedTLDs[tld] {
				return b.Token
			}
			continue
		}
		if rest := strings.TrimPrefix(compact, b.Token); rest != "" && isAllDigits(rest) && len(rest) <= 3 {
			return b.Token // « ecobank2.com »
		}
		// B. jeton + mot sensible (le lexique de l'arnaque).
		for _, w := range sensitiveWords {
			if strings.Contains(compact, w) || strings.Contains(norm, w) {
				return b.Token
			}
		}
		// C. variante proche : UNE édition d'écart sur un jeton LONG (≥ 8 —
		//    « orangemoney », « westernunion » : un mot réel n'en est pas à une
		//    lettre ; « orange » ou « ecobank » sont trop courts : « oranges »
		//    existerait) et un label sans séparateur (« orangemonney », pas
		//    « orange-fruit »).
		if near && !strings.ContainsAny(label, "-_.") {
			return b.Token
		}
	}
	return ""
}

// collapse — minuscules, séparateurs retirés (« orange-money » →
// « orangemoney »), pour comparer un label à un jeton.
func collapse(s string) string {
	return strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(strings.ToLower(s))
}

// normalizeConfusables — les substitutions favorites des kits de phishing :
// 0→o, 1→l, 3→e, 4→a, 5→s, 7→t, 8→b, @→a, $→s, |→l, !→i, vv→w.
func normalizeConfusables(s string) string {
	s = strings.ReplaceAll(s, "vv", "w")
	return strings.NewReplacer(
		"0", "o", "1", "l", "3", "e", "4", "a", "5", "s", "7", "t",
		"8", "b", "@", "a", "$", "s", "|", "l", "!", "i",
	).Replace(s)
}

// isAllDigits — « 2 », « 12 », « 007 ».
func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// editDistanceAtMost1 — vraie distance de Levenshtein ≤ 1 entre deux chaînes
// de longueur quelconque (même longueur : une substitution ; écart d'un :
// une insertion ou une suppression ; au-delà : faux).
func editDistanceAtMost1(a, b string) bool {
	if a == b {
		return true
	}
	la, lb := len(a), len(b)
	if la > lb {
		a, b, la, lb = b, a, lb, la
	}
	if lb-la > 1 {
		return false
	}
	// a est la plus courte (ou égale).
	i, j := 0, 0
	diff := 0
	for i < la && j < lb {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		diff++
		if diff > 1 {
			return false
		}
		if la == lb { // substitution
			i++
			j++
		} else { // insertion dans b
			j++
		}
	}
	if j < lb || i < la {
		diff++
	}
	return diff <= 1
}
