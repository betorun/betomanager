package iam

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Personnel de l'exploitant (ADR 0021 §8, lot 3) : annuaire, invitations,
// rôles et suspension. Les accès sont des liaisons IAM ordinaires sur des
// ressources de l'exploitant ; ce service ajoute les règles propres au
// personnel :
//
//   - un rôle donné depuis le back-office est un rôle de l'exploitant
//     attribuable (StaffAssignable) : jamais propriétaire, agent de cluster
//     ni ancien administrateur ;
//   - qui donne ou retire un rôle sur une ressource doit détenir
//     iam.staff.setIamPolicy sur cette ressource ;
//   - personne ne change ses propres accès ni ne se suspend ;
//   - les propriétaires et les personnes déclarées en configuration ne se
//     gèrent que par la configuration ;
//   - une invitation ne devient des accès qu'acceptée par la personne
//     invitée elle-même (adresse vérifiée identique), avec un second facteur
//     récent, et si l'auteur de l'invitation détient toujours ses droits.

// ConfigActor : auteur des liaisons et des lignes posées par la configuration.
const ConfigActor = "system:config"

// Durées et bornes.
const (
	StaffInvitationTTL    = 72 * time.Hour
	staffReasonMin        = 10
	staffReasonMax        = 500
	staffNoteMax          = 500
	staffMaxBindings      = 50
	staffInvitationTokenN = 32
)

// États et sources de l'annuaire.
const (
	StaffActive     = "active"
	StaffSuspended  = "suspended"
	StaffFromConfig = "config"
	StaffFromInvite = "backoffice"
)

var (
	ErrStaffNotFound         = errors.New("this person is not in the team")
	ErrStaffSelf             = errors.New("you cannot change your own access: ask another person of the team")
	ErrStaffManagedByConfig  = errors.New("this person is declared in the platform configuration: change the configuration instead")
	ErrStaffSuspended        = errors.New("this person is suspended: invite them again to give them access")
	ErrStaffAlreadyMember    = errors.New("this person is already in the team: change their roles instead")
	ErrStaffInvalidEmail     = errors.New("enter a valid email address")
	ErrStaffNoBinding        = errors.New("give at least one role")
	ErrStaffTooManyBindings  = errors.New("at most 50 roles per person")
	ErrStaffRoleNotGrantable = errors.New("this role cannot be given from the back office")
	ErrStaffReason           = errors.New("give a reason of 10 to 500 characters")
	ErrStaffNote             = errors.New("the note is limited to 500 characters")
	ErrStaffEscalation       = errors.New("you need iam.staff.setIamPolicy on every resource you give or remove a role on")
	ErrInvitationNotFound    = errors.New("invitation not found")
	ErrInvitationInvalid     = errors.New("this invitation link is invalid, expired or already used: ask for a new one")
	ErrInvitationWrongUser   = errors.New("this invitation was sent to another email address: sign in with that account")
	ErrInvitationUnverified  = errors.New("verify your email address before accepting the invitation")
	ErrInvitationStale       = errors.New("the person who invited you no longer holds these rights: ask for a new invitation")
)

// StaffBinding : un rôle de l'exploitant sur une ressource de l'exploitant.
type StaffBinding struct {
	Role     string       `json:"role" description:"Rôle de l'exploitant (GET /admin/operator-roles)"`
	Resource ResourceName `json:"resource" description:"platform, platform/regions/{code} ou platform/clusters/{id}"`
}

// StaffBindingView : liaison d'une personne, avec son origine.
type StaffBindingView struct {
	StaffBinding
	Title string `json:"title"`
	// Source : config (posée par la configuration, non modifiable ici) ou backoffice.
	Source    string    `json:"source"`
	GrantedBy string    `json:"granted_by"`
	GrantedAt time.Time `json:"granted_at"`
}

