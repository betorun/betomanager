package service

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// averageWindow : base du rythme moyen (jours restants).
const averageWindow = 7 * 24 * time.Hour

// Daily : consommation jour par jour (UTC) sur les derniers jours, par projet
// et par type de ressource, et ce qui a été débité chaque jour.
func (s *Service) Daily(ctx context.Context, org uuid.UUID, days int) (*domain.DailyResponse, error) {
	if days <= 0 {
		days = 30
	}
	if days > domain.DailyMaxDays {
		days = domain.DailyMaxDays
	}
	c, err := s.catalog(ctx, org)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from, to := today.AddDate(0, 0, -(days - 1)), today.AddDate(0, 0, 1)
	amounts, err := s.Store.DailyAmounts(ctx, org, from, to)
	if err != nil {
		return nil, err
	}
	charges, err := s.Ledger.DailyCharges(ctx, org, from, to)
	if err != nil {
		return nil, err
	}
	perDay, err := s.perDay(ctx, org, s.now())
	if err != nil {
		return nil, err
	}
	out := &domain.DailyResponse{Currency: c.Currency, Days: make([]domain.DailyDay, days),
		Projects: []domain.DailyProject{}, AveragePerDay: perDay.Units()}
	index := make(map[string]int, days)
	for i := range days {
		d := from.AddDate(0, 0, i).Format("2006-01-02")
		out.Days[i] = domain.DailyDay{Date: d, Lines: []domain.DailyLine{}, Charged: charges[d].Units()}
		index[d] = i
	}
	totals := make([]domain.Milli, days)
	seen := map[uuid.UUID]bool{}
	var ids []uuid.UUID
	for _, a := range amounts {
		i, ok := index[a.Day.Format("2006-01-02")]
		if !ok || a.Amount == 0 {
			continue
		}
		out.Days[i].Lines = append(out.Days[i].Lines, domain.DailyLine{ProjectID: a.ProjectID, Meter: a.Meter, Amount: a.Amount.Units()})
		totals[i] += a.Amount
		if !seen[a.ProjectID] {
			seen[a.ProjectID] = true
			ids = append(ids, a.ProjectID)
		}
	}
	for i := range out.Days {
		out.Days[i].Total = totals[i].Units()
	}
	if len(ids) > 0 {
		names, err := s.Inventory.ProjectNames(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			out.Projects = append(out.Projects, domain.DailyProject{ID: id, Name: names[id]})
		}
	}
	return out, nil
}
