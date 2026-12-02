package router

import (
	"testing"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/iam"
)

// Audit lot 8 : la condition « 2? » lit le corps comme le handler ; un corps
// qu'elle ne sait pas lire exige la validation (jamais « non » par défaut).
func TestDecodeLikeHandler(t *testing.T) {
	var bindings struct {
		Bindings []iam.StaffBinding `json:"bindings"`
	}
	ok := decodeLikeHandler([]byte(`{"bindings":[{"role":"roles/platform.sre","resource":"platform"}],"members":"x"}`), &bindings)
	if !ok || len(bindings.Bindings) != 1 {
		t.Fatal("un champ étranger au geste (ignoré par le handler) ne doit pas masquer les rôles donnés")
	}
	if decodeLikeHandler([]byte(`{"bindings":[]} {}`), &bindings) {
		t.Fatal("une seconde valeur après le JSON : illisible, validation exigée")
	}
	if decodeLikeHandler([]byte(`{"bindings":1}`), &bindings) {
		t.Fatal("champ du geste mal typé : illisible, validation exigée")
	}
	var members struct {
		Members []uuid.UUID `json:"members"`
	}
	if !decodeLikeHandler([]byte(`{"members":[],"bindings":1}`), &members) {
		t.Fatal("la route des membres ne lit que les membres")
	}
}
