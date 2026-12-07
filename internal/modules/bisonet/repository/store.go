// Package repository : curseur et événements vus du flux Bisonet (Postgres),
// et adaptateur du flux gRPC.
package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
)

// lockWatchEvery : vérification de la connexion qui tient le verrou.
const lockWatchEvery = 15 * time.Second

// Store : tables bisonet_event_cursors et bisonet_events_seen.
type Store struct{ DB *gorm.DB }

type cursorRow struct {
	Consumer  string `gorm:"primaryKey"`
	Cursor    string
	UpdatedAt time.Time
}

func (cursorRow) TableName() string { return "bisonet_event_cursors" }

type seenRow struct {
	EventID    string `gorm:"primaryKey"`
	EventType  string
	TenantID   string
	Status     string
	OccurredAt *time.Time
	SeenAt     time.Time
}

func (seenRow) TableName() string { return "bisonet_events_seen" }

// Cursor : dernier curseur enregistré ("" : depuis le début).
func (s *Store) Cursor(ctx context.Context, consumer string) (string, error) {
	var row cursorRow
	err := s.DB.WithContext(ctx).Where("consumer = ?", consumer).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	return row.Cursor, err
}

// Seen : l'événement a déjà été traité.
func (s *Store) Seen(ctx context.Context, eventID string) (bool, error) {
	var n int64
	err := s.DB.WithContext(ctx).Model(&seenRow{}).Where("event_id = ?", eventID).Count(&n).Error
	return n > 0, err
}

// Commit : événement vu (si status) et curseur, dans une transaction.
func (s *Store) Commit(ctx context.Context, consumer string, ev domain.Event, status string) error {
	now := time.Now().UTC()
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if status != "" && ev.ID != "" {
			row := seenRow{EventID: ev.ID, EventType: ev.Type, TenantID: ev.TenantID, Status: status, SeenAt: now}
			if !ev.OccurredAt.IsZero() {
				at := ev.OccurredAt.UTC()
				row.OccurredAt = &at
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "consumer"}},
			DoUpdates: clause.AssignmentColumns([]string{"cursor", "updated_at"}),
		}).Create(&cursorRow{Consumer: consumer, Cursor: ev.Cursor, UpdatedAt: now}).Error
	})
}

// PurgeSeen : oublie les événements vus avant before.
func (s *Store) PurgeSeen(ctx context.Context, before time.Time) (int64, error) {
	res := s.DB.WithContext(ctx).Where("seen_at < ?", before).Delete(&seenRow{})
	return res.RowsAffected, res.Error
}

// Lock : verrou de session PostgreSQL non bloquant, sur une connexion dédiée
// (un verrou de session appartient à sa connexion). Le contexte rendu est
// annulé si cette connexion est perdue : PostgreSQL a alors relâché le verrou
// et une autre instance peut le prendre.
func (s *Store) Lock(ctx context.Context, key string) (context.Context, func(), bool, error) {
	sqlDB, err := s.DB.DB()
	if err != nil {
		return nil, nil, false, err
	}
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	var ok bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&ok); err != nil {
		_ = conn.Close()
		return nil, nil, false, err
	}
	if !ok {
		_ = conn.Close()
		return nil, nil, false, nil
	}
	locked, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go watchConn(locked, cancel, conn, done)
	release := func() {
		cancel()
		<-done
		unlockCtx, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_, _ = conn.ExecContext(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key)
		_ = conn.Close()
	}
	return locked, release, true, nil
}

// watchConn : annule le contexte du verrou si sa connexion ne répond plus.
func watchConn(ctx context.Context, cancel context.CancelFunc, conn *sql.Conn, done chan<- struct{}) {
	defer close(done)
	t := time.NewTicker(lockWatchEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pingCtx, stop := context.WithTimeout(ctx, 5*time.Second)
			err := conn.PingContext(pingCtx)
			stop()
			if err != nil && ctx.Err() == nil {
				cancel()
				return
			}
		}
	}
}