// StaffMember : une personne de l'équipe.
type StaffMember struct {
	UserID        uuid.UUID          `json:"user_id"`
	Email         string             `json:"email"`
	FullName      string             `json:"full_name"`
	State         string             `json:"state"`
	Source        string             `json:"source"`
	Owner         bool               `json:"owner"`
	InvitedBy     string             `json:"invited_by"`
	JoinedAt      time.Time          `json:"joined_at"`
	SuspendedAt   *time.Time         `json:"suspended_at,omitempty"`
	SuspendedBy   string             `json:"suspended_by,omitempty"`
	SuspendReason string             `json:"suspend_reason,omitempty"`
	Bindings      []StaffBindingView `json:"bindings"`
	// Teams : équipes de la personne et les rôles qu'elles lui apportent.
	Teams []TeamRef `json:"teams"`
	// Location : pays de résidence (ISO 3166-1 alpha-2), vide si inconnu.
	Location   string   `json:"location"`
	Clearances []string `json:"clearances"`
}

// StaffInvitation : invitation en attente (le jeton n'est jamais rendu).
type StaffInvitation struct {
	ID        uuid.UUID      `json:"id"`
	Email     string         `json:"email"`
	Bindings  []StaffBinding `json:"bindings"`
	Note      string         `json:"note,omitempty"`
	InvitedBy string         `json:"invited_by"`
	CreatedAt time.Time      `json:"created_at"`
	ExpiresAt time.Time      `json:"expires_at"`
}

// StaffEvent : changement à inscrire au journal d'audit.
type StaffEvent struct {
	Action   string // iam.staff.invite, .accept, .revokeInvitation, .setIamPolicy, .suspend
	Actor    Principal
	Resource ResourceName
	Target   string // personne ou adresse visée
	Metadata map[string]any
}

// StaffHooks : effets hors du paquet iam (e-mail, sessions, assistance,
// journal). Appelés après l'enregistrement, jamais dans la transaction.
type StaffHooks interface {
	InvitationCreated(ctx context.Context, inv StaffInvitation, token string, by Principal)
	// StaffSuspended : clore les accès d'assistance, révoquer les sessions.
	StaffSuspended(ctx context.Context, userID uuid.UUID, by Principal) error
	Record(ctx context.Context, e StaffEvent)
}

// StaffService : personnel de l'exploitant.
type StaffService struct {
	DB     *gorm.DB
	Engine *Engine
	Hooks  StaffHooks
	Now    func() time.Time
}

func (s *StaffService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

type staffRow struct {
	UserID        uuid.UUID `gorm:"primaryKey"`
	State         string
	Source        string
	Location      string
	Clearances    pq.StringArray `gorm:"type:text[]"`
	InvitedBy     string
	JoinedAt      time.Time
	SuspendedAt   *time.Time
	SuspendedBy   string
	SuspendReason string
	UpdatedAt     time.Time
}

func (staffRow) TableName() string { return "platform_staff" }

type invitationRow struct {
	ID         uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	Email      string
	TokenHash  []byte
	Bindings   []byte `gorm:"type:jsonb"`
	Note       string
	InvitedBy  string
	CreatedAt  time.Time
	ExpiresAt  time.Time
	AcceptedAt *time.Time
	AcceptedBy *uuid.UUID
	RevokedAt  *time.Time
	RevokedBy  string
}

func (invitationRow) TableName() string { return "platform_staff_invitations" }

func (r invitationRow) view() StaffInvitation {
	var b []StaffBinding
	_ = json.Unmarshal(r.Bindings, &b)
	return StaffInvitation{ID: r.ID, Email: r.Email, Bindings: b, Note: r.Note, InvitedBy: r.InvitedBy,
		CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}
}

// ── Lecture ──────────────────────────────────────────────────────────────

// List : l'annuaire (actifs puis suspendus, par adresse) et les invitations
// en attente.
func (s *StaffService) List(ctx context.Context) ([]StaffMember, []StaffInvitation, error) {
	var rows []staffRow
	if err := s.DB.WithContext(ctx).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	members, err := s.members(ctx, rows)
	if err != nil {
		return nil, nil, err
	}
	sort.Slice(members, func(i, j int) bool {
		if members[i].State != members[j].State {
			return members[i].State == StaffActive
		}
		return members[i].Email < members[j].Email
	})
	var invs []invitationRow
	if err := s.DB.WithContext(ctx).Where("accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?", s.now()).
		Order("created_at DESC").Find(&invs).Error; err != nil {
		return nil, nil, err
	}
	out := make([]StaffInvitation, 0, len(invs))
	for _, r := range invs {
		out = append(out, r.view())
	}
	return members, out, nil
}

// Get : une personne de l'équipe et ses accès.
func (s *StaffService) Get(ctx context.Context, userID uuid.UUID) (StaffMember, error) {
	var r staffRow
	if err := s.DB.WithContext(ctx).Where("user_id = ?", userID).First(&r).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return StaffMember{}, ErrStaffNotFound
		}
		return StaffMember{}, err
	}
	return s.member(ctx, s.DB, r)
}

