// handlers_dnsshield_admin.go — N°363 — LE CYCLE DE VIE ET LA TRANSPARENCE DU
// BOUCLIER DNS : quatre gestes qui manquaient au produit livré en N°339→349.
//
//  1. SUSPENSION par le PROPRIÉTAIRE (POST /api/dnsshield/profiles/{id}/status,
//     JWT rôle tunnel) : un téléphone perdu, un appareil prêté — le parent
//     coupe le profil SANS le supprimer (son journal, ses règles et ses
//     liaisons maison restent). Un profil suspendu cesse d'être servi par
//     les trois canaux (DoH 404, DoT/UDP53 REFUSED) : l'appareil retombe sur
//     son DNS système — la doctrine « jamais de réponse mensongère ».
//  2. SUSPENSION par la PLATEFORME (GET /api/admin/dnsshield/profiles,
//     POST /api/admin/dnsshield/profiles/{id}/status, rôle 3) : la vue
//     d'exploitation — quel profil, pour quel e-mail, quel niveau, combien de
//     blocages — et le geste d'abus (un profil utilisé pour tester la
//     résilience du résolveur, un abonnement contesté). Le statut « blocked »
//     existait dans le modèle depuis N°339 sans AUCUNE route pour le poser.
//  3. RAPPORT D'ACTIVITÉ (GET /api/dnsshield/profiles/{id}/report?days=30) :
//     le journal brut (100 derniers événements, N°339) ne dit pas GRAND-CHOSE
//     d'un mois ; le rapport agrège — totaux par action (blocage, couvre-feu,
//     usurpation de marque), 20 domaines les plus bloqués, nombre de blocages
//     par jour — la matière première du « rapport de vigilance » d'une école,
//     d'une PME ou d'un parent (l'export CSV/TV en console s'appuie dessus).
//  4. TRANSPARENCE PUBLIQUE (GET /api/public/dns/stats, anonyme, limité) :
//     combien de profils protégés, combien de blocages sur 30 jours, par
//     action, combien de domaines de menaces et de catégories chargés, l'état
//     des canaux et du cache — AUCUNE adresse, AUCUN domaine individuel. C'est
//     l'argument de crédibilité du produit (doctrine « aucun faux chiffre » :
//     les chiffres viennent de la base, pas d'un texte de marketing).
package api

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"mikcloud/hotspot-api/internal/dnsshield"
	"mikcloud/hotspot-api/internal/model"
)

// handleDnsShieldProfileStatus — suspension/réactivation par le propriétaire.
func (a *API) handleDnsShieldProfileStatus(w http.ResponseWriter, r *http.Request) {
	if ok, retry := a.tunnelAction.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", itoa(retryAfter(retry)))
		writeErr(w, http.StatusTooManyRequests, "Trop de demandes — réessayez plus tard")
		return
	}
	c := claimsFrom(r)
	if c == nil || c.Role != "tunnel" {
		writeErr(w, http.StatusForbidden, "Accès réservé à la console tunnel")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	var body struct {
		Status string `json:"status"`
	}
	if decodeBody(r, &body) != nil || !model.ValidDnsProfileStatus(body.Status) {
		writeErr(w, http.StatusBadRequest, "Statut invalide (active | blocked)")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	a.store.Lock()
	defer a.store.Unlock()
	db := a.store.Data()
	client := model.FindTunnelClientByID(db, c.Sub)
	if client == nil || client.Status != model.TunnelClientActive {
		writeErr(w, http.StatusUnauthorized, "Session invalide — reconnectez-vous")
		return
	}
	p := model.FindDnsProfileByID(db, id)
	if p == nil || !strings.EqualFold(p.OwnerEmail, client.Email) {
		writeErr(w, http.StatusNotFound, "Profil introuvable")
		return
	}
	if p.Status != body.Status {
		p.Status = body.Status
		p.UpdatedAt = model.NowISO()
		verb := "réactivé"
		if body.Status == model.DnsProfileBlocked {
			verb = "suspendu"
		}
		a.logActivity(db, model.AccountMainID, "tunnel", "Profil bouclier DNS "+verb+" : «"+p.Name+"» — "+client.Email)
		a.store.Save()
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "status": p.Status})
}

