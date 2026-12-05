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

// balanceGate : solde (payé et crédits) strictement positif.
type balanceGate struct {
	db      *gorm.DB
	billing *billingSvc.Service
}

func (g balanceGate) CanPublish(ctx context.Context, project uuid.UUID) error {
	var org uuid.UUID
	if err := g.db.WithContext(ctx).Raw(`SELECT organization_id FROM projects WHERE id = ?`, project).Scan(&org).Error; err != nil {
		return err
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
