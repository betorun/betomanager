package workloads

import (
	"errors"
	"testing"

	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
)

func TestVariablesOpen(t *testing.T) {
	protected := func(managedBy, kind string) (map[string]bool, bool) {
		if managedBy != "app/chatwoot/1" || kind != domain.KindWeb {
			return nil, false
		}
		return map[string]bool{"POSTGRES_PASSWORD": true, "FRONTEND_URL": true}, true
	}
	h := &WorkloadController{ProtectedVariables: protected}
	smtp := domain.PatchVariablesRequest{Env: map[string]string{"SMTP_ADDRESS": "smtp.example.com"},
		Secrets: map[string]string{"SMTP_PASSWORD": "x"}}
	cases := []struct {
		name string
		w    domain.Workload
		req  domain.PatchVariablesRequest
		want error
	}{
		{"conteneur ordinaire", domain.Workload{}, domain.PatchVariablesRequest{Env: map[string]string{"FRONTEND_URL": "x"}}, nil},
		{"variables du client sur une application", domain.Workload{ManagedBy: "app/chatwoot/1", Kind: domain.KindWeb}, smtp, nil},
		{"conteneur antérieur sans sorte = web", domain.Workload{ManagedBy: "app/chatwoot/1"}, smtp, nil},
		{"variable de l'application", domain.Workload{ManagedBy: "app/chatwoot/1", Kind: domain.KindWeb},
			domain.PatchVariablesRequest{Env: map[string]string{"FRONTEND_URL": "https://x"}}, domain.ErrProtectedVariable},
		{"secret de l'application", domain.Workload{ManagedBy: "app/chatwoot/1", Kind: domain.KindWeb},
			domain.PatchVariablesRequest{Secrets: map[string]string{"POSTGRES_PASSWORD": "x"}}, domain.ErrProtectedVariable},
		{"suppression d'une variable de l'application", domain.Workload{ManagedBy: "app/chatwoot/1", Kind: domain.KindWeb},
			domain.PatchVariablesRequest{Unset: []string{"POSTGRES_PASSWORD"}}, domain.ErrProtectedVariable},
		{"cron d'une application", domain.Workload{ManagedBy: "app/chatwoot/1", Kind: domain.KindCron}, smtp, domain.ErrManaged},
		{"porteur d'un service", domain.Workload{ManagedBy: "addon/redis/1", Kind: domain.KindService}, smtp, domain.ErrManaged},
	}
	for _, c := range cases {
		if err := h.variablesOpen(&c.w, c.req); !errors.Is(err, c.want) && !(err == nil && c.want == nil) {
			t.Errorf("%s : %v, attendu %v", c.name, err, c.want)
		}
	}
	if err := (&WorkloadController{}).variablesOpen(&domain.Workload{ManagedBy: "app/chatwoot/1", Kind: domain.KindWeb}, smtp); !errors.Is(err, domain.ErrManaged) {
		t.Errorf("sans règle : %v", err)
	}
}
