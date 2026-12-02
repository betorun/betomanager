package iam

import (
	"context"
	"database/sql"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Équipes de l'exploitant (ADR 0021 §8, lot 7). À grande échelle, on donne
// les rôles à des équipes (« SRE Dakar ») plutôt qu'à des personnes. Une
// équipe est un principal "group:{id}" : ses rôles sont des liaisons IAM
// ordinaires sous platform, que le moteur donne à chacun de ses membres
// (GormStore.GroupsOf).
//
// Entrer dans une équipe ou en sortir est un changement d'accès, soumis aux
// règles du personnel :
//   - membres : des personnes actives de l'annuaire ; la suspension les
//     retire de toutes leurs équipes ;
//   - qui change les membres détient iam.staff.setIamPolicy sur chaque
//     ressource où l'équipe a un rôle ; qui change ses rôles, sur chaque
//     ressource d'un rôle donné ou retiré (StaffService.checkGrantable) ;
//   - personne ne change ses propres accès : ni s'ajouter, ni se retirer,
//     ni changer les rôles ou supprimer une équipe dont on est membre ;
//   - mêmes rôles attribuables qu'à une personne (StaffAssignable).

const (
	teamMaxMembers     = 200
	teamDisplayNameMax = 100
	teamDescriptionMax = 500
)

var (
	ErrTeamNotFound       = errors.New("team not found")
	ErrTeamIDTaken        = errors.New("a team with this identifier already exists")
	ErrInvalidTeamID      = errors.New("team identifier must be 3-63 chars: lowercase letters, digits and hyphens, starting with a letter")
	ErrTeamDisplayName    = errors.New("give the team a name of at most 100 characters")
	ErrTeamDescription    = errors.New("the description is limited to 500 characters")
	ErrTeamTooManyMembers = errors.New("at most 200 people per team")
	ErrTeamMemberNotStaff = errors.New("only active people of the team can join a team")
)

type teamRow struct {
	ID          uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	TeamID      string
	DisplayName string
	Description string
	CreatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (teamRow) TableName() string { return "platform_teams" }

type teamMemberRow struct {
	TeamID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	UserID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	AddedBy string
	AddedAt time.Time
}

func (teamMemberRow) TableName() string { return "platform_team_members" }

// TeamMember : une personne d'une équipe.
type TeamMember struct {
	UserID   uuid.UUID `json:"user_id"`
	Email    string    `json:"email"`
	FullName string    `json:"full_name"`
	AddedBy  string    `json:"added_by"`
	AddedAt  time.Time `json:"added_at"`
}

// Team : une équipe, ses membres et ses rôles.
type Team struct {
	ID          uuid.UUID          `json:"id"`
	TeamID      string             `json:"team_id"`
	DisplayName string             `json:"display_name"`
	Description string             `json:"description"`
	Principal   Principal          `json:"principal"`
	CreatedBy   string             `json:"created_by"`
	CreatedAt   time.Time          `json:"created_at"`
	UpdatedAt   time.Time          `json:"updated_at"`
	Members     []TeamMember       `json:"members"`
	Bindings    []StaffBindingView `json:"bindings"`
}

// TeamRef : équipe d'une personne, avec les rôles qu'elle lui apporte.
type TeamRef struct {
	ID          uuid.UUID          `json:"id"`
	TeamID      string             `json:"team_id"`
	DisplayName string             `json:"display_name"`
	Bindings    []StaffBindingView `json:"bindings"`
}

// TeamService : équipes de l'exploitant.
type TeamService struct {
	DB     *gorm.DB
	Engine *Engine
	Hooks  StaffHooks
	Now    func() time.Time
}

func (s *TeamService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *TeamService) staff() *StaffService { return &StaffService{DB: s.DB, Engine: s.Engine} }

func (s *TeamService) record(ctx context.Context, action string, caller Principal, team teamRow, meta map[string]any) {
	if s.Hooks == nil {
		return
	}
	if meta == nil {
		meta = map[string]any{}
	}
	meta["team_id"] = team.TeamID
	s.Hooks.Record(ctx, StaffEvent{Action: action, Actor: caller, Resource: Platform, Target: string(GroupPrincipal(team.ID)),
		Metadata: meta})
}

// ── Lecture ──────────────────────────────────────────────────────────────

// List : toutes les équipes, par identifiant.
func (s *TeamService) List(ctx context.Context) ([]Team, error) {
	var rows []teamRow
	if err := s.DB.WithContext(ctx).Order("team_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]Team, 0, len(rows))
	for _, r := range rows {
		t, err := s.view(ctx, s.DB, r)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// Get : une équipe.
func (s *TeamService) Get(ctx context.Context, id uuid.UUID) (Team, error) {
	var r teamRow
	if err := s.DB.WithContext(ctx).Where("id = ?", id).First(&r).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return Team{}, ErrTeamNotFound
		}
		return Team{}, err
	}
	return s.view(ctx, s.DB, r)
}

func (s *TeamService) view(ctx context.Context, db *gorm.DB, r teamRow) (Team, error) {
	t := Team{ID: r.ID, TeamID: r.TeamID, DisplayName: r.DisplayName, Description: r.Description,
		Principal: GroupPrincipal(r.ID), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		Members: []TeamMember{}}
	err := db.WithContext(ctx).Raw(`SELECT m.user_id, COALESCE(u.email, '') AS email, COALESCE(u.full_name, '') AS full_name,
			m.added_by, m.added_at
		FROM platform_team_members m LEFT JOIN users u ON u.id = m.user_id
		WHERE m.team_id = ? ORDER BY lower(u.email)`, r.ID).Scan(&t.Members).Error
	if err != nil {
		return t, err
	}
	if t.Bindings, err = teamBindings(ctx, db, r.ID); err != nil {
		return t, err
	}
	return t, nil
}

func teamBindings(ctx context.Context, db *gorm.DB, id uuid.UUID) ([]StaffBindingView, error) {
	rows, err := operatorBindingsOf(ctx, db, GroupPrincipal(id))
	if err != nil {
		return nil, err
	}
	out := make([]StaffBindingView, 0, len(rows))
	for _, b := range rows {
		out = append(out, bindingView(b))
	}
	return out, nil
}

func bindingView(b bindingRow) StaffBindingView {
	src := StaffFromInvite
	if b.CreatedBy == ConfigActor {
		src = StaffFromConfig
	}
	title := b.Role
	if role, ok := LookupRole(b.Role); ok {
		title = role.Title
	}
	return StaffBindingView{StaffBinding: StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)},
		Title: title, Source: src, GrantedBy: b.CreatedBy, GrantedAt: b.CreatedAt}
}

// teamsOf : équipes d'une personne, avec leurs rôles.
func teamsOf(ctx context.Context, db *gorm.DB, userID uuid.UUID) ([]TeamRef, error) {
	var rows []teamRow
	if err := db.WithContext(ctx).Raw(`SELECT t.* FROM platform_teams t
		JOIN platform_team_members m ON m.team_id = t.id WHERE m.user_id = ? ORDER BY t.team_id`, userID).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]TeamRef, 0, len(rows))
	for _, r := range rows {
		b, err := teamBindings(ctx, db, r.ID)
		if err != nil {
			return nil, err
		}
		out = append(out, TeamRef{ID: r.ID, TeamID: r.TeamID, DisplayName: r.DisplayName, Bindings: b})
	}
	return out, nil
}