// IsActive : la personne est membre actif de l'équipe Bisorun.
func (s *StaffService) IsActive(ctx context.Context, userID uuid.UUID) (bool, error) {
	var n int64
	err := s.DB.WithContext(ctx).Model(&staffRow{}).
		Where("user_id = ? AND state = ?", userID, StaffActive).Count(&n).Error
	return n > 0, err
}

func (s *StaffService) member(ctx context.Context, db *gorm.DB, r staffRow) (StaffMember, error) {
	m := StaffMember{UserID: r.UserID, State: r.State, Source: r.Source, InvitedBy: r.InvitedBy, JoinedAt: r.JoinedAt,
		SuspendedAt: r.SuspendedAt, SuspendedBy: r.SuspendedBy, SuspendReason: r.SuspendReason, Bindings: []StaffBindingView{},
		Location: r.Location, Clearances: append([]string{}, r.Clearances...)}
	if err := db.WithContext(ctx).Raw(`SELECT email, full_name FROM users WHERE id = ?`, r.UserID).
		Row().Scan(&m.Email, &m.FullName); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return m, err
	}
	rows, err := operatorBindingsOf(ctx, db, UserPrincipal(r.UserID))
	if err != nil {
		return m, err
	}
	for _, b := range rows {
		m.Bindings = append(m.Bindings, bindingView(ctx, db, b))
		if b.Role == RolePlatformOwner && ResourceName(b.ResourceName) == Platform {
			m.Owner = true
		}
	}
	if m.Teams, err = teamsOf(ctx, db, r.UserID); err != nil {
		return m, err
	}
	return m, nil
}

