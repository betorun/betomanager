package iam

import (
	"context"
	"errors"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
)

// Élévation temporaire de l'équipe (ADR 0021 §7.1, lot 5).
//
// Une permission Guard == GuardElevation n'est jamais utilisable en continu.
// La personne qui la détient par ses rôles y est « éligible » ; elle l'active
// pour une durée courte, avec un motif et un second facteur récent. Le
// middleware exige alors, en plus de la décision IAM, une élévation en cours
// qui couvre la permission sur la ressource visée ou l'un de ses parents.
//
// L'élévation ne donne aucun droit : elle déverrouille, pour un temps, ce que
// les rôles accordent déjà. Retirer un rôle ou suspendre la personne coupe
// donc l'accès sans attendre la fin de l'élévation.
//
// Les permissions à validation à deux (GuardApproval) rejoignent ce
// mécanisme au lot 6, avec l'approbation.

// Durées d'élévation possibles (§7.1) ; 1 h par défaut.
var ElevationDurations = []time.Duration{15 * time.Minute, time.Hour, 4 * time.Hour}

const (
	DefaultElevationDuration = time.Hour
	elevationReasonMin       = 10
	elevationReasonMax       = 300
	elevationTicketMax       = 500
	elevationHistory         = 20
)

// Fins d'une élévation avant son terme.
const (
	ElevationEndReleased  = "released"
	ElevationEndReplaced  = "replaced"
	ElevationEndSuspended = "suspended"
)

var (
	ErrElevationReason      = errors.New("give a reason of 10 to 300 characters")
	ErrElevationTicket      = errors.New("the ticket link must be an http(s) address of at most 500 characters")
	ErrElevationDuration    = errors.New("choose a duration of 15 minutes, 1 hour or 4 hours")
	ErrElevationNotEligible = errors.New("none of your roles on this resource needs an elevation")
	ErrElevationNotFound    = errors.New("elevation not found")
	ErrElevationNotStaff    = errors.New("only active members of the Bisorun team can activate an elevation")
)

// NeedsElevation : la permission n'est utilisable que sous élévation.
func NeedsElevation(p Permission) bool {
	info, ok := Info(p)
	return ok && info.Guard == GuardElevation
}