// operatorBindingsWithTeams : liaisons de la personne sur les ressources de
// l'exploitant, les siennes et celles de ses équipes.
func operatorBindingsWithTeams(ctx context.Context, db *gorm.DB, userID uuid.UUID) ([]bindingRow, error) {
	rows, err := operatorBindingsOf(ctx, db, UserPrincipal(userID))
	if err != nil {
		return nil, err
	}
	var teams []uuid.UUID
	if err := db.WithContext(ctx).Raw(`SELECT team_id FROM platform_team_members WHERE user_id = ?`, userID).
		Scan(&teams).Error; err != nil {
		return nil, err
	}
	for _, t := range teams {
		more, err := operatorBindingsOf(ctx, db, GroupPrincipal(t))
		if err != nil {
			return nil, err
		}
		rows = append(rows, more...)
	}
	return rows, nil
}

// inTeam : la personne est membre de l'équipe.
func inTeam(ctx context.Context, db *gorm.DB, teamID uuid.UUID, p Principal) (bool, error) {
	kind, id, err := p.Parse()
	if err != nil || kind != KindUser {
		return false, nil
	}
	var n int64
	err = db.WithContext(ctx).Model(&teamMemberRow{}).Where("team_id = ? AND user_id = ?", teamID, id).Count(&n).Error
	return n > 0, err
}