// members : vue de tout l'annuaire en quatre requêtes (comptes, équipes,
// liaisons des personnes et des équipes, rôles sur mesure), pas par personne.
func (s *StaffService) members(ctx context.Context, rows []staffRow) ([]StaffMember, error) {
	out := make([]StaffMember, 0, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	db := s.DB.WithContext(ctx)
	ids := make([]uuid.UUID, len(rows))
	for i, r := range rows {
		ids[i] = r.UserID
	}
	var users []struct {
		ID       uuid.UUID
		Email    string
		FullName string
	}
	if err := db.Raw(`SELECT id, email, full_name FROM users WHERE id IN ?`, ids).Scan(&users).Error; err != nil {
		return nil, err
	}
	byUser := make(map[uuid.UUID]int, len(users))
	for i, u := range users {
		byUser[u.ID] = i
	}
	var memberships []struct {
		UserID uuid.UUID
		teamRow
	}
	if err := db.Raw(`SELECT m.user_id, t.* FROM platform_team_members m JOIN platform_teams t ON t.id = m.team_id
		WHERE m.user_id IN ? ORDER BY t.team_id`, ids).Scan(&memberships).Error; err != nil {
		return nil, err
	}
	principals := make([]string, 0, len(ids)+len(memberships))
	for _, id := range ids {
		principals = append(principals, string(UserPrincipal(id)))
	}
	seenTeam := map[uuid.UUID]bool{}
	for _, m := range memberships {
		if !seenTeam[m.ID] {
			seenTeam[m.ID] = true
			principals = append(principals, string(GroupPrincipal(m.ID)))
		}
	}
	var bindings []bindingRow
	if err := db.Where("principal IN ? AND (resource_name = 'platform' OR resource_name LIKE 'platform/%')", principals).
		Order("resource_name, role").Find(&bindings).Error; err != nil {
		return nil, err
	}
	var custom []string
	for _, b := range bindings {
		if IsOperatorCustomRoleName(b.Role) {
			custom = append(custom, b.Role)
		}
	}
	customRoles, err := loadCustomRoles(ctx, s.DB, custom)
	if err != nil {
		return nil, err
	}
	title := func(role string) string {
		if r, ok := LookupRole(role); ok && r.Title != "" {
			return r.Title
		}
		if r, ok := customRoles[role]; ok && r.Title != "" {
			return r.Title
		}
		return role
	}
	view := func(b bindingRow) StaffBindingView {
		src := StaffFromInvite
		if b.CreatedBy == ConfigActor {
			src = StaffFromConfig
		}
		return StaffBindingView{StaffBinding: StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)},
			Title: title(b.Role), Source: src, GrantedBy: b.CreatedBy, GrantedAt: b.CreatedAt}
	}
	byPrincipal := map[string][]StaffBindingView{}
	owner := map[string]bool{}
	for _, b := range bindings {
		byPrincipal[b.Principal] = append(byPrincipal[b.Principal], view(b))
		if b.Role == RolePlatformOwner && ResourceName(b.ResourceName) == Platform {
			owner[b.Principal] = true
		}
	}
	teams := map[uuid.UUID][]TeamRef{}
	for _, m := range memberships {
		tb := byPrincipal[string(GroupPrincipal(m.ID))]
		if tb == nil {
			tb = []StaffBindingView{}
		}
		teams[m.UserID] = append(teams[m.UserID], TeamRef{ID: m.ID, TeamID: m.TeamID, DisplayName: m.DisplayName, Bindings: tb})
	}
	for _, r := range rows {
		p := string(UserPrincipal(r.UserID))
		m := StaffMember{UserID: r.UserID, State: r.State, Source: r.Source, InvitedBy: r.InvitedBy, JoinedAt: r.JoinedAt,
			SuspendedAt: r.SuspendedAt, SuspendedBy: r.SuspendedBy, SuspendReason: r.SuspendReason,
			Bindings: append([]StaffBindingView{}, byPrincipal[p]...), Owner: owner[p],
			Location: r.Location, Clearances: append([]string{}, r.Clearances...), Teams: teams[r.UserID]}
		if m.Teams == nil {
			m.Teams = []TeamRef{}
		}
		if i, ok := byUser[r.UserID]; ok {
			m.Email, m.FullName = users[i].Email, users[i].FullName
		}
		out = append(out, m)
	}
	return out, nil
}

// operatorBindingsOf : liaisons de p sur les ressources de l'exploitant.
func operatorBindingsOf(ctx context.Context, db *gorm.DB, p Principal) ([]bindingRow, error) {
	var rows []bindingRow
	err := db.WithContext(ctx).
		Where("principal = ? AND (resource_name = ? OR resource_name LIKE ?)", string(p), string(Platform), platformPrefix+"%").
		Order("resource_name, role").Find(&rows).Error
	return rows, err
}

// ── Invitations ──────────────────────────────────────────────────────────