// handleDnsShieldProfileReport — le rapport agrégé d'un profil.
func (a *API) handleDnsShieldProfileReport(w http.ResponseWriter, r *http.Request) {
	if ok, retry := a.tunnelAction.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", itoa(retryAfter(retry)))
		writeErr(w, http.StatusTooManyRequests, "Trop de demandes — réessayez plus tard")
		return
	}
	c := claimsFrom(r)
	if c == nil || c.Role != "tunnel" {
		writeErr(w, http.StatusForbidden, "Accès réservé à la console tunnel")
		return
	}
	days := 30
	switch r.URL.Query().Get("days") {
	case "7":
		days = 7
	case "90":
		days = 90
	}
	id := strings.TrimSpace(r.PathValue("id"))
	a.store.Lock()
	db := a.store.Data()
	client := model.FindTunnelClientByID(db, c.Sub)
	if client == nil || client.Status != model.TunnelClientActive {
		a.store.Unlock()
		writeErr(w, http.StatusUnauthorized, "Session invalide — reconnectez-vous")
		return
	}
	p := model.FindDnsProfileByID(db, id)
	if p == nil || !strings.EqualFold(p.OwnerEmail, client.Email) {
		a.store.Unlock()
		writeErr(w, http.StatusNotFound, "Profil introuvable")
		return
	}
	report := dnsProfileReport(db, p, days, time.Now().UTC())
	a.store.Unlock()
	writeJSON(w, http.StatusOK, report)
}

// dnsReportDomain — un domaine et son nombre de blocages (top 20).
type dnsReportDomain struct {
	Domain string `json:"domain"`
	Count  int    `json:"count"`
}

// dnsProfileReport — l'agrégat (pur, testable) : totaux par action, top
// domaines, blocages par jour (UTC == Africa/Abidjan), sur la fenêtre demandée.
func dnsProfileReport(db *model.DB, p *model.DnsProfile, days int, now time.Time) map[string]any {
	cutoff := now.AddDate(0, 0, -days).Format(time.RFC3339)
	byAction := map[string]int{}
	perDomain := map[string]int{}
	perDay := map[string]int{}
	total := 0
	for i := range db.DnsEvents {
		e := &db.DnsEvents[i]
		if e.ProfileID != p.ID || e.CreatedAt < cutoff {
			continue
		}
		total++
		byAction[e.Action]++
		perDomain[e.Domain]++
		if t, err := time.Parse(time.RFC3339, e.CreatedAt); err == nil {
			perDay[t.UTC().Format("2006-01-02")]++
		}
	}
	top := make([]dnsReportDomain, 0, len(perDomain))
	for d, n := range perDomain {
		top = append(top, dnsReportDomain{Domain: d, Count: n})
	}
	sort.Slice(top, func(i, j int) bool {
		if top[i].Count != top[j].Count {
			return top[i].Count > top[j].Count
		}
		return top[i].Domain < top[j].Domain
	})
	if len(top) > 20 {
		top = top[:20]
	}
	daysOut := make([]map[string]any, 0, days)
	for i := days - 1; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		daysOut = append(daysOut, map[string]any{"day": d, "count": perDay[d]})
	}
	if byAction[model.DnsEventBlocked] == 0 {
		delete(byAction, model.DnsEventBlocked)
	}
	if byAction[model.DnsEventCurfew] == 0 {
		delete(byAction, model.DnsEventCurfew)
	}
	if byAction[model.DnsEventLookalike] == 0 {
		delete(byAction, model.DnsEventLookalike)
	}
	return map[string]any{
		"profileId": p.ID, "name": p.Name, "level": p.Level, "status": p.Status,
		"days": days, "total": total, "byAction": byAction, "topDomains": top, "perDay": daysOut,
		"generatedAt": now.Format(time.RFC3339),
	}
}

