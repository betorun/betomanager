package iam

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// GormStore : implémentation Postgres de Store.
type GormStore struct {
	DB *gorm.DB
}

type bindingRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	ResourceName string
	Role         string
	Principal    string
	Condition    []byte `gorm:"type:jsonb"`
	CreatedAt    time.Time
	CreatedBy    string
}

func (bindingRow) TableName() string { return "iam_bindings" }

type policyRow struct {
	ResourceName string `gorm:"primaryKey"`
	Etag         string
	Version      int
	UpdatedAt    time.Time
	UpdatedBy    string
}

func (policyRow) TableName() string { return "iam_policies" }

func (s *GormStore) BindingsFor(ctx context.Context, principals []Principal) ([]Binding, error) {
	keys := make([]string, len(principals))
	for i, p := range principals {
		keys[i] = string(p)
	}
	var rows []bindingRow
	if err := s.DB.WithContext(ctx).Where("principal IN ?", keys).Find(&rows).Error; err != nil {
		return nil, err
	}
	return decodeBindings(rows)
}

// decodeBindings : lignes → bindings. Une condition illisible devient une
// condition invalide : le binding n'accorde rien (échec fermé).
func decodeBindings(rows []bindingRow) ([]Binding, error) {
	out := make([]Binding, 0, len(rows))
	for _, r := range rows {
		b := Binding{Resource: ResourceName(r.ResourceName), Role: r.Role, Principal: Principal(r.Principal)}
		if len(r.Condition) > 0 {
			var c Condition
			if err := json.Unmarshal(r.Condition, &c); err != nil {
				c = Condition{Title: "invalid", Expression: "invalid"}
			}
			b.Condition = &c
		}
		out = append(out, b)
	}
	return out, nil
}

func (s *GormStore) ProjectOrganization(ctx context.Context, projectID uuid.UUID) (uuid.UUID, error) {
	var org uuid.UUID
	err := s.DB.WithContext(ctx).Raw(
		`SELECT organization_id FROM projects WHERE id = ? AND deleted_at IS NULL`, projectID).Row().Scan(&org)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return uuid.Nil, ErrResourceNotFound
		}
		return uuid.Nil, err
	}
	return org, nil
}

// ClusterParent (ClusterResolver) : région du cluster, platform s'il est
// inconnu ou sans région. Un cluster inconnu est ainsi décidé au niveau de
// platform, et la route répond 404 comme avant.
func (s *GormStore) ClusterParent(ctx context.Context, clusterID string) (ResourceName, error) {
	var region string
	err := s.DB.WithContext(ctx).Raw(`SELECT region FROM clusters WHERE cluster_id = ?`, clusterID).Row().Scan(&region)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && region == "") {
		return Platform, nil
	}
	if err != nil {
		return "", err
	}
	if !ValidOperatorSegment(region) {
		return "", fmt.Errorf("iam: cluster %q has an invalid region %q", clusterID, region)
	}
	return RegionName(region), nil
}

// ── Écritures ────────────────────────────────────────────────────────────
// Fonctions sur *gorm.DB pour se composer avec les transactions des modules
// (ex : création d'un projet + binding owner, atomiquement).

// ErrInvalidBinding : binding refusé (rôle inconnu, rôle non attribuable ici…).
var ErrInvalidBinding = errors.New("invalid binding")

// ValidateBinding : contrôle un binding avant écriture.
func ValidateBinding(b Binding) error {
	if err := b.Resource.Validate(); err != nil {
		return err
	}
	if err := b.Principal.Validate(); err != nil {
		return err
	}
	if IsOperatorCustomRoleName(b.Role) {
		// Rôle sur mesure de l'exploitant (ADR 0021 §6) : sous platform
		// seulement ; existence vérifiée par StaffService.checkGrantable.
		if !b.Resource.IsOperator() {
			return fmt.Errorf("%w: custom role %q cannot be granted on %s", ErrInvalidBinding, b.Role, b.Resource)
		}
		return ValidateCondition(b.Condition)
	}
	if IsCustomRoleName(b.Role) {
		// Un rôle personnalisé d'un client ne vaut jamais sur l'exploitant.
		if b.Resource.IsOperator() {
			return fmt.Errorf("%w: custom role %q cannot be granted on %s", ErrInvalidBinding, b.Role, b.Resource)
		}
		// Existence et portée vérifiées par PolicyService (base, ancêtres).
		return ValidateCondition(b.Condition)
	}
	role, ok := LookupRole(b.Role)
	if !ok {
		return fmt.Errorf("%w: unknown role %q", ErrInvalidBinding, b.Role)
	}
	if role.PlatformOnly != b.Resource.IsOperator() {
		return fmt.Errorf("%w: role %q cannot be granted on %s", ErrInvalidBinding, b.Role, b.Resource)
	}
	return ValidateCondition(b.Condition)
}

