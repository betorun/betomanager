package repository

import (
	"context"
	"errors"
	"math/rand/v2"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/thekrauss/kubemanager/internal/core/pgerr"
	"github.com/thekrauss/kubemanager/internal/modules/workloads/domain"
)

// PortStore : ports publics des conteneurs (ADR 0027).
type PortStore interface {
	// Active : ports publiés d'un conteneur (par port public).
	Active(ctx context.Context, workload uuid.UUID) ([]domain.PublicPort, error)
	// Usage : ports publiés du projet et plafond du projet.
	Usage(ctx context.Context, project uuid.UUID) (used, max int, err error)
	// OrgEnabled : l'organisation du projet est autorisée par l'équipe.
	OrgEnabled(ctx context.Context, project uuid.UUID) (bool, error)
	// Replace : la liste publiée devient want. Les ports gardés conservent
	// leur port public, les retirés sont rendus, les nouveaux reçoivent un
	// port libre du cluster (hors busy : ports pris hors de la base).
	// ErrPublicPortsLimit au-delà du plafond du projet,
	// ErrPublicPortsExhausted si la plage est pleine.
	Replace(ctx context.Context, in ReplacePorts) (ReplaceResult, error)
	// SetOrgEnabled : autorisation de l'organisation (équipe). false si
	// l'organisation n'existe pas.
	SetOrgEnabled(ctx context.Context, org uuid.UUID, enabled bool) (bool, error)
	// OrgWorkloads : conteneurs de l'organisation qui publient des ports.
	OrgWorkloads(ctx context.Context, org uuid.UUID) ([]uuid.UUID, error)
	// SetProjectMax : plafond du projet (équipe). false si le projet n'existe pas.
	SetProjectMax(ctx context.Context, project uuid.UUID, max int) (bool, error)
}

// ReplacePorts : entrée de Replace.
type ReplacePorts struct {
	Project, Workload uuid.UUID
	ClusterKey        string
	Want              []domain.PublicPortSpec
	By                string
	// Busy : ports publics déjà pris sur le cluster hors de cette table.
	Busy map[int]bool
	Now  time.Time
}

// ReplaceResult : état après Replace.
type ReplaceResult struct {
	Ports           []domain.PublicPort
	Added, Released []domain.PublicPort
}

type gormPortStore struct{ db *gorm.DB }

// NewPortStore : stockage en base.
func NewPortStore(db *gorm.DB) PortStore { return &gormPortStore{db: db} }

func (s *gormPortStore) Active(ctx context.Context, workload uuid.UUID) ([]domain.PublicPort, error) {
	var out []domain.PublicPort
	err := s.db.WithContext(ctx).Where("workload_id = ? AND released_at IS NULL", workload).
		Order("node_port").Find(&out).Error
	return out, err
}

func (s *gormPortStore) Usage(ctx context.Context, project uuid.UUID) (int, int, error) {
	var r struct{ Used, Max int }
	err := s.db.WithContext(ctx).Raw(`SELECT
			(SELECT count(*) FROM public_ports WHERE project_id = p.id AND released_at IS NULL) AS used,
			p.max_public_ports AS max
		FROM projects p WHERE p.id = ?`, project).Scan(&r).Error
	return r.Used, r.Max, err
}

func (s *gormPortStore) OrgEnabled(ctx context.Context, project uuid.UUID) (bool, error) {
	var enabled bool
	err := s.db.WithContext(ctx).Raw(`SELECT COALESCE(o.public_ports_enabled, false)
		FROM projects p JOIN organizations o ON o.id = p.organization_id
		WHERE p.id = ? AND p.deleted_at IS NULL`, project).Scan(&enabled).Error
	return enabled, err
}

