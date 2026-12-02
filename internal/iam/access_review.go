package iam

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Revue périodique des accès de l'exploitant (ADR 0021 §7.4, lot 7).
//
//   - Chaque liaison d'exploitant donnée depuis le back-office (à une
//     personne ou à une équipe) est confirmée tous les 90 jours. Les
//     liaisons de la configuration (propriétaires compris) n'y sont pas
//     soumises : la configuration est leur revue.
//   - 14 jours avant l'échéance, les responsables de la revue reçoivent la
//     liste ; pour chaque liaison, la dernière utilisation de ses permissions
//     et les élévations des 90 derniers jours.
//   - Confirmer ouvre une nouvelle période ; Retirer enlève l'accès aussitôt.
//     Sans décision à l'échéance, la liaison est retirée (mode enforce) ou
//     signalée (mode warn).
//   - Personne ne confirme ni ne retire ses propres accès, ni ceux d'une
//     équipe dont il est membre ; qui décide détient
//     iam.accessReviews.manage sur la ressource de la liaison.
//   - Accès dormant : aucune permission du rôle utilisée depuis 90 jours,
//     sur une liaison plus ancienne que cela ; proposé au retrait.

const (
	AccessReviewPeriod = 90 * 24 * time.Hour
	AccessReviewNotice = 14 * 24 * time.Hour
	// AccessReviewActor : auteur du retrait d'une liaison échue.
	AccessReviewActor   = "system:access-review"
	accessReviewNoteMax = 500
)

// États d'une liaison dans la revue.
const (
	ReviewOK      = "ok"
	ReviewDueSoon = "due_soon"
	ReviewOverdue = "overdue"
)

var (
	ErrReviewNotFound = errors.New("this access is not subject to review (removed, or declared in the configuration)")
	ErrReviewSelf     = errors.New("you cannot review your own access, nor that of a team you belong to: ask another person")
	ErrReviewScope    = errors.New("you need iam.accessReviews.manage on the resource of this access")
	ErrReviewNote     = errors.New("the note is limited to 500 characters")
)

// PermissionUse : dernière utilisation d'une permission du rôle.
type PermissionUse struct {
	Name       Permission `json:"name"`
	Title      string     `json:"title"`
	LastUsedAt time.Time  `json:"last_used_at"`
}

// AccessReview : une liaison soumise à la revue.
type AccessReview struct {
	BindingID uuid.UUID    `json:"binding_id"`
	Role      string       `json:"role"`
	RoleTitle string       `json:"role_title"`
	Resource  ResourceName `json:"resource"`
	Principal Principal    `json:"principal"`
	// Kind : person ou team.
	Kind string `json:"kind"`
	// Label : adresse de la personne ou nom de l'équipe.
	Label string `json:"label"`
	// Members : personnes concernées (la personne, ou les membres de l'équipe).
	Members     []uuid.UUID `json:"members"`
	GrantedBy   string      `json:"granted_by"`
	GrantedAt   time.Time   `json:"granted_at"`
	PeriodStart time.Time   `json:"period_start"`
	DueAt       time.Time   `json:"due_at"`
	State       string      `json:"state"`
	ConfirmedBy string      `json:"confirmed_by,omitempty"`
	ConfirmedAt *time.Time  `json:"confirmed_at,omitempty"`
	Note        string      `json:"note,omitempty"`
	// LapsedAt : échéance passée sans décision, signalée (mode warn).
	LapsedAt *time.Time `json:"lapsed_at,omitempty"`
	// Usage sur 90 jours : permissions du rôle utilisées, et combien ne
	// l'ont pas été.
	Used        []PermissionUse `json:"used"`
	UnusedCount int             `json:"unused_count"`
	LastUsedAt  *time.Time      `json:"last_used_at,omitempty"`
	Dormant     bool            `json:"dormant"`
	Elevations  int             `json:"elevations"`
	// Self : accès de la personne qui lit (ou d'une de ses équipes).
	Self      bool `json:"self"`
	CanDecide bool `json:"can_decide"`
}

