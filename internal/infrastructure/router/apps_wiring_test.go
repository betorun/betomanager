package router

import (
	"testing"

	addonsDomain "github.com/thekrauss/kubemanager/internal/modules/addons/domain"
	appsDomain "github.com/thekrauss/kubemanager/internal/modules/apps/domain"
)

// Les compagnons d'une application sont des services en taille « mini » :
// l'empreinte comptée par les applications doit suivre le catalogue.
func TestCompanionFootprintMatchesAddonMini(t *testing.T) {
	for _, s := range addonsDomain.Sizes {
		if s.ID == "mini" {
			if s.CPULimit != appsDomain.CompanionCPULimit || s.Memory != appsDomain.CompanionMemory {
				t.Fatalf("mini = %s/%s, applications : %s/%s", s.CPULimit, s.Memory, appsDomain.CompanionCPULimit, appsDomain.CompanionMemory)
			}
			for _, tpl := range []appsDomain.Template{appsDomain.WordPress, appsDomain.Dolibarr, appsDomain.Chatwoot} {
				if (!tpl.Database.Managed() && tpl.Database.Size != "mini") || (tpl.Cache != nil && tpl.Cache.Size != "mini") {
					t.Fatalf("%s : compagnon hors taille mini", tpl.ID)
				}
			}
			return
		}
	}
	t.Fatal("taille mini absente du catalogue des services")
}