// ── Écriture ─────────────────────────────────────────────────────────────

// TeamInput : identité d'une équipe.
type TeamInput struct {
	TeamID      string
	DisplayName string
	Description string
}

func cleanTeamText(displayName, description string) (string, string, error) {
	displayName = strings.TrimSpace(displayName)
	if displayName == "" || utf8.RuneCountInString(displayName) > teamDisplayNameMax {
		return "", "", ErrTeamDisplayName
	}
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > teamDescriptionMax {
		return "", "", ErrTeamDescription
	}
	return displayName, description, nil
}

// Create : une équipe vide, sans rôle (elle ne donne encore rien).
func (s *TeamService) Create(ctx context.Context, caller Principal, in TeamInput) (Team, error) {
	teamID := strings.TrimSpace(in.TeamID)
	if !groupIDRe.MatchString(teamID) || strings.Contains(teamID, "--") {
		return Team{}, ErrInvalidTeamID
	}
	name, desc, err := cleanTeamText(in.DisplayName, in.Description)
	if err != nil {
		return Team{}, err
	}
	now := s.now()
	row := teamRow{ID: uuid.New(), TeamID: teamID, DisplayName: name, Description: desc, CreatedBy: string(caller),
		CreatedAt: now, UpdatedAt: now}
	if err := s.DB.WithContext(ctx).Create(&row).Error; err != nil {
		if isUniqueViolation(err) {
			return Team{}, ErrTeamIDTaken
		}
		return Team{}, err
	}
	s.record(ctx, "iam.teams.create", caller, row, map[string]any{"display_name": name})
	return s.view(ctx, s.DB, row)
}

// Update : nom et description (l'identifiant ne change pas).
func (s *TeamService) Update(ctx context.Context, caller Principal, id uuid.UUID, displayName, description string) (Team, error) {
	name, desc, err := cleanTeamText(displayName, description)
	if err != nil {
		return Team{}, err
	}
	var row teamRow
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = lockTeam(tx, id); err != nil {
			return err
		}
		row.DisplayName, row.Description, row.UpdatedAt = name, desc, s.now()
		return tx.Model(&teamRow{}).Where("id = ?", id).Updates(map[string]any{
			"display_name": name, "description": desc, "updated_at": row.UpdatedAt}).Error
	})
	if err != nil {
		return Team{}, err
	}
	s.record(ctx, "iam.teams.update", caller, row, map[string]any{"display_name": name})
	return s.view(ctx, s.DB, row)
}

