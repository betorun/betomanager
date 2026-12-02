package iam

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PlatformRoleAssignment : rôles staff déclarés en configuration (iam.md §10,
// ADR 0021 §8). La configuration est la source de vérité de ce qu'elle a
// posé : un email retiré perd le rôle que la configuration lui donnait. Les
// rôles donnés depuis le back-office ne sont jamais touchés.
type PlatformRoleAssignment struct {
	Role   string   // roles/platform.owner | roles/platform.support | roles/platform.admin (vide : retrait)
	Emails []string // comptes betorun du staff
}

// PlatformReconcileResult : ce que la réconciliation a changé.
type PlatformReconcileResult struct {
	Added   []string
	Removed []string
	// UnknownEmails : déclarés mais sans compte (ils n'ont jamais ouvert de
	// session) ; ils recevront leur rôle à la prochaine réconciliation.
	UnknownEmails []string
	// Suspended : personnes retirées de la configuration, suspendues avec
	// tous leurs accès ; l'appelant clôt leurs sessions et leurs accès
	// d'assistance (StaffHooks.StaffSuspended) et l'inscrit au journal.
	Suspended []SuspendedFromConfig
}

// SuspendedFromConfig : une personne suspendue par la réconciliation.
type SuspendedFromConfig struct {
	UserID  uuid.UUID
	Removed []StaffBinding
	Teams   []uuid.UUID
}

// ReconcilePlatformRoles aligne sur la configuration les liaisons qu'elle a
// posées (created_by = actor) sur "platform", et l'annuaire du personnel
// venu de la configuration. Idempotent : peut tourner sur plusieurs réplicas.
func ReconcilePlatformRoles(ctx context.Context, db *gorm.DB, desired []PlatformRoleAssignment, actor string) (*PlatformReconcileResult, error) {
	res := &PlatformReconcileResult{}
	declared := map[Principal]bool{}
	for _, a := range desired {
		role, ok := LookupRole(a.Role)
		// Le rôle d'agent de cluster appartient aux comptes système, que la
		// réconciliation (qui retire tout ce qui n'est pas déclaré) effacerait.
		if !ok || !role.PlatformOnly || a.Role == RoleClusterAgent {
			return nil, ErrInvalidBinding
		}
		want := map[Principal]bool{}
		for _, raw := range a.Emails {
			email := strings.ToLower(strings.TrimSpace(raw))
			if email == "" {
				continue
			}
			var id uuid.UUID
			err := db.WithContext(ctx).Raw(`SELECT id FROM users WHERE lower(email) = ? AND deleted_at IS NULL`, email).Row().Scan(&id)
			if errors.Is(err, sql.ErrNoRows) {
				res.UnknownEmails = append(res.UnknownEmails, email)
				continue
			}
			if err != nil {
				return nil, err
			}
			want[UserPrincipal(id)] = true
			declared[UserPrincipal(id)] = true
		}

		var current []string
		if err := db.WithContext(ctx).Model(&bindingRow{}).
			Where("resource_name = ? AND role = ? AND created_by = ?", string(Platform), a.Role, actor).
			Pluck("principal", &current).Error; err != nil {
			return nil, err
		}
		have := map[Principal]bool{}
		for _, p := range current {
			have[Principal(p)] = true
		}

		for p := range want {
			if have[p] {
				continue
			}
			if err := AddBinding(ctx, db, Binding{Resource: Platform, Role: a.Role, Principal: p}, actor); err != nil {
				return nil, err
			}
			res.Added = append(res.Added, a.Role+" "+string(p))
		}
		for p := range have {
			if want[p] {
				continue
			}
			if err := db.WithContext(ctx).
				Where("resource_name = ? AND role = ? AND principal = ? AND created_by = ?", string(Platform), a.Role, string(p), actor).
				Delete(&bindingRow{}).Error; err != nil {
				return nil, err
			}
			if err := touchPolicy(ctx, db, Platform, actor); err != nil {
				return nil, err
			}
			notifyChanged(p)
			res.Removed = append(res.Removed, a.Role+" "+string(p))
		}
	}
	suspended, err := reconcileConfigStaff(ctx, db, declared, actor)
	if err != nil {
		return nil, err
	}
	res.Suspended = suspended
	sort.Strings(res.Added)
	sort.Strings(res.Removed)
	sort.Strings(res.UnknownEmails)
	return res, nil
}

// reconcileConfigStaff : les personnes déclarées en configuration sont dans
// l'annuaire, actives, avec la source "config" ; celles qui n'y sont plus
// déclarées sont suspendues comme par le back-office : tous leurs rôles de
// l'exploitant (back-office compris), leurs équipes et leurs élévations sont
// retirés dans la même transaction.
func reconcileConfigStaff(ctx context.Context, db *gorm.DB, declared map[Principal]bool, actor string) ([]SuspendedFromConfig, error) {
	ids := make([]uuid.UUID, 0, len(declared))
	for p := range declared {
		if _, id, err := p.Parse(); err == nil {
			ids = append(ids, id)
		}
	}
	for _, id := range ids {
		if err := db.WithContext(ctx).Exec(`INSERT INTO platform_staff (user_id, state, source, invited_by)
			VALUES (?, 'active', 'config', ?)
			ON CONFLICT (user_id) DO UPDATE SET state = 'active', source = 'config', suspended_at = NULL,
				suspended_by = '', suspend_reason = '', updated_at = NOW()
			WHERE platform_staff.state <> 'active' OR platform_staff.source <> 'config'`, id, actor).Error; err != nil {
			return nil, err
		}
	}
	var gone []uuid.UUID
	q := db.WithContext(ctx).Table("platform_staff").Where("source = 'config' AND state = 'active'")
	if len(ids) > 0 {
		q = q.Where("user_id NOT IN ?", ids)
	}
	if err := q.Pluck("user_id", &gone).Error; err != nil {
		return nil, err
	}
	var out []SuspendedFromConfig
	for _, id := range gone {
		s := SuspendedFromConfig{UserID: id}
		target := UserPrincipal(id)
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			row, err := lockStaff(tx, id)
			if err != nil {
				return err
			}
			if row.State != StaffActive || row.Source != StaffFromConfig {
				return errSkip
			}
			current, err := operatorBindingsOf(ctx, tx, target)
			if err != nil {
				return err
			}
			for _, b := range current {
				sb := StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)}
				if _, err := RemoveRole(ctx, tx, sb.Resource, sb.Role, target, actor); err != nil {
					return err
				}
				s.Removed = append(s.Removed, sb)
			}
			if s.Teams, err = leaveAllTeams(tx, id); err != nil {
				return err
			}
			if err := endAllElevations(tx, id, Principal(actor), time.Now()); err != nil {
				return err
			}
			return tx.Model(&staffRow{}).Where("user_id = ?", id).Updates(map[string]any{
				"state": StaffSuspended, "suspended_at": gorm.Expr("NOW()"), "suspended_by": actor,
				"suspend_reason": StaffReasonRemovedFromConfig, "updated_at": gorm.Expr("NOW()")}).Error
		})
		if errors.Is(err, errSkip) {
			continue
		}
		if err != nil {
			return out, err
		}
		notifyChanged(target)
		out = append(out, s)
	}
	return out, nil
}

// errSkip : ligne changée entre la lecture et le verrou ; rien à faire.
var errSkip = errors.New("skip")

// StaffReasonRemovedFromConfig : motif d'une suspension par la réconciliation.
const StaffReasonRemovedFromConfig = "removed from the platform configuration"