// AddBinding : accorde un rôle (idempotent) et fait tourner l'etag de la policy.
func AddBinding(ctx context.Context, db *gorm.DB, b Binding, actor string) error {
	if err := ValidateBinding(b); err != nil {
		return err
	}
	row := bindingRow{ResourceName: string(b.Resource), Role: b.Role, Principal: string(b.Principal), CreatedBy: actor}
	if b.Condition != nil {
		raw, err := json.Marshal(b.Condition)
		if err != nil {
			return err
		}
		row.Condition = raw
	}
	if err := db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	if err := touchPolicy(ctx, db, b.Resource, actor); err != nil {
		return err
	}
	notifyChanged(b.Principal)
	return nil
}

// RemoveRole : retire le rôle role de p sur la ressource (et fait tourner
// l'etag) ; rend false s'il n'y était pas.
func RemoveRole(ctx context.Context, db *gorm.DB, r ResourceName, role string, p Principal, actor string) (bool, error) {
	res := db.WithContext(ctx).Where("resource_name = ? AND role = ? AND principal = ?", string(r), role, string(p)).Delete(&bindingRow{})
	if res.Error != nil || res.RowsAffected == 0 {
		return false, res.Error
	}
	if err := touchPolicy(ctx, db, r, actor); err != nil {
		return false, err
	}
	notifyChanged(p)
	return true, nil
}

// ReservedBindings : liaisons d'un rôle réservé (rapprochement des accès
// d'assistance).
func ReservedBindings(ctx context.Context, db *gorm.DB, role string) ([]Binding, error) {
	if !IsReserved(role) {
		return nil, fmt.Errorf("%w: %q is not reserved", ErrInvalidBinding, role)
	}
	var rows []bindingRow
	if err := db.WithContext(ctx).Where("role = ?", role).Find(&rows).Error; err != nil {
		return nil, err
	}
	return decodeBindings(rows)
}

// RemovePrincipal : retire tous les rôles de p sur la ressource.
func RemovePrincipal(ctx context.Context, db *gorm.DB, r ResourceName, p Principal, actor string) error {
	if err := db.WithContext(ctx).
		Where("resource_name = ? AND principal = ?", string(r), string(p)).
		Delete(&bindingRow{}).Error; err != nil {
		return err
	}
	if err := touchPolicy(ctx, db, r, actor); err != nil {
		return err
	}
	notifyChanged(p)
	return nil
}

// DeleteResourcePolicy : supprime la policy d'une ressource et de ses
// sous-ressources (ressource supprimée).
func DeleteResourcePolicy(ctx context.Context, db *gorm.DB, r ResourceName) error {
	prefix := string(r) + "/%"
	if err := db.WithContext(ctx).
		Where("resource_name = ? OR resource_name LIKE ?", string(r), prefix).
		Delete(&bindingRow{}).Error; err != nil {
		return err
	}
	if err := db.WithContext(ctx).
		Where("resource_name = ? OR resource_name LIKE ?", string(r), prefix).
		Delete(&policyRow{}).Error; err != nil {
		return err
	}
	if err := db.WithContext(ctx).Where("resource_name = ?", string(r)).Delete(&denyPolicyRow{}).Error; err != nil {
		return err
	}
	notifyChanged(AllUsers) // principals non connus ici : invalidation globale
	return nil
}

func touchPolicy(ctx context.Context, db *gorm.DB, r ResourceName, actor string) error {
	etag, err := newEtag()
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "resource_name"}},
		DoUpdates: clause.Assignments(map[string]any{
			"etag":       etag,
			"version":    gorm.Expr("iam_policies.version + 1"),
			"updated_at": time.Now(),
			"updated_by": actor,
		}),
	}).Create(&policyRow{ResourceName: string(r), Etag: etag, Version: 1, UpdatedAt: time.Now(), UpdatedBy: actor}).Error
}

func newEtag() (string, error) {
	b := make([]byte, etagBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// GrantIfAbsent : donne role sur r au principal s'il n'y a encore aucun rôle
// (première connexion d'entreprise, iam.md §9.2). Renvoie vrai si accordé.
func GrantIfAbsent(ctx context.Context, db *gorm.DB, r ResourceName, p Principal, role, actor string) (bool, error) {
	var n int64
	if err := db.WithContext(ctx).Model(&bindingRow{}).Where("resource_name = ? AND principal = ?", string(r), string(p)).
		Count(&n).Error; err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	if err := AddBinding(ctx, db, Binding{Resource: r, Role: role, Principal: p}, actor); err != nil {
		return false, err
	}
	notifyChanged(p)
	return true, nil
}
