package domain

import "testing"

func TestProtectedVariables(t *testing.T) {
	for id, want := range map[string][]string{
		"wordpress": {"WORDPRESS_DB_HOST", "WORDPRESS_DB_PASSWORD", "WORDPRESS_AUTH_KEY", "BISORUN_SETUP_TOKEN"},
		"dolibarr":  {"DOLI_DB_HOST", "DOLI_DB_PASSWORD", "BISORUN_CRON_TOKEN"},
	} {
		got, ok := ProtectedVariables("app/"+id+"/00000000-0000-0000-0000-000000000001", "web")
		if !ok {
			t.Fatalf("%s : refusé", id)
		}
		for _, k := range want {
			if !got[k] {
				t.Errorf("%s : %s non protégée", id, k)
			}
		}
		if got["SMTP_ADDRESS"] {
			t.Errorf("%s : SMTP_ADDRESS protégée", id)
		}
	}
	// Chatwoot et Odoo (hors catalogue dans certains essais) : par le modèle.
	saved := Catalog
	defer func() { Catalog = saved }()
	Catalog = []Template{Chatwoot, Odoo}
	got, ok := ProtectedVariables("app/chatwoot/1", "web")
	if !ok || !got["FRONTEND_URL"] || !got["REDIS_PASSWORD"] || !got["SECRET_KEY_BASE"] || got["SMTP_PASSWORD"] {
		t.Fatalf("chatwoot : %v %v", got, ok)
	}
	if got, ok := ProtectedVariables("app/odoo/1", "web"); !ok || !got["PASSWORD"] || !got["HOST"] {
		t.Fatalf("odoo : %v %v", got, ok)
	}
	for _, c := range [][2]string{{"app/chatwoot/1", "cron"}, {"addon/redis/1", "web"}, {"app/inconnue/1", "web"}, {"", "web"}} {
		if _, ok := ProtectedVariables(c[0], c[1]); ok {
			t.Errorf("%v : ouvert", c)
		}
	}
}
