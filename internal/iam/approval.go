package iam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Validation à deux de l'équipe (ADR 0021 §7.2, lot 6).
//
// Un geste « 2 » (GuardApproval, ou GuardApprovalAbove au-delà d'un seuil)
// d'une personne ne s'exécute pas : il crée une demande, qui fige le geste
// par son empreinte (méthode, adresse, corps canonique). Une autre personne,
// qui détient iam.approvals.approve sur platform ET le geste lui-même sur la
// même ressource, l'approuve avec un second facteur récent. La personne
// refait ensuite le geste à l'identique : il passe, une seule fois, avec
// tous les contrôles habituels (si l'état a changé, il échoue proprement).
//
// Le corps n'est jamais gardé : il peut porter un secret (kubeconfig). La
// demande garde un résumé où les champs secrets sont masqués.

// Durées de validité d'une demande (et de son approbation).
const (
	ApprovalTTL           = 24 * time.Hour
	BreakglassApprovalTTL = 15 * time.Minute
	approvalReasonMin     = 10
	approvalReasonMax     = 500
	approvalNoteMax       = 500
	approvalListMax       = 100
)

// États d'une demande.
const (
	ApprovalPending   = "pending"
	ApprovalApproved  = "approved"
	ApprovalRejected  = "rejected"
	ApprovalCancelled = "cancelled"
	ApprovalExpired   = "expired"
	ApprovalExecuting = "executing"
	ApprovalExecuted  = "executed"
	ApprovalFailed    = "failed"
)

var (
	ErrApprovalReason     = errors.New("give a reason of 10 to 500 characters for the approval request")
	ErrApprovalNote       = errors.New("the note is limited to 500 characters")
	ErrApprovalNotFound   = errors.New("approval request not found")
	ErrApprovalClosed     = errors.New("this request is no longer open")
	ErrApprovalSelf       = errors.New("you cannot approve your own request: another person of the team must")
	ErrApprovalNotAllowed = errors.New("to decide, you need iam.approvals.approve and the requested action itself on the same resource")
	ErrApprovalNoApprover = errors.New("nobody else in the team can approve this action: give the approver role to a second person first")
	ErrApprovalInProgress = errors.New("this action is already being executed")
)

// NeedsApproval : la permission est un geste à validation à deux (toujours,
// ou au-delà d'un seuil).
func NeedsApproval(p Permission) (always, aboveThreshold bool) {
	info, ok := Info(p)
	if !ok {
		return false, false
	}
	return info.Guard == GuardApproval, info.Guard == GuardApprovalAbove
}

// NeedsApprovalIf : la validation à deux dépend de ce que le geste donne
// (GuardApprovalIf : inviter, donner un rôle, changer une équipe).
func NeedsApprovalIf(p Permission) bool {
	info, ok := Info(p)
	return ok && info.Guard == GuardApprovalIf
}

// Approval : une demande de validation.
type Approval struct {
	ID           uuid.UUID      `json:"id"`
	RequesterID  uuid.UUID      `json:"requester_id"`
	Requester    string         `json:"requester"`
	Permission   Permission     `json:"permission"`
	Title        string         `json:"title"`
	Resource     ResourceName   `json:"resource"`
	Method       string         `json:"method"`
	Path         string         `json:"path"`
	Target       string         `json:"target,omitempty"`
	Summary      map[string]any `json:"summary"`
	Replayable   bool           `json:"replayable"`
	Amount       *int64         `json:"amount,omitempty"`
	Currency     string         `json:"currency,omitempty"`
	Reason       string         `json:"reason"`
	State        string         `json:"state"`
	CreatedAt    time.Time      `json:"created_at"`
	ExpiresAt    time.Time      `json:"expires_at"`
	DecidedByID  *uuid.UUID     `json:"decided_by_id,omitempty"`
	DecidedBy    string         `json:"decided_by,omitempty"`
	DecidedAt    *time.Time     `json:"decided_at,omitempty"`
	DecisionNote string         `json:"decision_note,omitempty"`
	ExecutedAt   *time.Time     `json:"executed_at,omitempty"`
	ResultStatus *int           `json:"result_status,omitempty"`
	// CanDecide : la personne qui lit peut approuver ou refuser.
	CanDecide bool `json:"can_decide"`
}

