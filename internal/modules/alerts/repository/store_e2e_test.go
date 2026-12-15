package repository

// Sur un vrai Postgres (migrations complètes). Ignoré sans ALERTS_E2E_DSN :
//
//	ALERTS_E2E_DSN=postgres://… go test ./internal/modules/alerts/ -run E2E -count=1 -v

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/modules/alerts/service"
)

func e2eDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := os.Getenv("ALERTS_E2E_DSN")
	if dsn == "" {
		t.Skip("ALERTS_E2E_DSN not set")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return db
}

func TestE2E_ClaimThrottles(t *testing.T) {
	db := e2eDB(t)
	s := NewStore(db)
	ctx := context.Background()
	subject := uuid.New()
	t.Cleanup(func() { db.Exec(`DELETE FROM alert_deliveries WHERE subject_id = ?`, subject) })

	ok, err := s.Claim(ctx, subject, service.KindWorkloadIncident, time.Hour)
	require.NoError(t, err)
	assert.True(t, ok, "premier envoi")
	ok, err = s.Claim(ctx, subject, service.KindWorkloadIncident, time.Hour)
	require.NoError(t, err)
	assert.False(t, ok, "dans la période")
	ok, err = s.Claim(ctx, subject, service.KindBuildFailed, time.Hour)
	require.NoError(t, err)
	assert.True(t, ok, "autre type")

	require.NoError(t, db.Exec(`UPDATE alert_deliveries SET sent_at = now() - interval '2 hours' WHERE subject_id = ?`, subject).Error)
	ok, err = s.Claim(ctx, subject, service.KindWorkloadIncident, time.Hour)
	require.NoError(t, err)
	assert.True(t, ok, "période écoulée")
}

// Les owners d'un projet existant : lus via iam_bindings.
func TestE2E_RecipientsAndProjectName(t *testing.T) {
	db := e2eDB(t)
	var row struct {
		ID   uuid.UUID
		Name string
	}
	require.NoError(t, db.Raw(`SELECT p.id, p.name FROM projects p
		JOIN iam_bindings b ON b.resource_name = 'projects/' || p.id::text AND b.role = 'roles/owner' LIMIT 1`).Scan(&row).Error)
	if row.ID == uuid.Nil {
		t.Skip("aucun projet avec owner dans cette base")
	}
	s := NewStore(db)
	owners, err := s.Recipients(context.Background(), row.ID)
	require.NoError(t, err)
	require.NotEmpty(t, owners)
	assert.NotEmpty(t, owners[0].Email)
	name, err := s.ProjectName(context.Background(), row.ID)
	require.NoError(t, err)
	assert.Equal(t, row.Name, name)
}

