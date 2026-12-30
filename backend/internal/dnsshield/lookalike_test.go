package dnsshield

import (
	"testing"
	"time"

	"mikcloud/hotspot-api/internal/model"
)

func TestLookalikeBrand(t *testing.T) {
	cases := []struct {
		name  string
		brand string
	}{
		// Usurpations — la marque + le lexique de l'arnaque, sur tout suffixe.
		{"orange-money-secure.com", "orange"},
		{"orange-money-secure.com", "orangemoney"},
		{"wave-verification.net", "wave"},
		{"mtnmomo-login.com", "mtnmomo"},
		{"moovmoney-recharge.com", "moovmoney"},
		{"ecobank-account-update.com", "ecobank"},
		{"westernunion-transfer.biz", "westernunion"},
		{"paypal-otp-check.com", "paypal"},
		// Confusables.
		{"0rangemoney.com", "orange"},
		{"wav3-secure.com", "wave"},
		{"m0ov.com", "moov"},
		// Variante proche (une édition) sur un label sans séparateur.
		{"orangemonney.com", "orangemoney"},
		// Marque exacte sur un suffixe abusé, ou marque + chiffres.
		{"ecobank.xyz", "ecobank"},
		{"orange.tk", "orange"},
		{"wave2.com", "wave"},
		{"nsia22.com", "nsia"},
		// Sous-domaines : la décision se prend sur le domaine enregistrable.
		{"www.orange-money-secure.com", "orange"},
	}
	for _, c := range cases {
		if got := LookalikeBrand(c.name); got == "" {
			t.Errorf("%s : usurpation attendue (marque %s), rien détecté", c.name, c.brand)
		}
	}
	sane := []string{
		// Domaines officiels des marques (jamais un faux positif).
		"orange.com", "www.orange.ci", "orangemoney.com", "mtn.com", "mtnmomo.com",
		"moov-africa.com", "wave.com", "ecobank.com", "nsia.ci", "coris-bank.com",
		"bicici.com", "westernunion.com", "moneygram.com", "paypal.com",
		"worldremit.com", "bceao.org",
		// Mots courants qui CONTIENNENT un jeton sans indice d'arnaque.
		"orangefruit.com", "orange-juice.com", "oranges.com", "wavehouse.com", "waveapps.com",
		"example.com", " wikipedia.org", "victoria.com", "momofaktura.com",
		// Marque exacte sur un suffixe ordinaire (pas abusé) : pas d'indice.
		"orange.de", "wave.io",
	}
	for _, n := range sane {
		if got := LookalikeBrand(n); got != "" {
			t.Errorf("%s : sain attendu, got %q", n, got)
		}
	}
}

func TestDecideBlocksLookalikeAtThreatsLevel(t *testing.T) {
	now := time.Now().UTC()
	threats := &model.DnsProfile{Level: model.DnsLevelThreats}
	if v, why := DecideDetailed(threats, "orange-money-secure.com", now); v != VerdictBlock || why != ReasonLookalike {
		t.Fatalf("threats doit bloquer l'usurpation, got %d/%s", v, why)
	}
	off := &model.DnsProfile{Level: model.DnsLevelOff}
	if v, _ := DecideDetailed(off, "orange-money-secure.com", now); v != VerdictAllow {
		t.Fatalf("off ne filtre pas, got %d", v)
	}
	exempt := &model.DnsProfile{Level: model.DnsLevelThreats, AllowRules: "orange-money-secure.com"}
	if v, _ := DecideDetailed(exempt, "orange-money-secure.com", now); v != VerdictAllow {
		t.Fatalf("l'allowlist dépasse tout, got %d", v)
	}
}

func TestEditDistanceAtMost1(t *testing.T) {
	yes := [][2]string{{"abc", "abc"}, {"abc", "abd"}, {"abc", "abxc"}, {"abc", "ac"}, {"orangemoney", "orangemonney"}}
	no := [][2]string{{"abc", "xyz"}, {"abc", "abcdef"}, {"orange", "orangess"}, {"", "ab"}}
	// « oranges » est à UNE édition de « orange » : la distance est bonne,
	// c'est la RÈGLE C (jeton < 8) qui protège le mot réel — cf. LookalikeBrand.
	if !editDistanceAtMost1("orange", "oranges") {
		t.Errorf("oranges : distance 1 attendue (la protection est le seuil de jeton, pas la distance)")
	}
	for _, p := range yes {
		if !editDistanceAtMost1(p[0], p[1]) || !editDistanceAtMost1(p[1], p[0]) {
			t.Errorf("%q / %q : distance ≤ 1 attendue", p[0], p[1])
		}
	}
	for _, p := range no {
		if editDistanceAtMost1(p[0], p[1]) || editDistanceAtMost1(p[1], p[0]) {
			t.Errorf("%q / %q : distance > 1 attendue", p[0], p[1])
		}
	}
}

func TestNormalizeConfusables(t *testing.T) {
	for in, want := range map[string]string{"0range": "orange", "wav3": "wave", "m0ov": "moov", "ec0bank": "ecobank", "vvave": "wave", "paypa1": "paypal"} {
		if got := normalizeConfusables(collapse(in)); got != want {
			t.Errorf("%s : %q attendu, got %q", in, want, got)
		}
	}
}
