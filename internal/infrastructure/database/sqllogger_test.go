package database

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Journal SQL de production : ni requêtes ordinaires, ni « record not found »,
// ni valeurs des paramètres ; erreurs et requêtes lentes seulement.
func TestSQLLogger(t *testing.T) {
	ctx := context.Background()
	query := func() (string, int64) { return `SELECT * FROM "sessions" WHERE token_hash = $1`, 1 }

	var out bytes.Buffer
	l := sqlLoggerTo(&out, "")
	l.Trace(ctx, time.Now(), query, nil)
	l.Trace(ctx, time.Now(), query, gorm.ErrRecordNotFound)
	assert.Empty(t, out.String(), "requête ordinaire et record not found : rien")

	l.Trace(ctx, time.Now().Add(-time.Second), query, nil)
	assert.Contains(t, out.String(), "SLOW SQL", "requête lente : journalisée")
	out.Reset()
	l.Trace(ctx, time.Now(), query, errors.New("boom"))
	assert.Contains(t, out.String(), "boom", "erreur : journalisée")

	// Les valeurs ne sont jamais rendues : GORM n'écrit que les « ? ».
	f, ok := l.(gorm.ParamsFilter)
	require.True(t, ok)
	sql, params := f.ParamsFilter(ctx, "SELECT ?", "jeton-secret")
	assert.Equal(t, "SELECT ?", sql)
	assert.Nil(t, params)

	for _, lv := range []string{"silent", "error"} {
		out.Reset()
		sqlLoggerTo(&out, lv).Trace(ctx, time.Now().Add(-time.Second), query, nil)
		assert.Empty(t, out.String(), lv+" : pas de requête lente")
	}
	out.Reset()
	sqlLoggerTo(&out, "info").Trace(ctx, time.Now(), query, nil)
	assert.Contains(t, out.String(), "sessions", "info : toutes les requêtes")
}