// Invite : invitation par e-mail, lien valable 72 h ; une invitation ouverte
// pour la même adresse est remplacée.
func (s *StaffService) Invite(ctx context.Context, caller Principal, email string, bindings []StaffBinding, note string) (StaffInvitation, error) {
	addr, err := normalizeStaffEmail(email)
	if err != nil {
		return StaffInvitation{}, err
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > staffNoteMax {
		return StaffInvitation{}, ErrStaffNote
	}
	bindings, err = s.checkGrantable(ctx, caller, bindings, nil)
	if err != nil {
		return StaffInvitation{}, err
	}
	if len(bindings) == 0 {
		return StaffInvitation{}, ErrStaffNoBinding
	}
	var existing staffRow
	err = s.DB.WithContext(ctx).Raw(`SELECT s.* FROM platform_staff s JOIN users u ON u.id = s.user_id
		WHERE lower(u.email) = ? AND u.deleted_at IS NULL`, addr).Scan(&existing).Error
	if err != nil {
		return StaffInvitation{}, err
	}
	if existing.UserID != uuid.Nil {
		if UserPrincipal(existing.UserID) == caller {
			return StaffInvitation{}, ErrStaffSelf
		}
		if existing.Source == StaffFromConfig && existing.State == StaffActive {
			return StaffInvitation{}, ErrStaffManagedByConfig
		}
		if existing.State == StaffActive {
			return StaffInvitation{}, ErrStaffAlreadyMember
		}
	}

	// Remplacer une invitation ouverte, c'est aussi retirer ses rôles
	// proposés : il faut les droits sur leurs ressources.
	if err := s.checkOpenInvitations(ctx, caller, s.DB.WithContext(ctx).Where("email = ?", addr)); err != nil {
		return StaffInvitation{}, err
	}

	raw := make([]byte, staffInvitationTokenN)
	if _, err := rand.Read(raw); err != nil {
		return StaffInvitation{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	encoded, _ := json.Marshal(bindings)
	now := s.now()
	row := invitationRow{Email: addr, TokenHash: hashInvitationToken(token), Bindings: encoded, Note: note,
		InvitedBy: string(caller), CreatedAt: now, ExpiresAt: now.Add(StaffInvitationTTL)}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&invitationRow{}).Where("email = ? AND accepted_at IS NULL AND revoked_at IS NULL", addr).
			Updates(map[string]any{"revoked_at": now, "revoked_by": string(caller)}).Error; err != nil {
			return err
		}
		return tx.Create(&row).Error
	})
	if err != nil {
		return StaffInvitation{}, err
	}
	inv := row.view()
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.staff.invite", Actor: caller, Resource: Platform, Target: addr,
			Metadata: map[string]any{"invitation_id": inv.ID.String(), "bindings": bindings}})
		s.Hooks.InvitationCreated(ctx, inv, token, caller)
	}
	return inv, nil
}

// RevokeInvitation : retire une invitation en attente.
func (s *StaffService) RevokeInvitation(ctx context.Context, caller Principal, id uuid.UUID) error {
	// Il faut iam.staff.setIamPolicy sur la ressource de chaque rôle proposé.
	if err := s.checkOpenInvitations(ctx, caller, s.DB.WithContext(ctx).Where("id = ?", id)); err != nil {
		return err
	}
	res := s.DB.WithContext(ctx).Model(&invitationRow{}).
		Where("id = ? AND accepted_at IS NULL AND revoked_at IS NULL", id).
		Updates(map[string]any{"revoked_at": s.now(), "revoked_by": string(caller)})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return ErrInvitationNotFound
	}
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.staff.revokeInvitation", Actor: caller, Resource: Platform,
			Target: id.String()})
	}
	return nil
}

// checkOpenInvitations : qui retire ou remplace des invitations ouvertes
// détient iam.staff.setIamPolicy sur la ressource de chacun de leurs rôles.
func (s *StaffService) checkOpenInvitations(ctx context.Context, caller Principal, q *gorm.DB) error {
	var rows []invitationRow
	if err := q.Where("accepted_at IS NULL AND revoked_at IS NULL").Find(&rows).Error; err != nil {
		return err
	}
	for _, r := range rows {
		var bindings []StaffBinding
		if err := json.Unmarshal(r.Bindings, &bindings); err != nil {
			return err
		}
		if _, err := s.checkGrantable(ctx, caller, nil, bindings); err != nil {
			return err
		}
	}
	return nil
}

