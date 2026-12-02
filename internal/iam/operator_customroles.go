package iam

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Rôles sur mesure de l'exploitant (ADR 0021 §6, lot 8) : platform/roles/{id}.
// Ils vivent dans iam_custom_roles comme ceux des clients (parent
// « platform »), et le moteur les résout de la même façon. Règles propres :
//   - uniquement des permissions de l'exploitant ;
//   - jamais iam.staff.*, iam.operatorRoles.*, iam.approvals.approve ni
//     iam.accessReviews.manage : un rôle sur mesure ne gère pas les accès ;
//   - une permission à élévation y entre comme éligible : le middleware
//     exige l'élévation comme pour un rôle prédéfini ;
//   - qui crée ou modifie détient chaque permission ajoutée sur platform ;
//   - créer, modifier et supprimer passent par la validation à deux (garde
//     des permissions iam.operatorRoles.*) ; le journal garde l'avant et
//     l'après ; une modification vaut pour tous les titulaires.

// OperatorCustomRolePrefix : préfixe des rôles sur mesure de l'exploitant.
const OperatorCustomRolePrefix = string(Platform) + CustomRoleSegment

var (
	ErrOperatorRoleNotFound    = errors.New("custom team role not found")
	ErrOperatorRoleIDTaken     = errors.New("a custom team role with this identifier already exists")
	ErrInvalidOperatorRoleID   = errors.New("role identifier must be 3-63 chars: lowercase letters, digits and hyphens, starting with a letter")
	ErrOperatorRolePermissions = errors.New("a custom team role only holds operator permissions, never those that manage access (iam.staff.*, iam.operatorRoles.*, iam.approvals.approve, iam.accessReviews.manage)")
)

// IsOperatorCustomRoleName : forme "platform/roles/{id}".
func IsOperatorCustomRoleName(name string) bool {
	id, ok := strings.CutPrefix(name, OperatorCustomRolePrefix)
	return ok && groupIDRe.MatchString(id) && !strings.Contains(id, "--")
}

// OperatorCustomRoleAllowed : la permission peut entrer dans un rôle sur
// mesure de l'exploitant.
func OperatorCustomRoleAllowed(p Permission) bool {
	info, ok := Info(p)
	if !ok || !info.PlatformOnly || p == ClustersReport {
		return false
	}
	s := string(p)
	switch {
	case strings.HasPrefix(s, "iam.staff."), strings.HasPrefix(s, "iam.operatorRoles."),
		p == IAMApprovalsApprove, p == IAMAccessReviewsManage:
		return false
	}
	return true
}