type approvalRow struct {
	ID           uuid.UUID `gorm:"type:uuid;primaryKey;default:gen_random_uuid()"`
	RequesterID  uuid.UUID `gorm:"type:uuid"`
	Permission   string
	Resource     string
	Method       string
	Path         string
	Target       string
	Fingerprint  string
	Summary      []byte `gorm:"type:jsonb"`
	Replayable   bool
	Amount       *int64
	Currency     string
	Reason       string
	State        string
	CreatedAt    time.Time
	ExpiresAt    time.Time
	DecidedBy    *uuid.UUID `gorm:"type:uuid"`
	DecidedAt    *time.Time
	DecisionNote string
	ExecutedAt   *time.Time
	ResultStatus *int
}

func (approvalRow) TableName() string { return "platform_approvals" }

// ApprovalExecutingTimeout : au-delà, une exécution sans fin connue est close en échec.
const ApprovalExecutingTimeout = 10 * time.Minute

// benefits : la personne est visée par le geste (rôles ou pays qui lui sont
// donnés, ajout dans une équipe) : elle ne l'approuve pas elle-même.
func (r approvalRow) benefits(user uuid.UUID) bool {
	if r.Target == UserPrincipal(user).String() {
		return true
	}
	var sum struct {
		Members []string `json:"members"`
	}
	if json.Unmarshal(r.Summary, &sum) != nil {
		return false
	}
	return slices.Contains(sum.Members, user.String())
}

func (r approvalRow) view() Approval {
	a := Approval{ID: r.ID, RequesterID: r.RequesterID, Permission: Permission(r.Permission),
		Title: PermissionTitle(Permission(r.Permission)), Resource: ResourceName(r.Resource), Method: r.Method,
		Path: r.Path, Target: r.Target, Summary: map[string]any{}, Replayable: r.Replayable, Amount: r.Amount,
		Currency: r.Currency, Reason: r.Reason, State: r.State, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt,
		DecidedByID: r.DecidedBy, DecidedAt: r.DecidedAt, DecisionNote: r.DecisionNote, ExecutedAt: r.ExecutedAt,
		ResultStatus: r.ResultStatus}
	_ = json.Unmarshal(r.Summary, &a.Summary)
	return a
}

// ── Empreinte et résumé ─────────────────────────────────────────────────

// secretField : nom de champ dont la valeur n'est jamais gardée.
func secretField(name string) bool {
	n := strings.ToLower(name)
	for _, s := range []string{"kubeconfig", "secret", "token", "password", "passwd", "private", "credential"} {
		if strings.Contains(n, s) {
			return true
		}
	}
	return n == "key" || strings.HasSuffix(n, "_key") || strings.HasSuffix(n, "apikey")
}

const redacted = "[masqué]"

func redact(v any) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		masked := false
		for k, val := range t {
			if secretField(k) {
				out[k] = redacted
				masked = true
				continue
			}
			r, m := redact(val)
			out[k] = r
			masked = masked || m
		}
		return out, masked
	case []any:
		out := make([]any, len(t))
		masked := false
		for i, val := range t {
			r, m := redact(val)
			out[i] = r
			masked = masked || m
		}
		return out, masked
	}
	return v, false
}