// Accept : la personne connectée accepte l'invitation reçue par e-mail. Le
// second facteur récent est vérifié par la route.
func (s *StaffService) Accept(ctx context.Context, userID uuid.UUID, token string) (StaffMember, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return StaffMember{}, ErrInvitationInvalid
	}
	var email string
	var verified bool
	if err := s.DB.WithContext(ctx).Raw(`SELECT lower(email), is_verified FROM users WHERE id = ? AND deleted_at IS NULL`, userID).
		Row().Scan(&email, &verified); err != nil {
		return StaffMember{}, ErrInvitationInvalid
	}
	now := s.now()
	var inv invitationRow
	var bindings []StaffBinding
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("token_hash = ? AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?", hashInvitationToken(token), now).
			First(&inv).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrInvitationInvalid
			}
			return err
		}
		if inv.Email != email {
			return ErrInvitationWrongUser
		}
		if !verified {
			return ErrInvitationUnverified
		}
		if err := json.Unmarshal(inv.Bindings, &bindings); err != nil {
			return err
		}
		// L'auteur doit toujours détenir ce qu'il a proposé.
		inviter := Principal(inv.InvitedBy)
		if inviter == UserPrincipal(userID) {
			return ErrStaffSelf
		}
		if _, err := s.checkGrantable(ctx, inviter, bindings, nil); err != nil {
			if errors.Is(err, ErrStaffEscalation) {
				return ErrInvitationStale
			}
			return err
		}
		var current staffRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", userID).First(&current).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			if err := tx.Create(&staffRow{UserID: userID, State: StaffActive, Source: StaffFromInvite, Clearances: pq.StringArray{},
				InvitedBy: inv.InvitedBy, JoinedAt: now, UpdatedAt: now}).Error; err != nil {
				return err
			}
		case err != nil:
			return err
		case current.Source == StaffFromConfig && current.State == StaffActive:
			return ErrStaffManagedByConfig
		case current.State == StaffActive:
			return ErrStaffAlreadyMember
		default:
			if err := tx.Model(&staffRow{}).Where("user_id = ?", userID).Updates(map[string]any{
				"state": StaffActive, "source": StaffFromInvite, "invited_by": inv.InvitedBy, "joined_at": now, "suspended_at": nil,
				"suspended_by": "", "suspend_reason": "", "updated_at": now,
				// Pays et habilitations : à attester de nouveau au retour.
				"location": "", "clearances": pq.StringArray{}}).Error; err != nil {
				return err
			}
		}
		for _, b := range bindings {
			if err := AddBinding(ctx, tx, Binding{Resource: b.Resource, Role: b.Role, Principal: UserPrincipal(userID)}, inv.InvitedBy); err != nil {
				return err
			}
		}
		return tx.Model(&invitationRow{}).Where("id = ?", inv.ID).
			Updates(map[string]any{"accepted_at": now, "accepted_by": userID}).Error
	})
	if err != nil {
		return StaffMember{}, err
	}
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.staff.accept", Actor: UserPrincipal(userID), Resource: Platform,
			Target: email, Metadata: map[string]any{"invitation_id": inv.ID.String(), "bindings": bindings,
				"invited_by": inv.InvitedBy}})
	}
	return s.Get(ctx, userID)
}

// ── Rôles et suspension ──────────────────────────────────────────────────

// SetBindings : remplace les rôles donnés depuis le back-office à une
// personne active. Les liaisons de la configuration ne sont pas touchées.
func (s *StaffService) SetBindings(ctx context.Context, caller Principal, userID uuid.UUID, bindings []StaffBinding) (StaffMember, error) {
	target := UserPrincipal(userID)
	if target == caller {
		return StaffMember{}, ErrStaffSelf
	}
	var added, removed []StaffBinding
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lockStaff(tx, userID)
		if err != nil {
			return err
		}
		if row.State != StaffActive {
			return ErrStaffSuspended
		}
		current, err := operatorBindingsOf(ctx, tx, target)
		if err != nil {
			return err
		}
		have := map[StaffBinding]bool{}
		for _, b := range current {
			if b.Role == RolePlatformOwner {
				return ErrStaffManagedByConfig
			}
			if b.CreatedBy != ConfigActor {
				have[StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)}] = true
			}
		}
		want := map[StaffBinding]bool{}
		for _, b := range bindings {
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
		sortBindings(added)
		sortBindings(removed)
		if _, err := s.checkGrantable(ctx, caller, added, removed); err != nil {
			return err
		}
		for _, b := range removed {
			if _, err := RemoveRole(ctx, tx, b.Resource, b.Role, target, string(caller)); err != nil {
				return err
			}
		}
		for _, b := range added {
			if err := AddBinding(ctx, tx, Binding{Resource: b.Resource, Role: b.Role, Principal: target}, string(caller)); err != nil {
				return err
			}
		}
		return tx.Model(&staffRow{}).Where("user_id = ?", userID).Update("updated_at", s.now()).Error
	})
	if err != nil {
		return StaffMember{}, err
	}
	if s.Hooks != nil && (len(added) > 0 || len(removed) > 0) {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.staff.setIamPolicy", Actor: caller, Resource: Platform,
			Target: userID.String(), Metadata: map[string]any{"added": added, "removed": removed}})
	}
	return s.Get(ctx, userID)
}