// Webhooks d'organisation (ADR 0029 de Bisonet, lot 4) : alertes choisies,
// 5 au plus, un webhook appartient à un projet OU à une organisation.
func TestE2E_OrgWebhooks(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	var orgID string
	require.NoError(t, db.Raw(`SELECT id::text FROM organizations LIMIT 1`).Row().Scan(&orgID))
	org, err := uuid.Parse(orgID)
	require.NoError(t, err)
	t.Cleanup(func() { db.Exec(`DELETE FROM alert_webhooks WHERE organization_id = ?`, org) })
	db.Exec(`DELETE FROM alert_webhooks WHERE organization_id = ?`, org)

	var hits []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits = append(hits, r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	s := &service.WebhookService{DB: db, Sealer: plain{}, Client: srv.Client()}
	// L'adresse du serveur d'essai (127.0.0.1) serait refusée à la
	// création : on la pose ensuite directement.
	mk := func(name string, events []string) uuid.UUID {
		w, err := s.CreateOrg(ctx, org, "user:x", service.CreateOrgWebhookRequest{
			CreateWebhookRequest: service.CreateWebhookRequest{Name: name, Kind: service.WebhookMattermost, URL: "https://chat.example.org/hooks/" + name},
			Events:               events})
		require.NoError(t, err)
		require.NoError(t, db.Exec(`UPDATE alert_webhooks SET url_sealed = ? WHERE id = ?`, []byte(srv.URL+"/"+name), w.ID).Error)
		return w.ID
	}
	all := mk("defaut", nil)
	acl := mk("regles", []string{service.EventACLUpdated})

	l, err := s.ListOrg(ctx, org)
	require.NoError(t, err)
	require.Len(t, l.Webhooks, 2)
	assert.Equal(t, service.DefaultOrgEvents, []string(l.Webhooks[0].Events))
	assert.Equal(t, service.OrgEvents, l.Events)

	texts := map[i18n.Locale][2]string{i18n.FR: {"titre", "texte"}, i18n.EN: {"title", "text"}}
	s.SendOrg(ctx, org, service.KindBisonetOffline, uuid.New(), "srv", "Bomba", "https://mesh/app", texts)
	assert.Equal(t, []string{"/defaut"}, hits, "hors ligne : seulement le webhook qui l'a choisi")
	hits = nil
	s.SendOrg(ctx, org, service.KindBisonetPolicy, org, "", "Bomba", "https://mesh/app", texts)
	assert.ElementsMatch(t, []string{"/defaut", "/regles"}, hits)
	hits = nil
	s.SendOrg(ctx, org, service.KindBisonetEnrolled, uuid.New(), "pc", "Bomba", "https://mesh/app", texts)
	assert.Empty(t, hits, "appareil inscrit : choisi par aucun")

	w, err := s.SetOrgEvents(ctx, org, acl, []string{})
	require.NoError(t, err)
	assert.Empty(t, w.Events, "pause")
	s.SendOrg(ctx, org, service.KindBisonetPolicy, org, "", "Bomba", "https://mesh/app", texts)
	assert.Equal(t, []string{"/defaut"}, hits)
	_, err = s.SetOrgEvents(ctx, uuid.New(), all, []string{service.EventNodePending})
	assert.ErrorIs(t, err, service.ErrWebhookNotFound, "webhook d'une autre organisation")

	var status string
	require.NoError(t, db.Raw(`SELECT last_status FROM alert_webhooks WHERE id = ?`, all).Scan(&status).Error)
	assert.Equal(t, "ok", status)

	for i := 0; i < 3; i++ {
		mk("w"+string(rune('a'+i)), nil)
	}
	_, err = s.CreateOrg(ctx, org, "user:x", service.CreateOrgWebhookRequest{
		CreateWebhookRequest: service.CreateWebhookRequest{Name: "trop", Kind: service.WebhookDiscord, URL: "https://discord.com/api/webhooks/1/x"}})
	assert.ErrorIs(t, err, service.ErrWebhookLimit)

	require.NoError(t, s.DeleteOrg(ctx, org, all))
	assert.ErrorIs(t, s.DeleteOrg(ctx, org, all), service.ErrWebhookNotFound)

	// Ni projet ni organisation, ou les deux : refusé par la base.
	err = db.Exec(`INSERT INTO alert_webhooks (id, name, kind, url_sealed, url_hint) VALUES (?, 'x', 'json', '\x00', 'h')`, uuid.New()).Error
	assert.Error(t, err)
}

// Webhooks d'un projet : inchangés après la migration 107.
func TestE2E_ProjectWebhooksStillWork(t *testing.T) {
	db := e2eDB(t)
	ctx := context.Background()
	var pid string
	require.NoError(t, db.Raw(`SELECT id::text FROM projects LIMIT 1`).Row().Scan(&pid))
	project := uuid.MustParse(pid)
	s := &service.WebhookService{DB: db, Sealer: plain{}}
	w, err := s.Create(ctx, project, "user:x", service.CreateWebhookRequest{Name: "discord", Kind: service.WebhookDiscord,
		URL: "https://discord.com/api/webhooks/1/abcd"})
	require.NoError(t, err)
	t.Cleanup(func() { db.Exec(`DELETE FROM alert_webhooks WHERE id = ?`, w.ID) })
	l, err := s.List(ctx, project)
	require.NoError(t, err)
	var found bool
	for _, x := range l.Webhooks {
		if x.ID == w.ID {
			found = true
			assert.Nil(t, x.Events, "pas de choix d'alertes pour un projet")
		}
	}
	assert.True(t, found)
	var orgCol *string
	require.NoError(t, db.Raw(`SELECT organization_id::text FROM alert_webhooks WHERE id = ?`, w.ID).Row().Scan(&orgCol))
	assert.Nil(t, orgCol)
	require.NoError(t, s.Delete(ctx, project, w.ID))
}

type plain struct{}

func (plain) Seal(p []byte, _ string) ([]byte, error) { return append([]byte{}, p...), nil }
func (plain) Open(p []byte, _ string) ([]byte, error) { return append([]byte{}, p...), nil }
