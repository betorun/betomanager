package repository_test

// Consommation jour par jour et rythme moyen des 7 derniers jours (ADR 0022,
// lot A), sur un vrai Postgres (IAM_E2E=1).

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
	"github.com/thekrauss/kubemanager/internal/modules/billing/repository"
)

func TestE2E_DailyAndAverage(t *testing.T) {
	db, org, project := e2e(t)
	ctx := context.Background()
	now := time.Date(2031, 3, 10, 14, 20, 0, 0, time.UTC)
	s := walletService(db, &now, &fakePayments{status: "succeeded"})
	store := repository.New(db)

	// Un conteneur à 10 l'heure pendant 3 jours entiers, puis à 40 l'heure
	// depuis minuit ; une minute de build hier (hors rythme horaire).
	web, build := uuid.New(), uuid.New()
	var lines []domain.Usage
	line := func(h time.Time, meter domain.Meter, id uuid.UUID, amount domain.Milli) {
		lines = append(lines, domain.Usage{Hour: h, OrganizationID: org, ProjectID: project, Meter: meter, ResourceID: id,
			ResourceName: "web", Quantity: 1, UnitPrice: amount, Amount: amount, Currency: "XAF", CatalogVersion: "1"})
	}
	today := time.Date(2031, 3, 10, 0, 0, 0, 0, time.UTC)
	for h := today.Add(-72 * time.Hour); h.Before(today); h = h.Add(time.Hour) {
		line(h, domain.MeterCompute, web, domain.FromUnits(10))
	}
	for h := today; !h.After(now.Truncate(time.Hour)); h = h.Add(time.Hour) {
		line(h, domain.MeterCompute, web, domain.FromUnits(40))
	}
	line(today.Add(-10*time.Hour), domain.MeterBuildMinutes, build, domain.FromUnits(500))
	require.NoError(t, store.RecordUsage(ctx, lines))

	d, err := s.Daily(ctx, org, 5)
	require.NoError(t, err)
	require.Len(t, d.Days, 5)
	assert.Equal(t, "2031-03-06", d.Days[0].Date)
	assert.EqualValues(t, 0, d.Days[0].Total, "jour sans usage : présent, à zéro")
	assert.EqualValues(t, 240, d.Days[1].Total)
	assert.EqualValues(t, 240+500, d.Days[3].Total, "le build compte dans le jour")
	assert.EqualValues(t, 15*40, d.Days[4].Total, "aujourd'hui : 00 h à 14 h")
	require.Len(t, d.Projects, 1)
	assert.Equal(t, project, d.Projects[0].ID)
	assert.NotEmpty(t, d.Projects[0].Name)

	// Rythme moyen : (72 × 10 + 15 × 40) / 87 h × 24, builds exclus.
	want := domain.FromUnits(72*10+15*40) * 24 / 87
	assert.EqualValues(t, want.Units(), d.AveragePerDay)
	w, err := s.Wallet(ctx, org)
	require.NoError(t, err)
	assert.EqualValues(t, want.Units(), w.PerDay)
}
