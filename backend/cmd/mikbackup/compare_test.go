package main

import (
	"testing"
)

// TestCompareBackupsPur — la fonction de comparaison détecte table absente,
// nombre de lignes différent, contenu différent — et ignore generated_at.
func TestCompareBackupsPur(t *testing.T) {
	mk := func(rows ...string) map[string]backupTable {
		return map[string]backupTable{"users": {Rows: rows}}
	}
	// Identiques (dates différentes ignorées).
	diff, _ := compareBackups(
		&backupFile{GeneratedAt: "t1", Tables: mk(`{"id":1}`)},
		&backupFile{GeneratedAt: "t2", Tables: mk(`{"id":1}`)},
	)
	if diff != 0 {
		t.Fatalf("identiques attendus, obtenu %d différences", diff)
	}
	// Contenu différent.
	diff, _ = compareBackups(
		&backupFile{Tables: mk(`{"id":1}`)},
		&backupFile{Tables: mk(`{"id":2}`)},
	)
	if diff != 1 {
		t.Fatalf("contenu différent attendu, obtenu %d", diff)
	}
	// Nombre de lignes différent.
	diff, _ = compareBackups(
		&backupFile{Tables: mk(`{"id":1}`)},
		&backupFile{Tables: mk(`{"id":1}`, `{"id":2}`)},
	)
	if diff != 1 {
		t.Fatalf("nombre de lignes différent attendu, obtenu %d", diff)
	}
	// Table absente d'un côté.
	diff, _ = compareBackups(
		&backupFile{Tables: mk(`{"id":1}`)},
		&backupFile{Tables: map[string]backupTable{}},
	)
	if diff != 1 {
		t.Fatalf("table absente attendue, obtenu %d", diff)
	}
}
