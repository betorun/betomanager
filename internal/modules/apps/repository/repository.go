// Package repository : table project_apps.
package repository

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/modules/apps/domain"
)

// GormRepository : table project_apps.
type GormRepository struct{ DB *gorm.DB }

func (r *GormRepository) Create(ctx context.Context, a *domain.App) error {
	err := r.DB.WithContext(ctx).Create(a).Error
	if err != nil && strings.Contains(err.Error(), "uq_project_apps_name") {
		return domain.ErrNameTaken // création concurrente du même nom
	}
	return err
}

func (r *GormRepository) List(ctx context.Context, projectID uuid.UUID) ([]domain.App, error) {
	var out []domain.App
	return out, r.DB.WithContext(ctx).Where("project_id = ?", projectID).Order("created_at").Find(&out).Error
}

func (r *GormRepository) Get(ctx context.Context, projectID, id uuid.UUID) (*domain.App, error) {
	var a domain.App
	err := r.DB.WithContext(ctx).Where("project_id = ? AND id = ?", projectID, id).First(&a).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrNotFound
	}
	return &a, err
}

func (r *GormRepository) Count(ctx context.Context, projectID uuid.UUID) (int64, error) {
	var n int64
	return n, r.DB.WithContext(ctx).Model(&domain.App{}).Where("project_id = ?", projectID).Count(&n).Error
}

func (r *GormRepository) Delete(ctx context.Context, id uuid.UUID) error {
	return r.DB.WithContext(ctx).Delete(&domain.App{}, "id = ?", id).Error
}