// SetMembers : remplace les membres. Qui agit ne s'ajoute ni ne se retire,
// et détient iam.staff.setIamPolicy sur chaque ressource des rôles de
// l'équipe.
func (s *TeamService) SetMembers(ctx context.Context, caller Principal, id uuid.UUID, userIDs []uuid.UUID) (Team, error) {
	want := map[uuid.UUID]bool{}
	for _, u := range userIDs {
		want[u] = true
	}
	if len(want) > teamMaxMembers {
		return Team{}, ErrTeamTooManyMembers
	}
	var row teamRow
	var added, removed []uuid.UUID
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = lockTeam(tx, id); err != nil {
			return err
		}
		var current []uuid.UUID
		if err := tx.Model(&teamMemberRow{}).Where("team_id = ?", id).Pluck("user_id", &current).Error; err != nil {
			return err
		}
		have := map[uuid.UUID]bool{}
		for _, u := range current {
			have[u] = true
			if !want[u] {
				removed = append(removed, u)
			}
		}
		for u := range want {
			if !have[u] {
				added = append(added, u)
			}
		}
		sortUUIDs(added)
		sortUUIDs(removed)
		for _, u := range append(append([]uuid.UUID{}, added...), removed...) {
			if UserPrincipal(u) == caller {
				return ErrStaffSelf
			}
		}
		if len(added) == 0 && len(removed) == 0 {
			return nil
		}
		if err := s.checkTeamResources(ctx, tx, caller, id); err != nil {
			return err
		}
		if len(added) > 0 {
			var n int64
			if err := tx.Model(&staffRow{}).Where("user_id IN ? AND state = ?", added, StaffActive).Count(&n).Error; err != nil {
				return err
			}
			if int(n) != len(added) {
				return ErrTeamMemberNotStaff
			}
		}
		if len(removed) > 0 {
			if err := tx.Where("team_id = ? AND user_id IN ?", id, removed).Delete(&teamMemberRow{}).Error; err != nil {
				return err
			}
		}
		now := s.now()
		for _, u := range added {
			if err := tx.Create(&teamMemberRow{TeamID: id, UserID: u, AddedBy: string(caller), AddedAt: now}).Error; err != nil {
				return err
			}
		}
		return tx.Model(&teamRow{}).Where("id = ?", id).Update("updated_at", now).Error
	})
	if err != nil {
		return Team{}, err
	}
	for _, u := range append(append([]uuid.UUID{}, added...), removed...) {
		notifyChanged(UserPrincipal(u))
	}
	if len(added) > 0 || len(removed) > 0 {
		s.record(ctx, "iam.teams.setMembers", caller, row, map[string]any{"added": added, "removed": removed})
	}
	return s.view(ctx, s.DB, row)
}

// SetBindings : remplace les rôles de l'équipe (jamais ceux d'une équipe
// dont on est membre).
func (s *TeamService) SetBindings(ctx context.Context, caller Principal, id uuid.UUID, bindings []StaffBinding) (Team, error) {
	var row teamRow
	var added, removed []StaffBinding
	team := GroupPrincipal(id)
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = lockTeam(tx, id); err != nil {
			return err
		}
		if member, err := inTeam(ctx, tx, id, caller); err != nil {
			return err
		} else if member {
			return ErrStaffSelf
		}
		current, err := operatorBindingsOf(ctx, tx, team)
		if err != nil {
			return err
		}
		have := map[StaffBinding]bool{}
		for _, b := range current {
			have[StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)}] = true
		}
		want := map[StaffBinding]bool{}
		for _, b := range bindings {
			b.Role = strings.TrimSpace(b.Role)
			b.Resource = ResourceName(strings.TrimSpace(string(b.Resource)))
			want[b] = true
		}
		for b := range want {
			if !have[b] {
				added = append(added, b)
			}
		}
		for b := range have {
			if !want[b] {
				removed = append(removed, b)
			}
		}
		if len(want) > staffMaxBindings {
			return ErrStaffTooManyBindings
		}
		sortBindings(added)
		sortBindings(removed)
		if _, err := s.staff().checkGrantable(ctx, caller, added, removed); err != nil {
			return err
		}
		for _, b := range removed {
			if _, err := RemoveRole(ctx, tx, b.Resource, b.Role, team, string(caller)); err != nil {
				return err
			}
		}
		for _, b := range added {
			if err := AddBinding(ctx, tx, Binding{Resource: b.Resource, Role: b.Role, Principal: team}, string(caller)); err != nil {
				return err
			}
		}
		return tx.Model(&teamRow{}).Where("id = ?", id).Update("updated_at", s.now()).Error
	})
	if err != nil {
		return Team{}, err
	}
	if len(added) > 0 || len(removed) > 0 {
		s.record(ctx, "iam.teams.setIamPolicy", caller, row, map[string]any{"added": added, "removed": removed})
	}
	return s.view(ctx, s.DB, row)
}

