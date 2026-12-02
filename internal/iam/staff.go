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
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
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
	members := make([]StaffMember, 0, len(rows))
	for _, r := range rows {
		m, err := s.member(ctx, s.DB, r)
		if err != nil {
			return nil, nil, err
		}
		members = append(members, m)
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
		SuspendedAt: r.SuspendedAt, SuspendedBy: r.SuspendedBy, SuspendReason: r.SuspendReason, Bindings: []StaffBindingView{}}
	if err := db.WithContext(ctx).Raw(`SELECT email, full_name FROM users WHERE id = ?`, r.UserID).
		Row().Scan(&m.Email, &m.FullName); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return m, err
	}
	rows, err := operatorBindingsOf(ctx, db, UserPrincipal(r.UserID))
	if err != nil {
		return m, err
	}
	for _, b := range rows {
		m.Bindings = append(m.Bindings, bindingView(b))
		if b.Role == RolePlatformOwner && ResourceName(b.ResourceName) == Platform {
			m.Owner = true
		}
	}
	if m.Teams, err = teamsOf(ctx, db, r.UserID); err != nil {
		return m, err
	}
	return m, nil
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
			if err := tx.Create(&staffRow{UserID: userID, State: StaffActive, Source: StaffFromInvite,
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
				"suspended_by": "", "suspend_reason": "", "updated_at": now}).Error; err != nil {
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
		if !StaffAssignable(b.Role) {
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