// AccessReviewHooks : effets hors du paquet (journal, e-mails).
type AccessReviewHooks interface {
	Record(ctx context.Context, e StaffEvent)
	// ReviewsDue : liste des accès dont l'échéance approche.
	ReviewsDue(ctx context.Context, reviewers []uuid.UUID, items []AccessReview)
	// AccessLapsed : échéance passée sans décision ; removed en mode enforce.
	AccessLapsed(ctx context.Context, item AccessReview, reviewers []uuid.UUID, removed bool)
	// AccessRevoked : accès retiré lors de la revue par une personne.
	AccessRevoked(ctx context.Context, item AccessReview, by Principal, note string)
}

// AccessReviewService : revue des accès de l'équipe.
type AccessReviewService struct {
	DB     *gorm.DB
	Engine *Engine
	Hooks  AccessReviewHooks
	Now    func() time.Time
	// Enforce : une liaison échue est retirée (sinon signalée).
	Enforce bool
}

func (s *AccessReviewService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type reviewRow struct {
	BindingID    uuid.UUID
	ResourceName string
	Role         string
	Principal    string
	CreatedBy    string
	CreatedAt    time.Time
	PeriodStart  time.Time
	ConfirmedBy  string
	ConfirmedAt  *time.Time
	RemindedAt   *time.Time
	LapsedAt     *time.Time
	Note         string
}

const reviewSelectSQL = `SELECT b.id AS binding_id, b.resource_name, b.role, b.principal, b.created_by, b.created_at,
		COALESCE(r.period_start, b.created_at) AS period_start, COALESCE(r.confirmed_by, '') AS confirmed_by,
		r.confirmed_at, r.reminded_at, r.lapsed_at, COALESCE(r.note, '') AS note
	FROM iam_bindings b LEFT JOIN platform_access_reviews r ON r.binding_id = b.id
	WHERE (b.resource_name = 'platform' OR b.resource_name LIKE 'platform/%')
	  AND (b.principal LIKE 'user:%' OR b.principal LIKE 'group:%')
	  AND b.created_by <> ?`

// rows : liaisons soumises à la revue (rôles attribuables seulement).
func (s *AccessReviewService) rows(ctx context.Context, db *gorm.DB, bindingID *uuid.UUID) ([]reviewRow, error) {
	q := reviewSelectSQL
	args := []any{ConfigActor}
	if bindingID != nil {
		q += " AND b.id = ?"
		args = append(args, *bindingID)
	}
	var rows []reviewRow
	if err := db.WithContext(ctx).Raw(q, args...).Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := rows[:0]
	for _, r := range rows {
		if StaffAssignable(r.Role) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *AccessReviewService) one(ctx context.Context, db *gorm.DB, id uuid.UUID) (reviewRow, error) {
	rows, err := s.rows(ctx, db, &id)
	if err != nil {
		return reviewRow{}, err
	}
	if len(rows) == 0 {
		return reviewRow{}, ErrReviewNotFound
	}
	return rows[0], nil
}

// describe : vue d'une ligne sans l'usage (libellé, membres, état).
func (s *AccessReviewService) describe(ctx context.Context, r reviewRow, now time.Time) (AccessReview, error) {
	due := r.PeriodStart.Add(AccessReviewPeriod)
	v := AccessReview{BindingID: r.BindingID, Role: r.Role, RoleTitle: r.Role, Resource: ResourceName(r.ResourceName),
		Principal: Principal(r.Principal), GrantedBy: r.CreatedBy, GrantedAt: r.CreatedAt, PeriodStart: r.PeriodStart,
		DueAt: due, ConfirmedBy: r.ConfirmedBy, ConfirmedAt: r.ConfirmedAt, Note: r.Note, LapsedAt: r.LapsedAt,
		Members: []uuid.UUID{}, Used: []PermissionUse{}}
	if role, ok := LookupRole(r.Role); ok {
		v.RoleTitle = role.Title
	}
	switch {
	case !now.Before(due):
		v.State = ReviewOverdue
	case !now.Before(due.Add(-AccessReviewNotice)):
		v.State = ReviewDueSoon
	default:
		v.State = ReviewOK
	}
	kind, id, err := v.Principal.Parse()
	if err != nil {
		return v, err
	}
	if kind == KindGroup {
		v.Kind = "team"
		v.Label = teamLabel(ctx, s.DB, id)
		if err := s.DB.WithContext(ctx).Model(&teamMemberRow{}).Where("team_id = ?", id).
			Pluck("user_id", &v.Members).Error; err != nil {
			return v, err
		}
		sortUUIDs(v.Members)
	} else {
		v.Kind = "person"
		v.Members = []uuid.UUID{id}
		_ = s.DB.WithContext(ctx).Raw(`SELECT email FROM users WHERE id = ?`, id).Row().Scan(&v.Label)
	}
	return v, nil
}

// usage : dernière utilisation des permissions du rôle et élévations, sur
// 90 jours, par les personnes concernées.
func (s *AccessReviewService) usage(ctx context.Context, v *AccessReview, now time.Time) error {
	role, ok := LookupRole(v.Role)
	if !ok || len(v.Members) == 0 {
		return nil
	}
	since := now.Add(-AccessReviewPeriod)
	principals := make([]string, len(v.Members))
	for i, m := range v.Members {
		principals[i] = string(UserPrincipal(m))
	}
	perms := make([]string, len(role.Permissions))
	for i, p := range role.Permissions {
		perms[i] = string(p)
	}
	var used []struct {
		Permission string
		Last       time.Time
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT permission, max(at) AS last FROM audit_log
		WHERE principal IN ? AND permission IN ? AND decision = 'ALLOW' AND at > ?
		GROUP BY permission`, principals, perms, since).Scan(&used).Error; err != nil {
		return err
	}
	for _, u := range used {
		info, _ := Info(Permission(u.Permission))
		v.Used = append(v.Used, PermissionUse{Name: Permission(u.Permission), Title: info.Title, LastUsedAt: u.Last})
		if v.LastUsedAt == nil || u.Last.After(*v.LastUsedAt) {
			last := u.Last
			v.LastUsedAt = &last
		}
	}
	sort.Slice(v.Used, func(i, j int) bool { return v.Used[i].LastUsedAt.After(v.Used[j].LastUsedAt) })
	v.UnusedCount = len(perms) - len(v.Used)
	v.Dormant = len(v.Used) == 0 && v.GrantedAt.Before(since)
	var n int64
	if err := s.DB.WithContext(ctx).Model(&elevationRow{}).
		Where("user_id IN ? AND resource = ? AND created_at > ?", v.Members, string(v.Resource), since).Count(&n).Error; err != nil {
		return err
	}
	v.Elevations = int(n)
	return nil
}

// decidable : la personne qui lit peut décider (pas son accès, geste détenu
// sur la ressource).
func (s *AccessReviewService) decidable(ctx context.Context, viewer Principal, v *AccessReview) error {
	if viewer == v.Principal {
		v.Self = true
	} else if _, id, err := viewer.Parse(); err == nil {
		for _, m := range v.Members {
			if m == id && v.Kind == "team" {
				v.Self = true
			}
		}
	}
	if v.Self {
		return nil
	}
	d, err := s.Engine.Check(ctx, viewer, IAMAccessReviewsManage, v.Resource)
	if errors.Is(err, ErrResourceNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	v.CanDecide = d.Allowed
	return nil
}

// List : toutes les liaisons soumises à la revue, la plus proche de
// l'échéance d'abord.
func (s *AccessReviewService) List(ctx context.Context, viewer Principal) ([]AccessReview, error) {
	rows, err := s.rows(ctx, s.DB, nil)
	if err != nil {
		return nil, err
	}
	now := s.now()
	out := make([]AccessReview, 0, len(rows))
	for _, r := range rows {
		v, err := s.describe(ctx, r, now)
		if err != nil {
			return nil, err
		}
		if err := s.usage(ctx, &v, now); err != nil {
			return nil, err
		}
		if err := s.decidable(ctx, viewer, &v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].DueAt.Equal(out[j].DueAt) {
			return out[i].DueAt.Before(out[j].DueAt)
		}
		return out[i].Label < out[j].Label
	})
	return out, nil
}

func cleanReviewNote(note string) (string, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > accessReviewNoteMax {
		return "", ErrReviewNote
	}
	return note, nil
}

// decision : charge la liaison et vérifie que caller peut en décider.
func (s *AccessReviewService) decision(ctx context.Context, caller Principal, bindingID uuid.UUID) (AccessReview, error) {
	r, err := s.one(ctx, s.DB, bindingID)
	if err != nil {
		return AccessReview{}, err
	}
	v, err := s.describe(ctx, r, s.now())
	if err != nil {
		return AccessReview{}, err
	}
	if err := s.decidable(ctx, caller, &v); err != nil {
		return AccessReview{}, err
	}
	if v.Self {
		return AccessReview{}, ErrReviewSelf
	}
	if !v.CanDecide {
		return AccessReview{}, ErrReviewScope
	}
	return v, nil
}

// Confirm : l'accès reste ; une nouvelle période de 90 jours commence.
func (s *AccessReviewService) Confirm(ctx context.Context, caller Principal, bindingID uuid.UUID, note string) (AccessReview, error) {
	note, err := cleanReviewNote(note)
	if err != nil {
		return AccessReview{}, err
	}
	v, err := s.decision(ctx, caller, bindingID)
	if err != nil {
		return AccessReview{}, err
	}
	now := s.now()
	if err := s.DB.WithContext(ctx).Exec(`INSERT INTO platform_access_reviews
			(binding_id, period_start, confirmed_by, confirmed_at, note) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (binding_id) DO UPDATE SET period_start = EXCLUDED.period_start, confirmed_by = EXCLUDED.confirmed_by,
			confirmed_at = EXCLUDED.confirmed_at, note = EXCLUDED.note, reminded_at = NULL, lapsed_at = NULL`,
		bindingID, now, string(caller), now, note).Error; err != nil {
		return AccessReview{}, err
	}
	s.record(ctx, "iam.accessReviews.confirm", caller, v, map[string]any{"note": note,
		"next_due_at": now.Add(AccessReviewPeriod)})
	r, err := s.one(ctx, s.DB, bindingID)
	if err != nil {
		return AccessReview{}, err
	}
	out, err := s.describe(ctx, r, now)
	if err != nil {
		return AccessReview{}, err
	}
	if err := s.usage(ctx, &out, now); err != nil {
		return AccessReview{}, err
	}
	return out, s.decidable(ctx, caller, &out)
}

// Revoke : l'accès est retiré aussitôt.
func (s *AccessReviewService) Revoke(ctx context.Context, caller Principal, bindingID uuid.UUID, note string) error {
	note, err := cleanReviewNote(note)
	if err != nil {
		return err
	}
	v, err := s.decision(ctx, caller, bindingID)
	if err != nil {
		return err
	}
	if _, err := RemoveRole(ctx, s.DB, v.Resource, v.Role, v.Principal, string(caller)); err != nil {
		return err
	}
	s.record(ctx, "iam.accessReviews.revoke", caller, v, map[string]any{"note": note})
	if s.Hooks != nil {
		s.Hooks.AccessRevoked(ctx, v, caller, note)
	}
	return nil
}

func (s *AccessReviewService) record(ctx context.Context, action string, actor Principal, v AccessReview, meta map[string]any) {
	if s.Hooks == nil {
		return
	}
	meta["role"] = v.Role
	meta["resource"] = string(v.Resource)
	meta["binding_id"] = v.BindingID.String()
	meta["due_at"] = v.DueAt
	s.Hooks.Record(ctx, StaffEvent{Action: action, Actor: actor, Resource: Platform, Target: string(v.Principal), Metadata: meta})
}

// Reviewers : personnes actives qui détiennent iam.accessReviews.manage
// sur platform.
func (s *AccessReviewService) Reviewers(ctx context.Context) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	if err := s.DB.WithContext(ctx).Model(&staffRow{}).Where("state = ?", StaffActive).Pluck("user_id", &ids).Error; err != nil {
		return nil, err
	}
	out := []uuid.UUID{}
	for _, id := range ids {
		d, err := s.Engine.Check(ctx, UserPrincipal(id), IAMAccessReviewsManage, Platform)
		if err != nil {
			return nil, err
		}
		if d.Allowed {
			out = append(out, id)
		}
	}
	sortUUIDs(out)
	return out, nil
}

// SweepResult : ce qu'un passage a fait.
type SweepResult struct {
	Reminded int
	Lapsed   int
	Removed  int
}

// Sweep : rappels 14 jours avant l'échéance (une fois par période), puis
// liaisons échues retirées (enforce) ou signalées une fois (warn).
func (s *AccessReviewService) Sweep(ctx context.Context) (SweepResult, error) {
	var res SweepResult
	rows, err := s.rows(ctx, s.DB, nil)
	if err != nil {
		return res, err
	}
	now := s.now()
	var reviewers []uuid.UUID
	var reviewersErr error
	loaded := false
	loadReviewers := func() ([]uuid.UUID, error) {
		if !loaded {
			loaded = true
			reviewers, reviewersErr = s.Reviewers(ctx)
		}
		return reviewers, reviewersErr
	}
	var due []AccessReview
	for _, r := range rows {
		dueAt := r.PeriodStart.Add(AccessReviewPeriod)
		switch {
		case !now.Before(dueAt) && (s.Enforce || r.LapsedAt == nil):
			v, err := s.describe(ctx, r, now)
			if err != nil {
				return res, err
			}
			who, err := loadReviewers()
			if err != nil {
				return res, err
			}
			if s.Enforce {
				if _, err := RemoveRole(ctx, s.DB, v.Resource, v.Role, v.Principal, AccessReviewActor); err != nil {
					return res, err
				}
				res.Removed++
				s.record(ctx, "iam.accessReviews.expire", AccessReviewActor, v, map[string]any{"mode": "enforce"})
			} else {
				if err := s.DB.WithContext(ctx).Exec(`INSERT INTO platform_access_reviews (binding_id, period_start, lapsed_at)
					VALUES (?, ?, ?) ON CONFLICT (binding_id) DO UPDATE SET lapsed_at = EXCLUDED.lapsed_at`,
					r.BindingID, r.PeriodStart, now).Error; err != nil {
					return res, err
				}
				res.Lapsed++
				s.record(ctx, "iam.accessReviews.lapse", AccessReviewActor, v, map[string]any{"mode": "warn"})
			}
			if s.Hooks != nil {
				s.Hooks.AccessLapsed(ctx, v, who, s.Enforce)
			}
		case !now.Before(dueAt.Add(-AccessReviewNotice)) && now.Before(dueAt) &&
			(r.RemindedAt == nil || r.RemindedAt.Before(r.PeriodStart)):
			v, err := s.describe(ctx, r, now)
			if err != nil {
				return res, err
			}
			if err := s.usage(ctx, &v, now); err != nil {
				return res, err
			}
			if err := s.DB.WithContext(ctx).Exec(`INSERT INTO platform_access_reviews (binding_id, period_start, reminded_at)
				VALUES (?, ?, ?) ON CONFLICT (binding_id) DO UPDATE SET reminded_at = EXCLUDED.reminded_at`,
				r.BindingID, r.PeriodStart, now).Error; err != nil {
				return res, err
			}
			due = append(due, v)
		}
	}
	res.Reminded = len(due)
	if len(due) > 0 && s.Hooks != nil {
		who, err := loadReviewers()
		if err != nil {
			return res, err
		}
		sort.SliceStable(due, func(i, j int) bool { return due[i].DueAt.Before(due[j].DueAt) })
		s.Hooks.ReviewsDue(ctx, who, due)
	}
	return res, nil
}

// AccessReviewSweepEvery : fréquence des passages.
const AccessReviewSweepEvery = time.Hour

// Run : un passage tout de suite, puis toutes les heures, jusqu'à ctx.
func (s *AccessReviewService) Run(ctx context.Context, every time.Duration, onErr func(error)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := s.Sweep(ctx); err != nil && onErr != nil && ctx.Err() == nil {
			onErr(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
