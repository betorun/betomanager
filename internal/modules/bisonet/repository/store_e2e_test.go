package repository

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
)

func e2eStore(t *testing.T) *Store {
	t.Helper()
	if os.Getenv("IAM_E2E") == "" {
		t.Skip("IAM_E2E not set (bash scripts/iam_e2e_db.sh)")
	}
	dsn := "postgres://postgres:pw@127.0.0.1:55433/postgres?sslmode=disable"
	if v := os.Getenv("IAM_E2E_DSN"); v != "" {
		dsn = v
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	return &Store{DB: db}
}

func TestStoreCursorSeenAndCommit(t *testing.T) {
	s := e2eStore(t)
	ctx := context.Background()
	consumer := "test-" + uuid.NewString()[:8]
	id := uuid.NewString()

	cur, err := s.Cursor(ctx, consumer)
	require.NoError(t, err)
	assert.Equal(t, "", cur, "aucun curseur : depuis le début")

	ev := domain.Event{ID: id, Cursor: "c1", Type: "NodeApproved", TenantID: "t1", OccurredAt: time.Now()}
	require.NoError(t, s.Commit(ctx, consumer, ev, "handled"))
	seen, err := s.Seen(ctx, id)
	require.NoError(t, err)
	assert.True(t, seen)
	cur, _ = s.Cursor(ctx, consumer)
	assert.Equal(t, "c1", cur)

	// Relivraison : statut vide, le curseur avance, la ligne vue ne change pas.
	ev.Cursor = "c2"
	require.NoError(t, s.Commit(ctx, consumer, ev, ""))
	require.NoError(t, s.Commit(ctx, consumer, ev, "failed"), "conflit sur event_id ignoré")
	cur, _ = s.Cursor(ctx, consumer)
	assert.Equal(t, "c2", cur)
	var status string
	require.NoError(t, s.DB.Raw(`SELECT status FROM bisonet_events_seen WHERE event_id = ?`, id).Scan(&status).Error)
	assert.Equal(t, "handled", status)

	// Purge : rien de récent n'est oublié, puis tout ce qui précède « demain ».
	n, err := s.PurgeSeen(ctx, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	seen, _ = s.Seen(ctx, id)
	assert.True(t, seen, "purge de %d lignes n'a pas touché l'événement récent", n)
	_, err = s.PurgeSeen(ctx, time.Now().Add(24*time.Hour))
	require.NoError(t, err)
	seen, _ = s.Seen(ctx, id)
	assert.False(t, seen)

	require.NoError(t, s.DB.Exec(`DELETE FROM bisonet_event_cursors WHERE consumer = ?`, consumer).Error)
}

func TestStoreLockIsExclusiveAndReleased(t *testing.T) {
	s := e2eStore(t)
	ctx := context.Background()
	key := "bisonet:test:" + uuid.NewString()

	locked, release, ok, err := s.Lock(ctx, key)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, locked.Err())

	_, _, ok2, err := s.Lock(ctx, key)
	require.NoError(t, err)
	assert.False(t, ok2, "une seule instance tient le verrou")

	release()
	assert.Error(t, locked.Err(), "contexte du verrou annulé à la libération")

	_, release2, ok3, err := s.Lock(ctx, key)
	require.NoError(t, err)
	assert.True(t, ok3, "verrou repris après libération")
	release2()
}