// handlePublicDnsStats — la transparence publique (anonyme) : des comptages,
// jamais une adresse ni un domaine individuel.
func (a *API) handlePublicDnsStats(w http.ResponseWriter, r *http.Request) {
	if ok, retry := a.dnsStatus.allow(clientIP(r)); !ok {
		w.Header().Set("Retry-After", itoa(retryAfter(retry)))
		writeErr(w, http.StatusTooManyRequests, "Trop de demandes — réessayez plus tard")
		return
	}
	now := time.Now().UTC()
	cutoff := now.AddDate(0, 0, -30).Format(time.RFC3339)
	a.store.Lock()
	db := a.store.Data()
	activeProfiles := 0
	for i := range db.DnsProfiles {
		if db.DnsProfiles[i].Status == model.DnsProfileActive {
			activeProfiles++
		}
	}
	blocked30d := 0
	byAction := map[string]int{}
	domains := map[string]struct{}{}
	for i := range db.DnsEvents {
		e := &db.DnsEvents[i]
		if e.CreatedAt < cutoff {
			continue
		}
		blocked30d++
		byAction[e.Action]++
		domains[e.Domain] = struct{}{}
	}
	homeBindings := len(db.DnsHomeBindings)
	a.store.Unlock()
	threats, threatsAt := dnsshield.ThreatStats()
	adult, _ := dnsshield.CategoryStats(dnsshield.CategoryAdult)
	gambling, _ := dnsshield.CategoryStats(dnsshield.CategoryGambling)
	hits, misses, entries := dnsshield.CacheStats()
	if blocked30d == 0 {
		byAction = map[string]int{}
	}
	writeJSONCacheable(w, r, http.StatusOK, map[string]any{
		"generatedAt": now.Format(time.RFC3339), "windowDays": 30,
		"activeProfiles": activeProfiles, "homeBindings": homeBindings,
		"blocks30d": blocked30d, "blocksByAction30d": byAction, "distinctBlockedDomains30d": len(domains),
		"threatDomains": threats, "threatsUpdatedAt": isoOrNil(threatsAt),
		"adultDomains": adult, "gamblingDomains": gambling,
		"cache":    map[string]any{"hits": hits, "misses": misses, "entries": entries},
		"channels": map[string]bool{"doh": true, "dot": dotEnabled.Load(), "udp53": udp53Enabled.Load()},
	})
}

// isoOrNil — RFC3339 ou "" (jamais « 0001-01-01 » dans un rapport public).
func isoOrNil(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

// handleAdminDnsProfiles — la vue d'exploitation (rôle 3) : tous les profils,
// avec le compte d'événements ; filtre texte optionnel (?q=).
func (a *API) handleAdminDnsProfiles(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	a.store.Lock()
	db := a.store.Data()
	counts := map[string]int{}
	for i := range db.DnsEvents {
		counts[db.DnsEvents[i].ProfileID]++
	}
	type row struct {
		ID         string `json:"id"`
		PublicID   string `json:"publicId"`
		OwnerEmail string `json:"ownerEmail"`
		Name       string `json:"name"`
		Level      string `json:"level"`
		Status     string `json:"status"`
		Events     int    `json:"events"`
		CreatedAt  string `json:"createdAt"`
	}
	out := make([]row, 0, len(db.DnsProfiles))
	for i := range db.DnsProfiles {
		p := &db.DnsProfiles[i]
		if q != "" && !strings.Contains(strings.ToLower(p.OwnerEmail+" "+p.Name+" "+p.PublicID), q) {
			continue
		}
		out = append(out, row{ID: p.ID, PublicID: p.PublicID, OwnerEmail: p.OwnerEmail, Name: p.Name,
			Level: p.Level, Status: p.Status, Events: counts[p.ID], CreatedAt: p.CreatedAt})
	}
	a.store.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	if len(out) > 500 {
		out = out[:500]
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
}

// handleAdminDnsProfileStatus — suspension/réactivation par la plateforme.
func (a *API) handleAdminDnsProfileStatus(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	var body struct {
		Status string `json:"status"`
	}
	if decodeBody(r, &body) != nil || !model.ValidDnsProfileStatus(body.Status) {
		writeErr(w, http.StatusBadRequest, "Statut invalide (active | blocked)")
		return
	}
	id := strings.TrimSpace(r.PathValue("id"))
	a.store.Lock()
	defer a.store.Unlock()
	db := a.store.Data()
	p := model.FindDnsProfileByID(db, id)
	if p == nil {
		writeErr(w, http.StatusNotFound, "Profil introuvable")
		return
	}
	if p.Status != body.Status {
		p.Status = body.Status
		p.UpdatedAt = model.NowISO()
		verb := "réactivé"
		if body.Status == model.DnsProfileBlocked {
			verb = "suspendu"
		}
		a.logActivity(db, model.AccountMainID, "platform", "Bouclier DNS — profil "+verb+" par la plateforme : «"+p.Name+"» ("+p.OwnerEmail+")")
		a.store.Save()
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": p.ID, "status": p.Status})
}