// ElevationPermissions : permissions soumises à élévation, triées.
func ElevationPermissions() []Permission {
	var out []Permission
	for p, info := range operatorCatalog {
		if info.Guard == GuardElevation {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// Elevation : une élévation, en cours ou passée.
type Elevation struct {
	ID          uuid.UUID    `json:"id"`
	UserID      uuid.UUID    `json:"user_id"`
	Resource    ResourceName `json:"resource"`
	Permissions []Permission `json:"permissions"`
	Reason      string       `json:"reason"`
	Ticket      string       `json:"ticket,omitempty"`
	CreatedAt   time.Time    `json:"created_at"`
	ExpiresAt   time.Time    `json:"expires_at"`
	EndedAt     *time.Time   `json:"ended_at,omitempty"`
	EndedBy     string       `json:"ended_by,omitempty"`
	EndReason   string       `json:"end_reason,omitempty"`
}

// Active : l'élévation déverrouille encore ses permissions à t.
func (e Elevation) Active(t time.Time) bool { return e.EndedAt == nil && t.Before(e.ExpiresAt) }

type elevationRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	UserID      uuid.UUID `gorm:"type:uuid"`
	Resource    string
	Permissions pq.StringArray `gorm:"type:text[]"`
	Reason      string
	Ticket      string
	CreatedAt   time.Time
	ExpiresAt   time.Time
	EndedAt     *time.Time
	EndedBy     string
	EndReason   string
}

func (elevationRow) TableName() string { return "platform_elevations" }

func (r elevationRow) view() Elevation {
	perms := make([]Permission, len(r.Permissions))
	for i, p := range r.Permissions {
		perms[i] = Permission(p)
	}
	return Elevation{ID: r.ID, UserID: r.UserID, Resource: ResourceName(r.Resource), Permissions: perms,
		Reason: r.Reason, Ticket: r.Ticket, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
		EndedAt: r.EndedAt, EndedBy: r.EndedBy, EndReason: r.EndReason}
}

// EligiblePermission : permission activable, avec son libellé.
type EligiblePermission struct {
	Name         Permission `json:"name"`
	Title        string     `json:"title"`
	Irreversible bool       `json:"irreversible"`
}

// Eligibility : ce qu'une élévation sur Resource déverrouillerait.
type Eligibility struct {
	Resource    ResourceName         `json:"resource"`
	Permissions []EligiblePermission `json:"permissions"`
}

// MyAccess : page « Mon accès » : éligibilités, élévations en cours, historique.
type MyAccess struct {
	Eligible []Eligibility `json:"eligible"`
	Active   []Elevation   `json:"active"`
	Recent   []Elevation   `json:"recent"`
	// Durées proposées, en minutes ; DefaultMinutes est présélectionnée.
	DurationsMinutes []int `json:"durations_minutes"`
	DefaultMinutes   int   `json:"default_minutes"`
}

// ElevationHooks : trace et alerte de l'équipe (câblées par le routeur).
type ElevationHooks interface {
	Record(ctx context.Context, e StaffEvent)
	ElevationActivated(ctx context.Context, e Elevation)
}

// ElevationService : activation, fin et contrôle des élévations.
type ElevationService struct {
	DB     *gorm.DB
	Engine *Engine
	Hooks  ElevationHooks
	Now    func() time.Time
}

func (s *ElevationService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Covers : p a-t-il une élévation en cours qui couvre perm sur r ou l'un de
// ses parents ? Toujours faux pour un principal qui n'est pas une personne
// (les automates n'ont jamais d'élévation, ADR 0021 §8).
func (s *ElevationService) Covers(ctx context.Context, p Principal, perm Permission, r ResourceName) (bool, error) {
	kind, userID, err := p.Parse()
	if err != nil || kind != KindUser {
		return false, nil
	}
	ancestry, err := s.Engine.Ancestry(ctx, r)
	if err != nil {
		return false, err
	}
	names := make([]string, len(ancestry))
	for i, a := range ancestry {
		names[i] = string(a)
	}
	var n int64
	err = s.DB.WithContext(ctx).Model(&elevationRow{}).
		Where("user_id = ? AND ended_at IS NULL AND expires_at > ? AND resource IN ? AND ? = ANY(permissions)",
			userID, s.now(), names, string(perm)).
		Count(&n).Error
	return n > 0, err
}

// Mine : éligibilités et élévations de la personne.
func (s *ElevationService) Mine(ctx context.Context, userID uuid.UUID) (MyAccess, error) {
	out := MyAccess{Eligible: []Eligibility{}, Active: []Elevation{}, Recent: []Elevation{}, DefaultMinutes: int(DefaultElevationDuration / time.Minute)}
	for _, d := range ElevationDurations {
		out.DurationsMinutes = append(out.DurationsMinutes, int(d/time.Minute))
	}
	staff := StaffService{DB: s.DB}
	active, err := staff.IsActive(ctx, userID)
	if err != nil || !active {
		return out, err
	}
	eligible, err := s.eligibility(ctx, userID)
	if err != nil {
		return out, err
	}
	out.Eligible = eligible
	var rows []elevationRow
	if err := s.DB.WithContext(ctx).Where("user_id = ?", userID).Order("created_at DESC").
		Limit(elevationHistory).Find(&rows).Error; err != nil {
		return out, err
	}
	now := s.now()
	for _, r := range rows {
		e := r.view()
		if e.Active(now) {
			out.Active = append(out.Active, e)
		} else {
			out.Recent = append(out.Recent, e)
		}
	}
	return out, nil
}

// eligibility : pour chaque ressource où la personne a un rôle (le sien ou celui d'une équipe) de
// l'exploitant, les permissions à élévation que ses rôles y accordent.
func (s *ElevationService) eligibility(ctx context.Context, userID uuid.UUID) ([]Eligibility, error) {
	bindings, err := operatorBindingsWithTeams(ctx, s.DB, userID)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	out := []Eligibility{}
	for _, b := range bindings {
		if seen[b.ResourceName] {
			continue
		}
		seen[b.ResourceName] = true
		perms, err := s.eligibleOn(ctx, userID, ResourceName(b.ResourceName))
		if err != nil {
			return nil, err
		}
		if len(perms) == 0 {
			continue
		}
		e := Eligibility{Resource: ResourceName(b.ResourceName)}
		for _, p := range perms {
			info, _ := Info(p)
			e.Permissions = append(e.Permissions, EligiblePermission{Name: p, Title: info.Title, Irreversible: info.Irreversible})
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Resource < out[j].Resource })
	return out, nil
}

func (s *ElevationService) eligibleOn(ctx context.Context, userID uuid.UUID, r ResourceName) ([]Permission, error) {
	perms, err := s.Engine.TestPermissions(ctx, UserPrincipal(userID), r, ElevationPermissions())
	if errors.Is(err, ErrResourceNotFound) {
		return nil, nil
	}
	return perms, err
}

// ActivateInput : demande d'élévation.
type ActivateInput struct {
	Resource ResourceName
	Duration time.Duration
	Reason   string
	Ticket   string
}

// Activate : élévation de la personne sur une ressource où elle a un rôle.
// Une élévation en cours sur la même ressource est remplacée (prolonger).
// Le second facteur récent est exigé par la route.
func (s *ElevationService) Activate(ctx context.Context, userID uuid.UUID, in ActivateInput) (Elevation, error) {
	reason := strings.TrimSpace(in.Reason)
	if n := utf8.RuneCountInString(reason); n < elevationReasonMin || n > elevationReasonMax {
		return Elevation{}, ErrElevationReason
	}
	ticket := strings.TrimSpace(in.Ticket)
	if ticket != "" {
		u, err := url.Parse(ticket)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(ticket) > elevationTicketMax {
			return Elevation{}, ErrElevationTicket
		}
	}
	d := in.Duration
	if d == 0 {
		d = DefaultElevationDuration
	}
	if !slices.Contains(ElevationDurations, d) {
		return Elevation{}, ErrElevationDuration
	}
	if err := in.Resource.Validate(); err != nil || !in.Resource.IsOperator() {
		return Elevation{}, ErrElevationNotEligible
	}
	staff := StaffService{DB: s.DB}
	if ok, err := staff.IsActive(ctx, userID); err != nil {
		return Elevation{}, err
	} else if !ok {
		return Elevation{}, ErrElevationNotStaff
	}
	// Seulement sur une ressource où la personne a un rôle : la page Mon
	// accès propose exactement ces ressources.
	bindings, err := operatorBindingsWithTeams(ctx, s.DB, userID)
	if err != nil {
		return Elevation{}, err
	}
	if !slices.ContainsFunc(bindings, func(b bindingRow) bool { return ResourceName(b.ResourceName) == in.Resource }) {
		return Elevation{}, ErrElevationNotEligible
	}
	perms, err := s.eligibleOn(ctx, userID, in.Resource)
	if err != nil {
		return Elevation{}, err
	}
	if len(perms) == 0 {
		return Elevation{}, ErrElevationNotEligible
	}
	now := s.now()
	row := elevationRow{UserID: userID, Resource: string(in.Resource), Reason: reason, Ticket: ticket,
		CreatedAt: now, ExpiresAt: now.Add(d)}
	for _, p := range perms {
		row.Permissions = append(row.Permissions, string(p))
	}
	actor := UserPrincipal(userID)
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&elevationRow{}).
			Where("user_id = ? AND resource = ? AND ended_at IS NULL AND expires_at > ?", userID, row.Resource, now).
			Updates(map[string]any{"ended_at": now, "ended_by": string(actor), "end_reason": ElevationEndReplaced}).Error; err != nil {
			return err
		}
		return tx.Create(&row).Error
	})
	if err != nil {
		return Elevation{}, err
	}
	e := row.view()
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.elevations.activate", Actor: actor, Resource: in.Resource,
			Target: string(actor), Metadata: map[string]any{"elevation": e.ID.String(), "reason": reason, "ticket": ticket,
				"duration_minutes": int(d / time.Minute), "permissions": row.Permissions, "expires_at": e.ExpiresAt}})
		s.Hooks.ElevationActivated(ctx, e)
	}
	return e, nil
}

