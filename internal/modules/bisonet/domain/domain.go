// Package domain : événements lus sur le flux CloudSyncService.WatchEvents de
// Bisonet (ADR 0001 de Bisonet).
package domain

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// Event : un événement de Bisonet. TenantID est l'organisation Bisocloud.
type Event struct {
	ID         string
	Cursor     string
	TenantID   string
	Type       string
	NodeID     string
	Payload    json.RawMessage
	OccurredAt time.Time
}

// Consumer : nom du lecteur ; une ligne de curseur par lecteur.
const Consumer = "bisocloud"

// Organization : TenantID en identifiant d'organisation (uuid.Nil s'il n'en est pas un).
func (e Event) Organization() uuid.UUID {
	id, err := uuid.Parse(e.TenantID)
	if err != nil {
		return uuid.Nil
	}
	return id
}