// Suspend : retire aussitôt tous les accès de l'exploitant de la personne,
// puis clôt ses accès d'assistance et révoque ses sessions (hooks). Son
// compte Bisorun et ses organisations ne sont pas touchés.
func (s *StaffService) Suspend(ctx context.Context, caller Principal, userID uuid.UUID, reason string) (StaffMember, error) {
	target := UserPrincipal(userID)
	if target == caller {
		return StaffMember{}, ErrStaffSelf
	}
	reason = strings.TrimSpace(reason)
	if n := utf8.RuneCountInString(reason); n < staffReasonMin || n > staffReasonMax {
		return StaffMember{}, ErrStaffReason
	}
	var removed []StaffBinding
	var teams []uuid.UUID
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := lockStaff(tx, userID)
		if err != nil {
			return err
		}
		if row.Source == StaffFromConfig {
			return ErrStaffManagedByConfig
		}
		if row.State != StaffActive {
			return ErrStaffSuspended
		}
		current, err := operatorBindingsOf(ctx, tx, target)
		if err != nil {
			return err
		}
		for _, b := range current {
			if b.Role == RolePlatformOwner || b.CreatedBy == ConfigActor {
				return ErrStaffManagedByConfig
			}
			removed = append(removed, StaffBinding{Role: b.Role, Resource: ResourceName(b.ResourceName)})
		}
		for _, b := range removed {
			if _, err := RemoveRole(ctx, tx, b.Resource, b.Role, target, string(caller)); err != nil {
				return err
			}
		}
		// Équipes : la personne en sort (leurs rôles ne lui viennent plus).
		if teams, err = leaveAllTeams(tx, userID); err != nil {
			return err
		}
		now := s.now()
		// Élévations en cours : closes avec l'accès (ADR 0021 §7.1).
		if err := endAllElevations(tx, userID, caller, now); err != nil {
			return err
		}
		return tx.Model(&staffRow{}).Where("user_id = ?", userID).Updates(map[string]any{
			"state": StaffSuspended, "suspended_at": now, "suspended_by": string(caller), "suspend_reason": reason,
			"updated_at": now}).Error
	})
	if err != nil {
		return StaffMember{}, err
	}
	notifyChanged(target)
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.staff.suspend", Actor: caller, Resource: Platform,
			Target: userID.String(), Metadata: map[string]any{"reason": reason, "removed": removed, "teams": teams}})
		if err := s.Hooks.StaffSuspended(ctx, userID, caller); err != nil {
			// Les accès sont déjà retirés ; la suite (sessions, assistance) est
			// rejouable : on la signale sans annuler la suspension.
			return StaffMember{}, fmt.Errorf("iam: staff suspended, follow-up failed: %w", err)
		}
	}
	return s.Get(ctx, userID)
}

// ── Attributs ────────────────────────────────────────────────────────────

var (
	ErrStaffLocation   = errors.New("the country of residence is a two-letter ISO code (for example SN), or empty")
	ErrStaffClearances = errors.New("at most 20 clearances, each 1 to 64 characters: lowercase letters, digits, '.', '_' or '-'")
)

var (
	locationRe  = regexp.MustCompile(`^[A-Z]{2}$`)
	clearanceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
)

const staffMaxClearances = 20

// NormalizeLocation : code pays en majuscules ("" accepté).
func NormalizeLocation(raw string) (string, error) {
	loc := strings.ToUpper(strings.TrimSpace(raw))
	if loc != "" && !locationRe.MatchString(loc) {
		return "", ErrStaffLocation
	}
	return loc, nil
}