// Release : la personne rend son élévation avant le terme.
func (s *ElevationService) Release(ctx context.Context, userID, id uuid.UUID) (Elevation, error) {
	now := s.now()
	actor := UserPrincipal(userID)
	var row elevationRow
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND user_id = ?", id, userID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrElevationNotFound
			}
			return err
		}
		if !row.view().Active(now) {
			return nil
		}
		row.EndedAt, row.EndedBy, row.EndReason = &now, string(actor), ElevationEndReleased
		return tx.Model(&elevationRow{}).Where("id = ? AND ended_at IS NULL", id).
			Updates(map[string]any{"ended_at": now, "ended_by": string(actor), "end_reason": ElevationEndReleased}).Error
	})
	if err != nil {
		return Elevation{}, err
	}
	e := row.view()
	if s.Hooks != nil && e.EndReason == ElevationEndReleased && e.EndedAt != nil && e.EndedAt.Equal(now) {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.elevations.release", Actor: actor, Resource: e.Resource,
			Target: string(actor), Metadata: map[string]any{"elevation": e.ID.String()}})
	}
	return e, nil
}

// endAllElevations : suspension (dans la transaction de StaffService.Suspend).
func endAllElevations(tx *gorm.DB, userID uuid.UUID, by Principal, now time.Time) error {
	return tx.Model(&elevationRow{}).Where("user_id = ? AND ended_at IS NULL AND expires_at > ?", userID, now).
		Updates(map[string]any{"ended_at": now, "ended_by": string(by), "end_reason": ElevationEndSuspended}).Error
}

// PermissionTitle : libellé d'une permission, ou son nom.
func PermissionTitle(p Permission) string {
	if info, ok := Info(p); ok && info.Title != "" {
		return info.Title
	}
	return string(p)
}
