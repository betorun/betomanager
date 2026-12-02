package iam

import (
	"testing"

	"github.com/google/uuid"
)

func TestGestureFingerprint(t *testing.T) {
	a, _, _ := GestureFingerprint("post", "/admin/x", []byte(`{"amount": 10, "reason":"geste"}`))
	b, _, _ := GestureFingerprint("POST", "/admin/x", []byte(`{"reason":"geste","amount":10}`))
	if a != b {
		t.Fatal("l'ordre des champs et la casse de la méthode ne comptent pas")
	}
	c, _, _ := GestureFingerprint("POST", "/admin/x", []byte(`{"reason":"geste","amount":11}`))
	d, _, _ := GestureFingerprint("POST", "/admin/y", []byte(`{"reason":"geste","amount":10}`))
	if a == c || a == d {
		t.Fatal("un autre montant ou une autre adresse : une autre empreinte")
	}

	_, sum, replayable := GestureFingerprint("PUT", "/admin/clusters/k/kubeconfig",
		[]byte(`{"kubeconfig":"apiVersion: v1…","context":{"admin_token":"t"},"name":"k"}`))
	if replayable || sum["kubeconfig"] != redacted || sum["name"] != "k" {
		t.Fatalf("résumé : %v", sum)
	}
	if ctx, _ := sum["context"].(map[string]any); ctx["admin_token"] != redacted {
		t.Fatalf("secret imbriqué : %v", sum)
	}
	_, sum, replayable = GestureFingerprint("POST", "/x", []byte(`{"amount":5,"reason":"r"}`))
	if !replayable || sum["reason"] != "r" {
		t.Fatalf("rien de secret : rejouable (%v)", sum)
	}
	_, _, replayable = GestureFingerprint("POST", "/x", []byte("pas du json"))
	if replayable {
		t.Fatal("corps non JSON : jamais rejoué par la console")
	}
	_, _, replayable = GestureFingerprint("POST", "/x", nil)
	if !replayable {
		t.Fatal("sans corps : rejouable")
	}
}

// Clés qui ne diffèrent que par la casse : encoding/json garde la dernière ;
// deux ordres différents sont deux gestes différents (audit lot 8).
func TestGestureFingerprint_AmbiguousKeys(t *testing.T) {
	safe := `{"Permissions":["clusters.clusters.setCredentials"],"permissions":["clusters.clusters.list"]}`
	evil := `{"permissions":["clusters.clusters.list"],"Permissions":["clusters.clusters.setCredentials"]}`
	a, _, _ := GestureFingerprint("PATCH", "/admin/operator-roles/x", []byte(safe))
	b, _, _ := GestureFingerprint("PATCH", "/admin/operator-roles/x", []byte(evil))
	if a == b {
		t.Fatal("deux ordres de clés ambiguës donnent la même empreinte")
	}
	for body, want := range map[string]bool{
		safe:                                  true,
		`{"a":{"x":1,"X":2}}`:                 true,
		`{"a":[{"k":1},{"k":2}],"b":1}`:       false,
		`{"a":{"x":1},"x":2}`:                 false,
		`[{"a":1},{"A":1}]`:                   false,
		`{"a":1,"b":{"c":[1,{"d":2}]}}`:       false,
		`{"a":1,"b":{"c":[1,{"d":2}]},"A":0}`: true,
	} {
		if got := ambiguousKeys([]byte(body)); got != want {
			t.Errorf("ambiguousKeys(%s) = %v, attendu %v", body, got, want)
		}
	}
}

func TestApprovalBenefits(t *testing.T) {
	u := uuid.MustParse("11111111-1111-1111-1111-111111111111")
	r := approvalRow{Target: UserPrincipal(u).String()}
	if !r.benefits(u) {
		t.Fatal("la personne visée n'approuve pas")
	}
	r = approvalRow{Summary: []byte(`{"members":["11111111-1111-1111-1111-111111111111"]}`)}
	if !r.benefits(u) {
		t.Fatal("un membre ajouté à l'équipe n'approuve pas")
	}
	r = approvalRow{Summary: []byte(`{"members":["22222222-2222-2222-2222-222222222222"]}`)}
	if r.benefits(u) {
		t.Fatal("une autre personne peut approuver")
	}
}