// OperatorCustomRole : vue d'un rôle sur mesure, avec ses titulaires.
type OperatorCustomRole struct {
	Name        string    `json:"name"`
	RoleID      string    `json:"role_id"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions"`
	Etag        string    `json:"etag"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	// Holders : liaisons qui portent ce rôle (personnes et équipes).
	Holders int `json:"holders"`
}

func (r customRoleRow) operatorView() OperatorCustomRole {
	return OperatorCustomRole{Name: r.Name, RoleID: r.RoleID, Title: r.Title, Description: r.Description,
		Permissions: append([]string{}, r.Permissions...), Etag: r.Etag, CreatedBy: r.CreatedBy,
		CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// CustomOperatorRoleService : rôles sur mesure de l'exploitant.
type CustomOperatorRoleService struct {
	DB     *gorm.DB
	Engine *Engine
	Hooks  StaffHooks
	Now    func() time.Time
}

func (s *CustomOperatorRoleService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func validateOperatorPermissions(raw []string) ([]string, error) {
	if len(raw) == 0 || len(raw) > MaxCustomRolePermissions {
		return nil, ErrCustomRolePermissionCount
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, p := range raw {
		p = strings.TrimSpace(p)
		if !OperatorCustomRoleAllowed(Permission(p)) {
			return nil, fmt.Errorf("%w: %q", ErrOperatorRolePermissions, p)
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out, nil
}

// requireHeld : caller détient chacune de perms sur platform.
// requireHeld : qui ajoute des permissions les détient sur platform et sur
// chaque ressource où le rôle est déjà donné. Un cloud privé n'hérite pas de
// platform (§2) : sans cela, modifier un rôle donné dans un cloud privé y
// ouvrirait des droits que son auteur n'a pas.
func (s *CustomOperatorRoleService) requireHeld(ctx context.Context, caller Principal, perms []string, boundOn ...ResourceName) error {
	if len(perms) == 0 {
		return nil
	}
	list := make([]Permission, len(perms))
	for i, p := range perms {
		list[i] = Permission(p)
	}
	resources := append([]ResourceName{Platform}, boundOn...)
	seen := map[ResourceName]bool{}
	for _, r := range resources {
		if seen[r] {
			continue
		}
		seen[r] = true
		granted, err := s.Engine.TestPermissions(ctx, caller, r, list)
		if err != nil {
			return err
		}
		if len(granted) != len(list) {
			return ErrCustomRoleEscalation
		}
	}
	return nil
}

func cleanRoleText(in CustomRoleInput) (string, string, error) {
	title := strings.TrimSpace(in.Title)
	if title == "" || len([]rune(title)) > maxRoleTitleLen {
		return "", "", ErrCustomRoleTitleRequired
	}
	desc := strings.TrimSpace(in.Description)
	if len([]rune(desc)) > teamDescriptionMax {
		return "", "", ErrTeamDescription
	}
	return title, desc, nil
}

func (s *CustomOperatorRoleService) record(ctx context.Context, action string, caller Principal, name string, meta map[string]any) {
	if s.Hooks == nil {
		return
	}
	meta["role"] = name
	s.Hooks.Record(ctx, StaffEvent{Action: action, Actor: caller, Resource: Platform, Target: name, Metadata: meta})
}

// List : rôles sur mesure, avec le nombre de liaisons qui les portent.
func (s *CustomOperatorRoleService) List(ctx context.Context) ([]OperatorCustomRole, error) {
	var rows []customRoleRow
	if err := s.DB.WithContext(ctx).Where("parent_resource = ?", string(Platform)).Order("role_id").Find(&rows).Error; err != nil {
		return nil, err
	}
	var counts []struct {
		Role string
		N    int
	}
	if err := s.DB.WithContext(ctx).Raw(`SELECT role, count(*) AS n FROM iam_bindings WHERE role LIKE 'platform/roles/%' GROUP BY role`).
		Scan(&counts).Error; err != nil {
		return nil, err
	}
	n := map[string]int{}
	for _, c := range counts {
		n[c.Role] = c.N
	}
	out := make([]OperatorCustomRole, 0, len(rows))
	for _, r := range rows {
		v := r.operatorView()
		v.Holders = n[r.Name]
		out = append(out, v)
	}
	return out, nil
}

// Create : nouveau rôle (la validation à deux est faite par le middleware).
func (s *CustomOperatorRoleService) Create(ctx context.Context, caller Principal, roleID string, in CustomRoleInput) (OperatorCustomRole, error) {
	roleID = strings.TrimSpace(roleID)
	name := OperatorCustomRolePrefix + roleID
	if !IsOperatorCustomRoleName(name) {
		return OperatorCustomRole{}, ErrInvalidOperatorRoleID
	}
	if _, predefined := LookupRole(name); predefined {
		return OperatorCustomRole{}, ErrOperatorRoleIDTaken
	}
	title, desc, err := cleanRoleText(in)
	if err != nil {
		return OperatorCustomRole{}, err
	}
	perms, err := validateOperatorPermissions(in.Permissions)
	if err != nil {
		return OperatorCustomRole{}, err
	}
	if err := s.requireHeld(ctx, caller, perms); err != nil {
		return OperatorCustomRole{}, err
	}
	etag, err := newEtag()
	if err != nil {
		return OperatorCustomRole{}, err
	}
	now := s.now()
	row := customRoleRow{Name: name, ParentResource: string(Platform), RoleID: roleID, Title: title, Description: desc,
		Permissions: pq.StringArray(perms), Etag: etag, CreatedBy: string(caller), CreatedAt: now, UpdatedAt: now}
	if err := s.DB.WithContext(ctx).Create(&row).Error; err != nil {
		if isUniqueViolation(err) {
			return OperatorCustomRole{}, ErrOperatorRoleIDTaken
		}
		return OperatorCustomRole{}, err
	}
	s.record(ctx, "iam.operatorRoles.create", caller, name, map[string]any{"title": title, "after": perms})
	return row.operatorView(), nil
}

// Update : titre, description et permissions (etag obligatoire). Vaut
// aussitôt pour tous les titulaires.
func (s *CustomOperatorRoleService) Update(ctx context.Context, caller Principal, roleID, etag string, in CustomRoleInput) (OperatorCustomRole, error) {
	name := OperatorCustomRolePrefix + strings.TrimSpace(roleID)
	title, desc, err := cleanRoleText(in)
	if err != nil {
		return OperatorCustomRole{}, err
	}
	perms, err := validateOperatorPermissions(in.Permissions)
	if err != nil {
		return OperatorCustomRole{}, err
	}
	var before []string
	var out customRoleRow
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row customRoleRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("name = ? AND parent_resource = ?", name, string(Platform)).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOperatorRoleNotFound
		}
		if err != nil {
			return err
		}
		if etag == "" || etag != row.Etag {
			return ErrRoleEtagMismatch
		}
		before = append([]string{}, row.Permissions...)
		had := map[string]bool{}
		for _, p := range row.Permissions {
			had[p] = true
		}
		var added []string
		for _, p := range perms {
			if !had[p] {
				added = append(added, p)
			}
		}
		var bound []string
		if len(added) > 0 {
			if err := tx.Model(&bindingRow{}).Where("role = ?", name).Distinct().Pluck("resource_name", &bound).Error; err != nil {
				return err
			}
		}
		boundOn := make([]ResourceName, len(bound))
		for i, r := range bound {
			boundOn[i] = ResourceName(r)
		}
		if err := s.requireHeld(ctx, caller, added, boundOn...); err != nil {
			return err
		}
		next, err := newEtag()
		if err != nil {
			return err
		}
		row.Title, row.Description, row.Permissions, row.Etag, row.UpdatedAt = title, desc, pq.StringArray(perms), next, s.now()
		out = row
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		if len(added) == 0 {
			return nil
		}
		// Le rôle donne plus qu'au moment de la dernière revue : chaque accès
		// qui le porte est à revoir sous 14 jours (rappel au prochain passage).
		due := s.now().Add(-(AccessReviewPeriod - AccessReviewNotice))
		return tx.Exec(`INSERT INTO platform_access_reviews (binding_id, period_start)
			SELECT id, LEAST(created_at, ?) FROM iam_bindings WHERE role = ?
			ON CONFLICT (binding_id) DO UPDATE SET period_start = LEAST(platform_access_reviews.period_start, EXCLUDED.period_start),
				confirmed_by = '', confirmed_at = NULL, note = '', reminded_at = NULL, lapsed_at = NULL`, due, name).Error
	})
	if err != nil {
		return OperatorCustomRole{}, err
	}
	notifyChanged(AllUsers)
	s.record(ctx, "iam.operatorRoles.update", caller, name, map[string]any{"title": title, "before": before, "after": perms})
	return out.operatorView(), nil
}

// Delete : retire le rôle et toutes ses liaisons (personnes et équipes).
func (s *CustomOperatorRoleService) Delete(ctx context.Context, caller Principal, roleID string) error {
	name := OperatorCustomRolePrefix + strings.TrimSpace(roleID)
	var before []string
	var holders []string
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row customRoleRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("name = ? AND parent_resource = ?", name, string(Platform)).
			First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrOperatorRoleNotFound
		}
		if err != nil {
			return err
		}
		before = append([]string{}, row.Permissions...)
		var resources []string
		if err := tx.Model(&bindingRow{}).Where("role = ?", name).Distinct().Pluck("resource_name", &resources).Error; err != nil {
			return err
		}
		if err := tx.Model(&bindingRow{}).Where("role = ?", name).Pluck("principal", &holders).Error; err != nil {
			return err
		}
		if err := tx.Where("role = ?", name).Delete(&bindingRow{}).Error; err != nil {
			return err
		}
		for _, r := range resources {
			if err := touchPolicy(ctx, tx, ResourceName(r), string(caller)); err != nil {
				return err
			}
		}
		return tx.Where("name = ?", name).Delete(&customRoleRow{}).Error
	})
	if err != nil {
		return err
	}
	notifyChanged(AllUsers)
	s.record(ctx, "iam.operatorRoles.delete", caller, name, map[string]any{"before": before, "holders": holders})
	return nil
}

// operatorCustomRoleExists : le rôle sur mesure existe.
func operatorCustomRoleExists(ctx context.Context, db *gorm.DB, name string) (bool, error) {
	var n int64
	err := db.WithContext(ctx).Model(&customRoleRow{}).Where("name = ? AND parent_resource = ?", name, string(Platform)).Count(&n).Error
	return n > 0, err
}

// RoleNeedsApproval : le rôle porte un geste à validation à deux ; le donner
// est alors lui-même soumis à validation (ADR 0021 §5).
func RoleNeedsApproval(ctx context.Context, db *gorm.DB, name string) (bool, error) {
	r, ok, err := resolveRole(ctx, db, name)
	if err != nil || !ok {
		return false, err
	}
	for _, p := range r.Permissions {
		info, known := Info(p)
		if known && (info.Guard == GuardApproval || info.Guard == GuardApprovalAbove || info.Guard == GuardApprovalIf) {
			return true, nil
		}
	}
	return false, nil
}

// GrantNeedsApproval : parmi les liaisons voulues, l'une absente des liaisons
// actuelles de principal (ou vide pour une invitation) donne un rôle à
// validation à deux. Retirer un rôle ne l'exige jamais. Les liaisons sont
// normalisées comme le fait le service (checkGrantable) ; un rôle inconnu
// exige la validation (échec fermé).
func GrantNeedsApproval(ctx context.Context, db *gorm.DB, principal Principal, wanted []StaffBinding) (bool, error) {
	current := map[StaffBinding]bool{}
	if principal != "" {
		var rows []bindingRow
		if err := db.WithContext(ctx).Where("principal = ?", string(principal)).Find(&rows).Error; err != nil {
			return false, err
		}
		for _, r := range rows {
			current[StaffBinding{Role: r.Role, Resource: ResourceName(r.ResourceName)}] = true
		}
	}
	seen := map[string]bool{}
	for _, b := range wanted {
		b.Role = strings.TrimSpace(b.Role)
		b.Resource = ResourceName(strings.TrimSpace(string(b.Resource)))
		if current[b] || seen[b.Role] {
			continue
		}
		seen[b.Role] = true
		if _, ok, err := resolveRole(ctx, db, b.Role); err != nil {
			return false, err
		} else if !ok {
			return true, nil
		}
		need, err := RoleNeedsApproval(ctx, db, b.Role)
		if err != nil || need {
			return need, err
		}
	}
	return false, nil
}

// LocationChangeNeedsApproval : changer le pays de résidence d'une personne
// exige la validation à deux (il ouvre ou ferme l'accès aux organisations
// qui limitent les pays de l'équipe). Les habilitations seules, non.
func LocationChangeNeedsApproval(ctx context.Context, db *gorm.DB, userID uuid.UUID, raw string) (bool, error) {
	loc, err := NormalizeLocation(raw)
	if err != nil {
		return false, nil // refusé par le service, rien ne s'exécute
	}
	var current string
	err = db.WithContext(ctx).Raw(`SELECT location FROM platform_staff WHERE user_id = ?`, userID).Row().Scan(&current)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil // personne inconnue : refusé par le service
	}
	if err != nil {
		return false, err
	}
	return loc != current, nil
}

// TeamMembersNeedApproval : un membre ajouté reçoit les rôles de l'équipe ;
// la validation est exigée si l'un d'eux la porte.
func TeamMembersNeedApproval(ctx context.Context, db *gorm.DB, team uuid.UUID, members []uuid.UUID) (bool, error) {
	var current []uuid.UUID
	if err := db.WithContext(ctx).Model(&teamMemberRow{}).Where("team_id = ?", team).Pluck("user_id", &current).Error; err != nil {
		return false, err
	}
	added := false
	for _, m := range members {
		if !slices.Contains(current, m) {
			added = true
			break
		}
	}
	if !added {
		return false, nil
	}
	var roles []string
	if err := db.WithContext(ctx).Model(&bindingRow{}).Where("principal = ?", string(GroupPrincipal(team))).
		Distinct().Pluck("role", &roles).Error; err != nil {
		return false, err
	}
	for _, r := range roles {
		need, err := RoleNeedsApproval(ctx, db, r)
		if err != nil || need {
			return need, err
		}
	}
	return false, nil
}
