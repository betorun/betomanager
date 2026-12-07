package router

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/thekrauss/kubemanager/internal/core/configs"
	identitySvc "github.com/thekrauss/kubemanager/internal/modules/identity/service"
)

// Retours SSO : un par application web, console en tête (ADR 0004 de Bisonet).
func TestSSORedirectURIs(t *testing.T) {
	apps := frontendApps(configs.FrontendConfig{BaseURL: "https://console.test/", Apps: map[string]configs.FrontendApp{
		"mesh": {BaseURL: "https://mesh.test"}, "bisonet": {BaseURL: "https://bisonet.test/"},
	}})
	assert.Equal(t, map[string]identitySvc.FrontendApp{
		"console": {BaseURL: "https://console.test"}, "mesh": {BaseURL: "https://mesh.test"}, "bisonet": {BaseURL: "https://bisonet.test"},
	}, apps)
	assert.Equal(t, []string{
		"https://console.test/auth/sso/callback",
		"https://bisonet.test/auth/sso/callback",
		"https://mesh.test/auth/sso/callback",
	}, ssoRedirectURIs(apps, "https://console.test/"))
	assert.Equal(t, []string{"https://console.test/auth/sso/callback"},
		ssoRedirectURIs(frontendApps(configs.FrontendConfig{BaseURL: "https://console.test"}), "https://console.test"),
		"sans application : inchangé")
}
