package domain

import (
	"time"

	"github.com/google/uuid"
)

// Consommation jour par jour (ADR 0022, décision 4), tirée des lignes d'usage
// horaires. Montants bruts : l'offre gratuite se déduit sur le mois, pas sur
// un jour ; ce qui a été réellement débité figure à part (Charged).

// DailyMaxDays : profondeur maximale demandée.
const DailyMaxDays = 90

// DailyAmount : usage d'un jour, d'un projet et d'un compteur.
type DailyAmount struct {
	Day       time.Time
	ProjectID uuid.UUID
	Meter     Meter
	Amount    Milli
}

// DailyRequest : jours demandés (défaut 30).
type DailyRequest struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
	Days           int    `query:"days" description:"Nombre de jours, aujourd'hui compris (1 à 90, défaut 30)"`
}

// DailyLine : coût d'un projet et d'un type de ressource un jour donné.
type DailyLine struct {
	ProjectID uuid.UUID `json:"project_id"`
	Meter     Meter     `json:"meter"`
	Amount    int64     `json:"amount"`
}

// DailyDay : un jour (UTC).
type DailyDay struct {
	Date string `json:"date" description:"Jour, AAAA-MM-JJ (UTC)"`
	// Total : usage brut du jour, avant l'offre gratuite.
	Total int64 `json:"total"`
	// Charged : débité ce jour-là (crédits puis argent) ; 0 sans facturation active.
	Charged int64       `json:"charged"`
	Lines   []DailyLine `json:"lines"`
}

// DailyProject : nom d'un projet cité (y compris supprimé).
type DailyProject struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// DailyResponse : jours du plus ancien au plus récent, tous présents.
type DailyResponse struct {
	Currency string         `json:"currency"`
	Days     []DailyDay     `json:"days"`
	Projects []DailyProject `json:"projects"`
	// AveragePerDay : moyenne des 7 derniers jours (base des jours restants).
	AveragePerDay int64 `json:"average_per_day"`
}
