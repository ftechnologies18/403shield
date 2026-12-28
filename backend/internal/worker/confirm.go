// Package worker — côté Go de la délégation aux tâches lourdes (N°358).
//
// Règle du statut confirmé : une tâche n'est considérée terminée qu'après
// lecture du statut final EN BASE, par identifiant — jamais via une réponse
// réseau du worker. Un statut terminal constaté deux fois est ignoré : les
// effets de bord liés à la fin (compteur, journal, notification) ne se
// produisent qu'à la PREMIÈRE observation.
package worker

import (
	"context"
	"sync"

	"mikcloud/hotspot-api/internal/store"
)

// JobStore — abstraction de lecture (store.PG réel en production, faux
// store dans les tests de panne).
type JobStore interface {
	JobStatus(ctx context.Context, id string) (store.Job, error)
}

// Confirmer — observateur idempotent des statuts finaux.
type Confirmer struct {
	store JobStore
	// seen — identifiants déjà constatés en statut terminal. L'entrée
	// n'apparaît qu'UNE fois : les observations suivantes renvoient
	// FirstObservation=false (le double statut est ignoré).
	seen sync.Map
}

// NewConfirmer — observateur sur le store donné.
func NewConfirmer(s JobStore) *Confirmer {
	return &Confirmer{store: s}
}

// Outcome — résultat d'une observation.
type Outcome struct {
	Job store.Job
	// Terminal — done ou failed (le job ne bougera plus).
	Terminal bool
	// FirstObservation — vrai UNE seule fois par job : c'est le seul moment
	// où un effet de bord de fin est autorisé (idempotence stricte).
	FirstObservation bool
}

// Observe — lit le statut en base et applique la règle du double statut.
func (c *Confirmer) Observe(ctx context.Context, id string) (Outcome, error) {
	j, err := c.store.JobStatus(ctx, id)
	if err != nil {
		return Outcome{}, err
	}
	out := Outcome{Job: j, FirstObservation: true}
	if j.Status != store.JobDone && j.Status != store.JobFailed {
		return out, nil // encore pending/processing : rien à confirmer
	}
	out.Terminal = true
	if _, loaded := c.seen.LoadOrStore(id, j.Status); loaded {
		out.FirstObservation = false
	}
	return out, nil
}

// Reset — oublie un job (tests et replays administratifs).
func (c *Confirmer) Reset(id string) {
	c.seen.Delete(id)
}