// GestureFingerprint : empreinte du geste (méthode, adresse, corps JSON
// canonique : l'ordre des champs ne compte pas), résumé sans secret, et si
// la console peut le rejouer telle quelle (rien de masqué).
func GestureFingerprint(method, path string, body []byte) (fingerprint string, summary map[string]any, replayable bool) {
	canonical := bytes.TrimSpace(body)
	summary = map[string]any{}
	replayable = true
	if len(canonical) > 0 {
		dec := json.NewDecoder(bytes.NewReader(canonical))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err == nil {
			// Clés qui ne diffèrent que par la casse : encoding/json garde la
			// dernière, l'ordre compte donc ; l'empreinte porte alors sur les
			// octets tels quels (deux ordres différents = deux gestes).
			if b, err := json.Marshal(v); err == nil && !ambiguousKeys(canonical) {
				canonical = b
			}
			r, masked := redact(v)
			if m, ok := r.(map[string]any); ok {
				summary = m
			} else {
				summary = map[string]any{"body": r}
			}
			replayable = !masked
		} else {
			summary = map[string]any{"body": "[corps non JSON]", "bytes": len(body)}
			replayable = false
		}
	}
	h := sha256.New()
	h.Write([]byte(strings.ToUpper(method)))
	h.Write([]byte{'\n'})
	h.Write([]byte(path))
	h.Write([]byte{'\n'})
	h.Write(canonical)
	return hex.EncodeToString(h.Sum(nil)), summary, replayable
}

// ── Service ─────────────────────────────────────────────────────────────

// ApprovalHooks : trace, e-mails (câblés par le routeur).
type ApprovalHooks interface {
	Record(ctx context.Context, e StaffEvent)
	ApprovalRequested(ctx context.Context, a Approval, approvers []uuid.UUID)
	ApprovalDecided(ctx context.Context, a Approval)
}

// ApprovalService : demandes de validation à deux.
type ApprovalService struct {
	DB     *gorm.DB
	Engine *Engine
	Hooks  ApprovalHooks
	Now    func() time.Time
	// AllowSoloBreakglass : un accès de secours sans autre approbateur
	// possible passe, marqué « sans validation » (faux par défaut).
	AllowSoloBreakglass bool
}

