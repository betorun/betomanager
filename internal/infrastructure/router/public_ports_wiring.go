package router

import (
	"context"

	"github.com/google/uuid"
	"gorm.io/gorm"

	billingSvc "github.com/thekrauss/kubemanager/internal/modules/billing/service"
	workloadsDomain "github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
	workloadsRepo "github.com/thekrauss/kubemanager/internal/modules/workloads/repository"
	workloadsSvc "github.com/thekrauss/kubemanager/internal/modules/workloads/service"
)

// wirePublicPorts : ports publics TCP et UDP (ADR 0027). Coupés tant que
// kubernetes.public_ports_enabled est faux (plage pas encore ouverte sur le
// serveur du cluster) ; une organisation publie seulement si l'équipe l'a
// autorisée, avec un solde positif.
func (a *App) wirePublicPorts(s *workloadsSvc.WorkloadService) {
	if a.DB == nil {
		return
	}
	s.Ports = workloadsRepo.NewPortStore(a.DB)
	s.PortsCfg = &workloadsSvc.PortSettings{Enabled: a.Config.Kubernetes.PublicPortsEnabled}
	if b := a.billingService(); b != nil {
		s.PortsGate = balanceGate{db: a.DB, billing: b}
	}
}

// balanceGate : compte non suspendu et, en facturation réelle prépayée, solde
// (payé et crédits) strictement positif.
type balanceGate struct {
	db      *gorm.DB
	billing *billingSvc.Service
}

func (g balanceGate) CanPublish(ctx context.Context, project uuid.UUID) error {
	var raw string
	if err := g.db.WithContext(ctx).Raw(`SELECT organization_id::text FROM projects WHERE id = ?`, project).Scan(&raw).Error; err != nil {
		return err
	}
	org, err := uuid.Parse(raw)
	if err != nil {
		return err
	}
	acc, err := g.billing.Ledger.Account(ctx, org)
	if err != nil {
		return err
	}
	switch {
	case acc.SuspendedAt != nil:
		return workloadsDomain.ErrPublicPortsRequirements
	case !acc.Charging, acc.Postpaid:
		// Avant-première (rien n'est débité) ou ligne de crédit : pas de
		// condition de solde ; l'autorisation de l'équipe reste exigée.
		return nil
	}
	cash, credit, err := g.billing.Ledger.Balances(ctx, org)
	if err != nil {
		return err
	}
	if cash+credit <= 0 {
		return workloadsDomain.ErrPublicPortsRequirements
	}
	return nil
}