// Delete : retire les rôles de l'équipe, ses membres, puis l'équipe.
func (s *TeamService) Delete(ctx context.Context, caller Principal, id uuid.UUID) error {
	var row teamRow
	var removed []StaffBinding
	var members []uuid.UUID
	team := GroupPrincipal(id)
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if row, err = lockTeam(tx, id); err != nil {
			return err
		}
		if member, err := inTeam(ctx, tx, id, caller); err != nil {
			return err
		} else if member {
			return ErrStaffSelf
		}
		current, err := operatorBindingsOf(ctx, tx, team)
		if err != nil {
			return err
		}
		for _, b := range current {
			removed = append(removed, StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)})
		}
		if _, err := s.staff().checkGrantable(ctx, caller, nil, removed); err != nil {
			return err
		}
		for _, b := range removed {
			if _, err := RemoveRole(ctx, tx, b.Resource, b.Role, team, string(caller)); err != nil {
				return err
			}
		}
		if err := tx.Model(&teamMemberRow{}).Where("team_id = ?", id).Pluck("user_id", &members).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", id).Delete(&teamRow{}).Error
	})
	if err != nil {
		return err
	}
	for _, u := range members {
		notifyChanged(UserPrincipal(u))
	}
	s.record(ctx, "iam.teams.delete", caller, row, map[string]any{"removed": removed, "members": members})
	return nil
}

// checkTeamResources : qui change les membres détient iam.staff.setIamPolicy
// sur chaque ressource où l'équipe a un rôle.
func (s *TeamService) checkTeamResources(ctx context.Context, tx *gorm.DB, caller Principal, id uuid.UUID) error {
	current, err := operatorBindingsOf(ctx, tx, GroupPrincipal(id))
	if err != nil {
		return err
	}
	list := make([]StaffBinding, 0, len(current))
	for _, b := range current {
		list = append(list, StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)})
	}
	if len(list) == 0 {
		// Une équipe sans rôle ne donne rien : le geste sur platform suffit.
		list = append(list, StaffBinding{Resource: Platform})
	}
	_, err = s.staff().checkGrantable(ctx, caller, nil, list)
	return err
}

// leaveAllTeams : retire la personne de toutes ses équipes (suspension).
func leaveAllTeams(tx *gorm.DB, userID uuid.UUID) ([]uuid.UUID, error) {
	var teams []uuid.UUID
	if err := tx.Model(&teamMemberRow{}).Where("user_id = ?", userID).Pluck("team_id", &teams).Error; err != nil {
		return nil, err
	}
	if len(teams) == 0 {
		return nil, nil
	}
	return teams, tx.Where("user_id = ?", userID).Delete(&teamMemberRow{}).Error
}

func lockTeam(tx *gorm.DB, id uuid.UUID) (teamRow, error) {
	var row teamRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ErrTeamNotFound
	}
	return row, err
}

func sortUUIDs(list []uuid.UUID) {
	sort.Slice(list, func(i, j int) bool { return list[i].String() < list[j].String() })
}

// teamLabel : nom d'une équipe pour un message ("" si inconnue).
func teamLabel(ctx context.Context, db *gorm.DB, id uuid.UUID) string {
	var name string
	if err := db.WithContext(ctx).Raw(`SELECT display_name FROM platform_teams WHERE id = ?`, id).Row().Scan(&name); err != nil &&
		!errors.Is(err, sql.ErrNoRows) {
		return ""
	}
	return name
}