func (s *ApprovalService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Gesture : geste « 2 » demandé par une personne.
type Gesture struct {
	Requester  uuid.UUID
	Permission Permission
	Resource   ResourceName
	Method     string
	Path       string
	Target     string
	Body       []byte
	Amount     *int64
	Currency   string
}

// GateOutcome : ce que le middleware fait du geste.
type GateOutcome int

const (
	// GateExecute : approuvé ; la demande passe en exécution (Finish ensuite).
	GateExecute GateOutcome = iota + 1
	// GatePending : une demande identique attend une décision.
	GatePending
	// GateNeedReason : pas encore de demande ; un motif est nécessaire.
	GateNeedReason
	// GateCreated : demande créée.
	GateCreated
	// GateSolo : accès de secours sans approbateur possible, autorisé par la
	// configuration ; le geste passe, marqué « sans validation ».
	GateSolo
)

// Gate : décide d'un geste « 2 ». reason : motif saisi (vide la première fois).
func (s *ApprovalService) Gate(ctx context.Context, g Gesture, reason string) (GateOutcome, Approval, error) {
	fp, summary, replayable := GestureFingerprint(g.Method, g.Path, g.Body)
	now := s.now()
	db := s.DB.WithContext(ctx)
	// Demandes échues : fermées, pour laisser place à une nouvelle.
	if err := db.Model(&approvalRow{}).
		Where("requester_id = ? AND fingerprint = ? AND state IN ? AND expires_at <= ?", g.Requester, fp,
			[]string{ApprovalPending, ApprovalApproved}, now).
		Update("state", ApprovalExpired).Error; err != nil {
		return 0, Approval{}, err
	}
	// Exécution sans fin connue (processus arrêté pendant le geste) : close
	// en échec après ApprovalExecutingTimeout, pour ne pas bloquer le geste.
	if err := db.Model(&approvalRow{}).
		Where("requester_id = ? AND fingerprint = ? AND state = ? AND COALESCE(executed_at, decided_at) <= ?", g.Requester, fp,
			ApprovalExecuting, now.Add(-ApprovalExecutingTimeout)).
		Updates(map[string]any{"state": ApprovalFailed, "executed_at": now}).Error; err != nil {
		return 0, Approval{}, err
	}
	// Approuvée : passe en exécution, une seule fois (verrou par l'état).
	var claimed []approvalRow
	if err := db.Raw(`UPDATE platform_approvals SET state = ?, executed_at = ? WHERE requester_id = ? AND fingerprint = ? AND state = ? AND expires_at > ? RETURNING *`,
		ApprovalExecuting, now, g.Requester, fp, ApprovalApproved, now).Scan(&claimed).Error; err != nil {
		return 0, Approval{}, err
	}
	if len(claimed) > 0 {
		return GateExecute, claimed[0].view(), nil
	}
	var open approvalRow
	err := db.Where("requester_id = ? AND fingerprint = ? AND state IN ?", g.Requester, fp,
		[]string{ApprovalPending, ApprovalExecuting}).First(&open).Error
	switch {
	case err == nil && open.State == ApprovalExecuting:
		return 0, Approval{}, ErrApprovalInProgress
	case err == nil:
		return GatePending, open.view(), nil
	case !errors.Is(err, gorm.ErrRecordNotFound):
		return 0, Approval{}, err
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return GateNeedReason, Approval{}, nil
	}
	if n := utf8.RuneCountInString(reason); n < approvalReasonMin || n > approvalReasonMax {
		return 0, Approval{}, ErrApprovalReason
	}
	approvers, err := s.Approvers(ctx, g.Requester, g.Permission, g.Resource)
	if err != nil {
		return 0, Approval{}, err
	}
	if len(approvers) == 0 {
		if g.Permission == SupportAssistanceBreakglass && s.AllowSoloBreakglass {
			return GateSolo, Approval{}, nil
		}
		return 0, Approval{}, ErrApprovalNoApprover
	}
	ttl := ApprovalTTL
	if g.Permission == SupportAssistanceBreakglass {
		ttl = BreakglassApprovalTTL
	}
	sum, _ := json.Marshal(summary)
	row := approvalRow{RequesterID: g.Requester, Permission: string(g.Permission), Resource: string(g.Resource),
		Method: strings.ToUpper(g.Method), Path: g.Path, Target: g.Target, Fingerprint: fp, Summary: sum,
		Replayable: replayable, Amount: g.Amount, Currency: g.Currency, Reason: reason, State: ApprovalPending,
		CreatedAt: now, ExpiresAt: now.Add(ttl)}
	if err := db.Create(&row).Error; err != nil {
		return 0, Approval{}, err
	}
	a := row.view()
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.approvals.request", Actor: UserPrincipal(g.Requester),
			Resource: g.Resource, Target: g.Target, Metadata: map[string]any{"approval": a.ID.String(),
				"permission": string(g.Permission), "reason": reason}})
		s.Hooks.ApprovalRequested(ctx, a, approvers)
	}
	return GateCreated, a, nil
}

// Finish : fin de l'exécution d'un geste approuvé (statut HTTP du handler).
func (s *ApprovalService) Finish(ctx context.Context, id uuid.UUID, status int) error {
	state := ApprovalExecuted
	if status >= 400 {
		state = ApprovalFailed
	}
	now := s.now()
	var rows []approvalRow
	if err := s.DB.WithContext(ctx).Raw(`UPDATE platform_approvals SET state = ?, executed_at = ?, result_status = ? WHERE id = ? AND state = ? RETURNING *`,
		state, now, status, id, ApprovalExecuting).Scan(&rows).Error; err != nil {
		return err
	}
	if len(rows) > 0 && s.Hooks != nil {
		r := rows[0]
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.approvals.execute", Actor: UserPrincipal(r.RequesterID),
			Resource: ResourceName(r.Resource), Target: r.Target, Metadata: map[string]any{"approval": id.String(),
				"permission": r.Permission, "status": status, "state": state}})
	}
	return nil
}

