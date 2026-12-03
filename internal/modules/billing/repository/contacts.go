package repository

// ADR 0022, lot C : seuil d'alerte réglable et contacts de facturation.

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/modules/billing/domain"
)

// Contacts : seuil d'alerte et contacts de facturation externes.
type Contacts interface {
	AlertSettings(ctx context.Context, org uuid.UUID) (domain.AlertSettings, error)
	// SetAlertSettings : kind vide retire le seuil ; un nouveau seuil est réarmé.
	SetAlertSettings(ctx context.Context, org uuid.UUID, kind string, value int64, by string) error
	SetAlerted(ctx context.Context, org uuid.UUID, alerted bool) error

	// List : contacts non retirés, du plus récent au plus ancien.
	List(ctx context.Context, org uuid.UUID) ([]domain.Contact, error)
	// Add : sous le verrou de l'organisation, au plus MaxContacts actifs et
	// ContactsPerDay ajouts depuis since.
	Add(ctx context.Context, c *domain.Contact, since time.Time) error
	Remove(ctx context.Context, org, id uuid.UUID, by string, at time.Time) error
	// Confirm : contact dont le jeton est valide à at ; confirmé une fois.
	Confirm(ctx context.Context, hash []byte, at time.Time) (*domain.Contact, error)
	// Stop : retire un contact par son lien d'arrêt (sans effet s'il l'est déjà).
	Stop(ctx context.Context, id uuid.UUID, at time.Time) (*domain.Contact, error)
}

type contactsStore struct{ db *gorm.DB }

// NewContacts : stockage du lot C.
func NewContacts(db *gorm.DB) Contacts { return &contactsStore{db: db} }

func (s *contactsStore) AlertSettings(ctx context.Context, org uuid.UUID) (domain.AlertSettings, error) {
	var out []domain.AlertSettings
	err := s.db.WithContext(ctx).Raw(`SELECT kind, value, alerted FROM billing_alert_settings WHERE organization_id = ?`, org).
		Scan(&out).Error
	if err != nil || len(out) == 0 {
		return domain.AlertSettings{}, err
	}
	return out[0], nil
}

func (s *contactsStore) SetAlertSettings(ctx context.Context, org uuid.UUID, kind string, value int64, by string) error {
	if kind == "" {
		return s.db.WithContext(ctx).Exec(`DELETE FROM billing_alert_settings WHERE organization_id = ?`, org).Error
	}
	return s.db.WithContext(ctx).Exec(`INSERT INTO billing_alert_settings (organization_id, kind, value, alerted, updated_by, updated_at)
		VALUES (?, ?, ?, FALSE, ?, NOW())
		ON CONFLICT (organization_id) DO UPDATE SET kind = excluded.kind, value = excluded.value, alerted = FALSE,
			updated_by = excluded.updated_by, updated_at = NOW()`, org, kind, value, by).Error
}

func (s *contactsStore) SetAlerted(ctx context.Context, org uuid.UUID, alerted bool) error {
	return s.db.WithContext(ctx).Exec(`UPDATE billing_alert_settings SET alerted = ? WHERE organization_id = ?`, alerted, org).Error
}

func (s *contactsStore) List(ctx context.Context, org uuid.UUID) ([]domain.Contact, error) {
	out := []domain.Contact{}
	err := s.db.WithContext(ctx).Where("organization_id = ? AND removed_at IS NULL", org).Order("created_at DESC").Find(&out).Error
	return out, err
}

func (s *contactsStore) Add(ctx context.Context, c *domain.Contact, since time.Time) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockOrg(tx, c.OrganizationID); err != nil {
			return err
		}
		var r struct{ Active, Recent, Same int64 }
		if err := tx.Raw(`SELECT
				COUNT(*) FILTER (WHERE removed_at IS NULL) AS active,
				COUNT(*) FILTER (WHERE created_at >= ?) AS recent,
				COUNT(*) FILTER (WHERE removed_at IS NULL AND lower(email) = lower(?)) AS same
			FROM billing_contacts WHERE organization_id = ?`, since, c.Email, c.OrganizationID).Scan(&r).Error; err != nil {
			return err
		}
		switch {
		case r.Same > 0:
			return domain.ErrContactExists
		case r.Active >= domain.MaxContacts:
			return domain.ErrContactsFull
		case r.Recent >= domain.ContactsPerDay:
			return domain.ErrContactsTooMany
		}
		return tx.Create(c).Error
	})
}

func (s *contactsStore) Remove(ctx context.Context, org, id uuid.UUID, by string, at time.Time) error {
	res := s.db.WithContext(ctx).Exec(`UPDATE billing_contacts SET removed_at = ?, removed_by = ?, confirm_hash = NULL
		WHERE organization_id = ? AND id = ? AND removed_at IS NULL`, at, by, org, id)
	if res.Error == nil && res.RowsAffected == 0 {
		return domain.ErrContactNotFound
	}
	return res.Error
}

func (s *contactsStore) Confirm(ctx context.Context, hash []byte, at time.Time) (*domain.Contact, error) {
	var c domain.Contact
	err := s.db.WithContext(ctx).Raw(`UPDATE billing_contacts SET confirmed_at = ?, confirm_hash = NULL, confirm_expires_at = NULL
		WHERE confirm_hash = ? AND confirm_expires_at > ? AND removed_at IS NULL RETURNING *`, at, hash, at).Scan(&c).Error
	if err != nil {
		return nil, err
	}
	if c.ID == uuid.Nil {
		return nil, domain.ErrContactToken
	}
	return &c, nil
}

func (s *contactsStore) Stop(ctx context.Context, id uuid.UUID, at time.Time) (*domain.Contact, error) {
	var c domain.Contact
	err := s.db.WithContext(ctx).Where("id = ?", id).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, domain.ErrContactToken
	}
	if err != nil {
		return nil, err
	}
	if c.RemovedAt == nil {
		if err := s.db.WithContext(ctx).Exec(`UPDATE billing_contacts SET removed_at = ?, removed_by = ?, confirm_hash = NULL
			WHERE id = ? AND removed_at IS NULL`, at, domain.ContactRemovedByLink, id).Error; err != nil {
			return nil, err
		}
	}
	return &c, nil
}