func (s *gormPortStore) Replace(ctx context.Context, in ReplacePorts) (ReplaceResult, error) {
	var res ReplaceResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Une publication à la fois par projet : plafond juste.
		var max int
		if err := tx.Raw(`SELECT max_public_ports FROM projects WHERE id = ? FOR UPDATE`, in.Project).Scan(&max).Error; err != nil {
			return err
		}
		var current []domain.PublicPort
		if err := tx.Where("workload_id = ? AND released_at IS NULL", in.Workload).Find(&current).Error; err != nil {
			return err
		}
		want := map[string]bool{}
		for _, p := range in.Want {
			want[portKey(p.Protocol, p.Port)] = true
		}
		kept := map[string]bool{}
		for _, p := range current {
			k := portKey(p.Protocol, p.ContainerPort)
			if want[k] {
				kept[k] = true
				res.Ports = append(res.Ports, p)
				continue
			}
			now := in.Now
			if err := tx.Model(&domain.PublicPort{}).Where("id = ?", p.ID).Update("released_at", now).Error; err != nil {
				return err
			}
			p.ReleasedAt = &now
			res.Released = append(res.Released, p)
		}
		var others int64
		if err := tx.Model(&domain.PublicPort{}).
			Where("project_id = ? AND released_at IS NULL AND workload_id <> ?", in.Project, in.Workload).
			Count(&others).Error; err != nil {
			return err
		}
		if int(others)+len(in.Want) > max && len(in.Want) > len(res.Ports) {
			return domain.ErrPublicPortsLimit
		}
		for _, p := range in.Want {
			if kept[portKey(p.Protocol, p.Port)] {
				continue
			}
			row, err := allocate(tx, in, p)
			if err != nil {
				return err
			}
			res.Ports = append(res.Ports, row)
			res.Added = append(res.Added, row)
		}
		return nil
	})
	if err != nil {
		return ReplaceResult{}, err
	}
	return res, nil
}

// allocate : un port libre au hasard dans la plage, hors ports actifs, rendus
// depuis moins de 7 jours et pris hors de la base. Une collision (autre
// publication au même instant) fait tirer un autre port.
func allocate(tx *gorm.DB, in ReplacePorts, p domain.PublicPortSpec) (domain.PublicPort, error) {
	var taken []int
	if err := tx.Raw(`SELECT node_port FROM public_ports WHERE cluster_key = ?
			AND (released_at IS NULL OR released_at > ?)`,
		in.ClusterKey, in.Now.Add(-domain.PublicPortQuarantine)).Scan(&taken).Error; err != nil {
		return domain.PublicPort{}, err
	}
	busy := map[int]bool{}
	for _, n := range taken {
		busy[n] = true
	}
	for n := range in.Busy {
		busy[n] = true
	}
	free := make([]int, 0, domain.PublicPortMax-domain.PublicPortMin+1)
	for n := domain.PublicPortMin; n <= domain.PublicPortMax; n++ {
		if !busy[n] {
			free = append(free, n)
		}
	}
	rand.Shuffle(len(free), func(i, j int) { free[i], free[j] = free[j], free[i] })
	project, workload := in.Project, in.Workload
	for i, n := range free {
		if i >= 20 {
			break
		}
		row := domain.PublicPort{ID: uuid.New(), ClusterKey: in.ClusterKey, NodePort: n, Protocol: p.Protocol,
			ContainerPort: p.Port, ProjectID: &project, WorkloadID: &workload, CreatedBy: in.By, CreatedAt: in.Now}
		err := tx.Transaction(func(sp *gorm.DB) error {
			return sp.Clauses(clause.Returning{}).Create(&row).Error
		})
		if err == nil {
			return row, nil
		}
		var pg *pgconn.PgError
		if !errors.As(err, &pg) || pg.Code != pgerr.UniqueViolation {
			return domain.PublicPort{}, err
		}
	}
	return domain.PublicPort{}, domain.ErrPublicPortsExhausted
}

func portKey(proto string, port int) string { return proto + "/" + strconv.Itoa(port) }

func (s *gormPortStore) SetOrgEnabled(ctx context.Context, org uuid.UUID, enabled bool) (bool, error) {
	res := s.db.WithContext(ctx).Exec(`UPDATE organizations SET public_ports_enabled = ? WHERE id = ?`, enabled, org)
	return res.RowsAffected > 0, res.Error
}

func (s *gormPortStore) OrgWorkloads(ctx context.Context, org uuid.UUID) ([]uuid.UUID, error) {
	var raw []string
	err := s.db.WithContext(ctx).Raw(`SELECT DISTINCT pp.workload_id::text FROM public_ports pp
		JOIN projects p ON p.id = pp.project_id
		WHERE p.organization_id = ? AND pp.released_at IS NULL AND pp.workload_id IS NOT NULL`, org).Scan(&raw).Error
	if err != nil {
		return nil, err
	}
	out := make([]uuid.UUID, 0, len(raw))
	for _, r := range raw {
		id, err := uuid.Parse(r)
		if err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, nil
}

func (s *gormPortStore) SetProjectMax(ctx context.Context, project uuid.UUID, max int) (bool, error) {
	res := s.db.WithContext(ctx).Exec(`UPDATE projects SET max_public_ports = ?, updated_at = now() WHERE id = ? AND deleted_at IS NULL`, max, project)
	return res.RowsAffected > 0, res.Error
}