// Approvers : personnes actives de l'équipe, autres que requester, qui
// peuvent approuver ce geste sur cette ressource.
func (s *ApprovalService) Approvers(ctx context.Context, requester uuid.UUID, perm Permission, r ResourceName) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	if err := s.DB.WithContext(ctx).Model(&staffRow{}).
		Where("state = ? AND user_id <> ?", StaffActive, requester).Pluck("user_id", &ids).Error; err != nil {
		return nil, err
	}
	out := []uuid.UUID{}
	for _, id := range ids {
		ok, err := s.canDecide(ctx, id, perm, r)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, id)
		}
	}
	return out, nil
}

func (s *ApprovalService) canDecide(ctx context.Context, user uuid.UUID, perm Permission, r ResourceName) (bool, error) {
	p := UserPrincipal(user)
	d, err := s.Engine.Check(ctx, p, IAMApprovalsApprove, Platform)
	if err != nil || !d.Allowed {
		return false, err
	}
	d, err = s.Engine.Check(ctx, p, perm, r)
	if errors.Is(err, ErrResourceNotFound) {
		return false, nil
	}
	return err == nil && d.Allowed, err
}

// Decide : approuver (true) ou refuser une demande en attente.
func (s *ApprovalService) Decide(ctx context.Context, decider, id uuid.UUID, approve bool, note string) (Approval, error) {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > approvalNoteMax {
		return Approval{}, ErrApprovalNote
	}
	now := s.now()
	var row approvalRow
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrApprovalNotFound
			}
			return err
		}
		if row.State != ApprovalPending || !now.Before(row.ExpiresAt) {
			return ErrApprovalClosed
		}
		if row.RequesterID == decider || row.benefits(decider) {
			return ErrApprovalSelf
		}
		ok, err := s.canDecide(ctx, decider, Permission(row.Permission), ResourceName(row.Resource))
		if err != nil {
			return err
		}
		if !ok {
			return ErrApprovalNotAllowed
		}
		row.State = ApprovalRejected
		if approve {
			row.State = ApprovalApproved
		}
		row.DecidedBy, row.DecidedAt, row.DecisionNote = &decider, &now, note
		return tx.Model(&approvalRow{}).Where("id = ?", id).Updates(map[string]any{
			"state": row.State, "decided_by": decider, "decided_at": now, "decision_note": note}).Error
	})
	if err != nil {
		return Approval{}, err
	}
	a := row.view()
	if s.Hooks != nil {
		action := "iam.approvals.reject"
		if approve {
			action = "iam.approvals.approve"
		}
		s.Hooks.Record(ctx, StaffEvent{Action: action, Actor: UserPrincipal(decider), Resource: a.Resource,
			Target: UserPrincipal(a.RequesterID).String(), Metadata: map[string]any{"approval": id.String(),
				"permission": row.Permission, "note": note}})
		s.Hooks.ApprovalDecided(ctx, a)
	}
	return a, nil
}

// Cancel : la personne retire sa demande (en attente ou approuvée, pas encore exécutée).
func (s *ApprovalService) Cancel(ctx context.Context, requester, id uuid.UUID) (Approval, error) {
	var rows []approvalRow
	if err := s.DB.WithContext(ctx).Raw(`UPDATE platform_approvals SET state = ? WHERE id = ? AND requester_id = ? AND state IN ? RETURNING *`,
		ApprovalCancelled, id, requester, []string{ApprovalPending, ApprovalApproved}).Scan(&rows).Error; err != nil {
		return Approval{}, err
	}
	if len(rows) == 0 {
		var n int64
		if err := s.DB.WithContext(ctx).Model(&approvalRow{}).Where("id = ? AND requester_id = ?", id, requester).Count(&n).Error; err != nil {
			return Approval{}, err
		}
		if n == 0 {
			return Approval{}, ErrApprovalNotFound
		}
		return Approval{}, ErrApprovalClosed
	}
	a := rows[0].view()
	if s.Hooks != nil {
		s.Hooks.Record(ctx, StaffEvent{Action: "iam.approvals.cancel", Actor: UserPrincipal(requester), Resource: a.Resource,
			Target: a.Target, Metadata: map[string]any{"approval": id.String()}})
	}
	return a, nil
}