func normalizeClearances(raw []string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, c := range raw {
		c = strings.ToLower(strings.TrimSpace(c))
		if !clearanceRe.MatchString(c) {
			return nil, ErrStaffClearances
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	if len(out) > staffMaxClearances {
		return nil, ErrStaffClearances
	}
	sort.Strings(out)
	return out, nil
}

// SetAttributes : pays de résidence et habilitations d'une personne active
// (jamais les siens). Le journal garde l'avant et l'après.
func (s *StaffService) SetAttributes(ctx context.Context, caller Principal, userID uuid.UUID, location string, clearances []string) (StaffMember, error) {
	if UserPrincipal(userID) == caller {
		return StaffMember{}, ErrStaffSelf
	}
	loc, err := NormalizeLocation(location)
	if err != nil {
		return StaffMember{}, err
	}
	cl, err := normalizeClearances(clearances)
	if err != nil {
		return StaffMember{}, err
	}
	var before staffRow
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		if before, err = lockStaff(tx, userID); err != nil {
			return err
		}
		if before.State != StaffActive {
			return ErrStaffSuspended
		}
		return tx.Model(&staffRow{}).Where("user_id = ?", userID).Updates(map[string]any{
			"location": loc, "clearances": pq.StringArray(cl), "updated_at": s.now()}).Error
	})
	if err != nil {
		return StaffMember{}, err
	}
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.staff.setAttributes", Actor: caller, Resource: Platform, Target: userID.String(),
			Metadata: map[string]any{"location_before": before.Location, "location": loc,
				"clearances_before": []string(before.Clearances), "clearances": cl}})
	}
	return s.Get(ctx, userID)
}

// StaffLocation : pays de résidence d'une personne active ("" sinon).
func StaffLocation(ctx context.Context, db *gorm.DB, userID uuid.UUID) (string, error) {
	var loc string
	err := db.WithContext(ctx).Raw(`SELECT location FROM platform_staff WHERE user_id = ? AND state = ?`, userID, StaffActive).
		Row().Scan(&loc)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return loc, err
}

// ── Règles ───────────────────────────────────────────────────────────────

// checkGrantable : chaque liaison ajoutée est valide et attribuable ; qui
// agit détient iam.staff.setIamPolicy sur la ressource de chaque liaison
// ajoutée ou retirée. Rend les liaisons ajoutées, dédoublonnées et triées.
func (s *StaffService) checkGrantable(ctx context.Context, caller Principal, added, removed []StaffBinding) ([]StaffBinding, error) {
	seen := map[StaffBinding]bool{}
	var out []StaffBinding
	for _, b := range added {
		b.Role = strings.TrimSpace(b.Role)
		b.Resource = ResourceName(strings.TrimSpace(string(b.Resource)))
		if err := b.Resource.Validate(); err != nil || !b.Resource.IsOperator() {
			return nil, fmt.Errorf("%w: invalid resource %q", ErrInvalidBinding, b.Resource)
		}
		if IsOperatorCustomRoleName(b.Role) {
			if ok, err := operatorCustomRoleExists(ctx, s.DB, b.Role); err != nil {
				return nil, err
			} else if !ok {
				return nil, ErrStaffRoleNotGrantable
			}
		} else if !StaffAssignable(b.Role) {
			return nil, ErrStaffRoleNotGrantable
		}
		if err := ValidateBinding(Binding{Resource: b.Resource, Role: b.Role, Principal: caller}); err != nil {
			return nil, err
		}
		if !seen[b] {
			seen[b] = true
			out = append(out, b)
		}
	}
	if len(out) > staffMaxBindings {
		return nil, ErrStaffTooManyBindings
	}
	resources := map[ResourceName]bool{}
	for _, b := range out {
		resources[b.Resource] = true
	}
	for _, b := range removed {
		resources[b.Resource] = true
	}
	for r := range resources {
		d, err := s.Engine.Check(ctx, caller, IAMStaffSetIamPolicy, r)
		if err != nil {
			return nil, err
		}
		if !d.Allowed {
			return nil, ErrStaffEscalation
		}
	}
	sortBindings(out)
	return out, nil
}

func lockStaff(tx *gorm.DB, userID uuid.UUID) (staffRow, error) {
	var row staffRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return row, ErrStaffNotFound
	}
	return row, err
}

func sortBindings(list []StaffBinding) {
	sort.Slice(list, func(i, j int) bool {
		if list[i].Resource != list[j].Resource {
			return list[i].Resource < list[j].Resource
		}
		return list[i].Role < list[j].Role
	})
}

func normalizeStaffEmail(raw string) (string, error) {
	addr, err := mail.ParseAddress(strings.TrimSpace(raw))
	if err != nil || addr.Name != "" || addr.Address != strings.TrimSpace(raw) || len(addr.Address) > 254 {
		return "", ErrStaffInvalidEmail
	}
	return strings.ToLower(addr.Address), nil
}

func hashInvitationToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
