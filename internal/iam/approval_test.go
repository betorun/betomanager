package iam

import "testing"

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