// ApprovalFilter : liste des demandes.
type ApprovalFilter struct {
	// Open : en attente ou approuvées (pas encore exécutées), non échues.
	Open bool
	// Requester : seulement celles de cette personne.
	Requester uuid.UUID
}

// List : demandes, les plus récentes d'abord ; CanDecide pour viewer.
func (s *ApprovalService) List(ctx context.Context, viewer uuid.UUID, f ApprovalFilter) ([]Approval, error) {
	now := s.now()
	q := s.DB.WithContext(ctx).Model(&approvalRow{}).Order("created_at DESC").Limit(approvalListMax)
	if f.Requester != uuid.Nil {
		q = q.Where("requester_id = ?", f.Requester)
	}
	if f.Open {
		q = q.Where("state IN ? AND expires_at > ?", []string{ApprovalPending, ApprovalApproved}, now)
	}
	var rows []approvalRow
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	names := map[uuid.UUID]string{}
	label := func(id uuid.UUID) string {
		if n, ok := names[id]; ok {
			return n
		}
		var email, name string
		_ = s.DB.WithContext(ctx).Raw(`SELECT email, full_name FROM users WHERE id = ?`, id).Row().Scan(&email, &name)
		n := email
		if strings.TrimSpace(name) != "" {
			n = name + " <" + email + ">"
		}
		names[id] = n
		return n
	}
	out := make([]Approval, 0, len(rows))
	for _, r := range rows {
		a := r.view()
		// Échue sans avoir été fermée : montrée comme telle.
		if (a.State == ApprovalPending || a.State == ApprovalApproved) && !now.Before(a.ExpiresAt) {
			a.State = ApprovalExpired
		}
		a.Requester = label(a.RequesterID)
		if a.DecidedByID != nil {
			a.DecidedBy = label(*a.DecidedByID)
		}
		if a.State == ApprovalPending && a.RequesterID != viewer {
			ok, err := s.canDecide(ctx, viewer, a.Permission, a.Resource)
			if err != nil {
				return nil, err
			}
			a.CanDecide = ok
		}
		out = append(out, a)
	}
	return out, nil
}

// ambiguousKeys : un objet du corps, à n'importe quelle profondeur, porte
// deux clés égales sans tenir compte de la casse.
func ambiguousKeys(body []byte) bool {
	type frame struct {
		keys  map[string]bool // nil : tableau
		isKey bool            // la prochaine chaîne est une clé
	}
	var stack []*frame
	valueDone := func() {
		if n := len(stack); n > 0 && stack[n-1].keys != nil {
			stack[n-1].isKey = true
		}
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	for {
		tok, err := dec.Token()
		if err != nil {
			return false
		}
		if n := len(stack); n > 0 && stack[n-1].keys != nil && stack[n-1].isKey {
			if k, ok := tok.(string); ok {
				k = strings.ToLower(k)
				if stack[n-1].keys[k] {
					return true
				}
				stack[n-1].keys[k] = true
				stack[n-1].isKey = false
				continue
			}
		}
		switch tok {
		case json.Delim('{'):
			stack = append(stack, &frame{keys: map[string]bool{}, isKey: true})
		case json.Delim('['):
			stack = append(stack, &frame{})
		case json.Delim('}'), json.Delim(']'):
			stack = stack[:len(stack)-1]
			valueDone()
		default:
			valueDone()
		}
		if len(stack) == 0 && tok != nil {
			if _, ok := tok.(json.Delim); ok {
				return false
			}
		}
	}
}
