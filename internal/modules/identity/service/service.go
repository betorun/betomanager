package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"gorm.io/gorm"

	"github.com/thekrauss/kubemanager/internal/auth"
	"github.com/thekrauss/kubemanager/internal/auth/social"
	"github.com/thekrauss/kubemanager/internal/auth/sso"
	"github.com/thekrauss/kubemanager/internal/infrastructure/mail"

	"github.com/thekrauss/kubemanager/internal/core/background"
	"github.com/thekrauss/kubemanager/internal/core/cache"
	"github.com/thekrauss/kubemanager/internal/core/country"
	"github.com/thekrauss/kubemanager/internal/modules/auth/domain"
	authrepos "github.com/thekrauss/kubemanager/internal/modules/auth/repository"
	keycloakadmin "github.com/thekrauss/kubemanager/internal/modules/identity/keycloak"
	identitytypes "github.com/thekrauss/kubemanager/internal/modules/identity/types"
	projectsTypes "github.com/thekrauss/kubemanager/internal/modules/projects/domain"
	projectsSvc "github.com/thekrauss/kubemanager/internal/modules/projects/service"
)

var _ = cache.ErrCacheMiss // évite la suppression auto de l'import si plus utilisé directement

// DefaultBootstrapProjectName : projet initial quand la préparation du compte
// ne donne pas de nom (la console l'envoie traduit ; ceci est le repli).
const DefaultBootstrapProjectName = "Mon premier projet"

var (
	ErrIdentityServiceUnavailable = errors.New("identity service unavailable")
	ErrRegisterInputInvalid       = errors.New("invalid register payload")
	ErrBootstrapInputInvalid      = errors.New("invalid bootstrap payload")
	ErrEmailNotVerified           = errors.New("email address not verified — check your inbox")
	ErrInvalidState               = errors.New("invalid or expired oauth state token")
	ErrUnknownProvider            = errors.New("unknown social provider — accepted: google, github")
	ErrSubjectInvalid             = errors.New("keycloak user id (sub) is missing or invalid")
	ErrMFANotConfigured           = errors.New("two-factor authentication is not configured on this platform")
	ErrDeviceLoginDisabled        = errors.New("CLI login (device flow) is not enabled on this platform")
	ErrCLIRedirectURI             = errors.New("CLI redirect_uri must be http://127.0.0.1:<port>/callback")
	// ErrMobileNeedsMFA : l'application mobile du back-office exige un second
	// facteur actif (ADR 0020 §4).
	ErrMobileNeedsMFA = errors.New("set up two-factor authentication before connecting the mobile app")
)

type BootstrapPrincipal struct {
	KeycloakUserID string
	Email          string
}

// LoginResult combine la token pair Keycloak + état de provisioning local.
type LoginResult struct {
	AccessToken    string
	RefreshToken   string
	ExpiresIn      int64
	KeycloakUserID string
	Email          string
	AvatarURL      string
	Bootstrapped   bool
}

type Service interface {
	// Register / bootstrap
	Bootstrap(ctx context.Context, principal BootstrapPrincipal, req identitytypes.BootstrapRequest) (*identitytypes.BootstrapResponse, error)
	BootstrapStatus(ctx context.Context, principal BootstrapPrincipal) (*identitytypes.BootstrapStatusResponse, error)

	// Auth classique

	// Connexion de la CLI (docs/architecture/auth.md §9).
	CLIAuthorizeURL(ctx context.Context, q identitytypes.CLIAuthorizeQuery) (*identitytypes.URLResponse, error)
	AuthorizeCLI(ctx context.Context, userID, sessionID uuid.UUID, in identitytypes.CLIAuthorizeRequest) (*identitytypes.URLResponse, error)
	ExchangeCLICode(ctx context.Context, in identitytypes.CLITokenRequest, cl Client) (*identitytypes.AuthResponse, error)
	StartDevice(ctx context.Context, cl Client) (*identitytypes.DeviceCodeResponse, error)
	DeviceInfo(ctx context.Context, userCode string) (*identitytypes.DeviceInfo, error)
	ApproveDevice(ctx context.Context, userID, sessionID uuid.UUID, in identitytypes.DeviceApproveRequest) error
	PollDevice(ctx context.Context, deviceCode string, cl Client) (*identitytypes.AuthResponse, error)

	// Connexion Google / GitHub (docs/architecture/auth.md §8).
	SocialProviders() []string
	SocialAuthorizeURL(ctx context.Context, provider, app string) (*identitytypes.URLResponse, error)
	SocialCallback(ctx context.Context, provider string, in identitytypes.SocialCallbackRequest, cl Client) (*identitytypes.AuthResponse, error)
	SSOStart(ctx context.Context, in identitytypes.SSOStartRequest, cl Client) (*identitytypes.URLResponse, error)
	SSOCallback(ctx context.Context, in identitytypes.SSOCallbackRequest, cl Client) (*identitytypes.AuthResponse, error)
	SSORedirectURI() string
	// PasskeyRelatedOrigins : origines des applications web autres que la
	// console, autorisées à utiliser ses passkeys (/.well-known/webauthn).
	PasskeyRelatedOrigins() []string
	ListIdentities(ctx context.Context, userID uuid.UUID) ([]auth.LinkedIdentity, error)
	UnlinkIdentity(ctx context.Context, userID, sessionID uuid.UUID, subject, provider string) error

	// Authentification gérée par betorun (docs/architecture/auth.md).
	PasswordLogin(ctx context.Context, in identitytypes.PasswordLoginRequest, cl Client) (*identitytypes.AuthResponse, error)
	MFALogin(ctx context.Context, in identitytypes.MFALoginRequest, cl Client) (*identitytypes.AuthResponse, error)
	RefreshSession(ctx context.Context, refreshToken string) (*identitytypes.RefreshTokenResponse, error)
	EndSession(ctx context.Context, refreshToken string) error
	StepUp(ctx context.Context, userID, sessionID uuid.UUID, code string) (*identitytypes.AuthResponse, error)
	ListSessions(ctx context.Context, userID, current uuid.UUID) ([]auth.Session, error)
	RevokeSession(ctx context.Context, userID, sessionID uuid.UUID) error
	RevokeOtherSessions(ctx context.Context, userID, current uuid.UUID) error

	MFAStatus(ctx context.Context, userID uuid.UUID) (*auth.FactorStatus, error)
	StartTOTP(ctx context.Context, userID uuid.UUID, account string) (*auth.TOTPEnrollment, error)
	ConfirmTOTP(ctx context.Context, userID, sessionID uuid.UUID, code string) (*identitytypes.RecoveryCodesResponse, error)
	DisableTOTP(ctx context.Context, userID, sessionID uuid.UUID) error
	RegenerateRecoveryCodes(ctx context.Context, userID, sessionID uuid.UUID) (*identitytypes.RecoveryCodesResponse, error)

	// Passkeys (WebAuthn).
	ListPasskeys(ctx context.Context, userID uuid.UUID) ([]auth.Passkey, error)
	BeginPasskeyRegistration(ctx context.Context, userID, sessionID uuid.UUID) (*identitytypes.PasskeyOptions, error)
	FinishPasskeyRegistration(ctx context.Context, userID, sessionID uuid.UUID, in identitytypes.PasskeyRegisterRequest) (*identitytypes.PasskeyRegistered, error)
	RenamePasskey(ctx context.Context, userID, id uuid.UUID, name string) error
	RemovePasskey(ctx context.Context, userID, sessionID, id uuid.UUID) error
	BeginPasskeyLogin(ctx context.Context, cl Client) (*identitytypes.PasskeyOptions, error)
	FinishPasskeyLogin(ctx context.Context, in identitytypes.PasskeyLoginRequest, cl Client) (*identitytypes.AuthResponse, error)
	BeginPasskeyMFA(ctx context.Context, challenge string) (*identitytypes.PasskeyOptions, error)
	FinishPasskeyMFA(ctx context.Context, in identitytypes.PasskeyMFARequest, cl Client) (*identitytypes.AuthResponse, error)
	BeginPasskeyStepUp(ctx context.Context, userID, sessionID uuid.UUID) (*identitytypes.PasskeyOptions, error)
	FinishPasskeyStepUp(ctx context.Context, userID, sessionID uuid.UUID, in identitytypes.PasskeyStepUpRequest) (*identitytypes.AuthResponse, error)

	RegisterAccount(ctx context.Context, req identitytypes.RegisterRequest, cl Client) (*identitytypes.RegisterResponse, error)
	VerifyEmail(ctx context.Context, token string) error
	ResendVerification(ctx context.Context, email, app string, cl Client) error
	RequestPasswordReset(ctx context.Context, email, app string, cl Client) error
	CompletePasswordReset(ctx context.Context, token, password string) error
	ChangePassword(ctx context.Context, subject string, sessionID uuid.UUID, current, next string) error
}

// StateStore : store distribué pour le state CSRF OAuth (fix H9).
//
// Doit être Redis en prod : le flow social login commence sur pod A
// (/social/google → set state) et revient sur pod B (/social/callback
// → get state). Ristretto in-memory ne peut pas partager entre pods.
//
// Interface minimale pour permettre le mock en tests.
type StateStore interface {
	SetValue(ctx context.Context, key, value string, ttl time.Duration) error
	GetValue(ctx context.Context, key string) (string, error)
	DeleteValue(ctx context.Context, key string) error
}

type Deps struct {
	Keycloak        keycloakadmin.KeycloakClient
	Users           authrepos.AuthRepository
	Projects        projectsSvc.IProjectService
	ProjectMembers  authrepos.AuthRepository
	OIDCClientID    string
	FrontendBaseURL string
	// Apps : applications web (ADR 0004 de Bisonet) ; la console vaut
	// FrontendBaseURL si elle n'y figure pas. DefaultApp : application d'une
	// requête qui n'en nomme pas ("" : console).
	Apps       map[string]FrontendApp
	DefaultApp string
	// PlatformURL : console de l'équipe, qui porte la page d'autorisation de
	// l'application mobile (vide : FrontendBaseURL).
	PlatformURL string
	// MobileRedirects : adresses de retour acceptées de l'application mobile
	// du back-office (ADR 0020), comparées à l'identique.
	MobileRedirects   []string
	SocialRedirectURI string          // redirect URI par défaut pour les flux sociaux
	Cache             cache.AuthCache // legacy — conservé pour compat (non utilisé pour state)
	StateStore        StateStore      // store distribué du state CSRF (fix H9 : Redis)

	// Authentification gérée par betorun (docs/architecture/auth.md).
	Sessions    *auth.Sessions
	Factors     *auth.Factors
	EmailTokens *auth.EmailTokens
	Mailer      mail.Sender
	Limiter     Limiter
	Logger      *zap.SugaredLogger
	// Connexion Google / GitHub (fournisseurs configurés uniquement).
	SocialProviders map[string]social.Provider
	Identities      *auth.Identities
	// Devices : appareils connus (e-mail « nouvelle connexion ») ; nil : pas d'e-mail.
	Devices *auth.Devices
	// SSO : connexion d'entreprise par organisation (nil : indisponible).
	SSO *sso.Store
	// Spawner : e-mails de sécurité suivis par l'arrêt (nil : goroutine simple).
	Spawner background.Spawner
	// HasOrganization : l'utilisateur a-t-il déjà son organisation personnelle
	// (donc déjà eu un projet) ? nil : seule l'absence de profil local compte.
	HasOrganization func(ctx context.Context, userID uuid.UUID) (bool, error)
	// Organizations : organisation personnelle, lue et préparée (amorçage sans
	// projet, ADR 0004 de Bisonet). nil : amorçage hors console indisponible.
	Organizations Organizations
}

// Organizations : organisation personnelle d'un utilisateur.
type Organizations interface {
	// PersonalID : uuid.Nil s'il n'en a pas.
	PersonalID(ctx context.Context, userID uuid.UUID) (uuid.UUID, error)
	// EnsurePersonal : créée au besoin (idempotent).
	EnsurePersonal(ctx context.Context, userID uuid.UUID) (uuid.UUID, error)
}

type service struct {
	keycloak          keycloakadmin.KeycloakClient
	users             authrepos.AuthRepository
	projects          projectsSvc.IProjectService
	projectMembers    authrepos.AuthRepository
	oidcClientID      string
	frontendBaseURL   string
	apps              map[string]FrontendApp
	defaultApp        string
	platformURL       string
	mobileRedirects   map[string]bool
	socialRedirectURI string
	cache             cache.AuthCache
	stateStore        StateStore
	sessions          *auth.Sessions
	factors           *auth.Factors
	emailTokens       *auth.EmailTokens
	mailer            mail.Sender
	limiter           Limiter
	logger            *zap.SugaredLogger
	socialProviders   map[string]social.Provider
	identities        *auth.Identities
	devices           *auth.Devices
	sso               *sso.Store
	spawner           background.Spawner
	hasOrganization   func(ctx context.Context, userID uuid.UUID) (bool, error)
	organizations     Organizations
}

func NewService(deps Deps) Service {
	return &service{
		keycloak:          deps.Keycloak,
		users:             deps.Users,
		projects:          deps.Projects,
		projectMembers:    deps.ProjectMembers,
		oidcClientID:      strings.TrimSpace(deps.OIDCClientID),
		frontendBaseURL:   strings.TrimSpace(deps.FrontendBaseURL),
		apps:              newApps(deps.Apps, deps.FrontendBaseURL),
		defaultApp:        firstNonBlank(strings.ToLower(deps.DefaultApp), AppConsole),
		platformURL:       strings.TrimSpace(deps.PlatformURL),
		mobileRedirects:   redirectSet(deps.MobileRedirects),
		socialRedirectURI: strings.TrimSpace(deps.SocialRedirectURI),
		cache:             deps.Cache,
		stateStore:        deps.StateStore,
		sessions:          deps.Sessions,
		factors:           deps.Factors,
		emailTokens:       deps.EmailTokens,
		mailer:            deps.Mailer,
		limiter:           deps.Limiter,
		logger:            deps.Logger,
		socialProviders:   deps.SocialProviders,
		identities:        deps.Identities,
		devices:           deps.Devices,
		sso:               deps.SSO,
		spawner:           deps.Spawner,
		hasOrganization:   deps.HasOrganization,
		organizations:     deps.Organizations,
	}
}

func (s *service) Bootstrap(ctx context.Context, principal BootstrapPrincipal, req identitytypes.BootstrapRequest) (*identitytypes.BootstrapResponse, error) {
	if s == nil || s.keycloak == nil {
		return nil, ErrIdentityServiceUnavailable
	}
	keycloakUserID := strings.TrimSpace(principal.KeycloakUserID)
	if keycloakUserID == "" {
		return nil, ErrBootstrapInputInvalid
	}
	app, err := s.resolveApp(req.App)
	if err != nil {
		return nil, err
	}
	if app != AppConsole && s.organizations == nil {
		return nil, ErrIdentityServiceUnavailable
	}
	keycloakUser, err := s.keycloak.GetUserByID(ctx, keycloakUserID)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	email := firstNonEmpty(normalizeEmail(principal.Email), normalizeEmail(keycloakUser.Email))
	fullName := firstNonEmpty(strings.TrimSpace(req.FullName), strings.TrimSpace(keycloakUser.FullName), deriveDisplayName(email))
	phoneNumber := firstNonEmpty(strings.TrimSpace(req.PhoneNumber), strings.TrimSpace(keycloakUser.PhoneNumber))
	// Code ISO à deux lettres (colonne CHAR(2)) : un nom de pays saisi en
	// clair (« Cameroun ») est refusé en 400, pas écrit puis rejeté en 500.
	countryCode, err := country.Parse(req.Country)
	if err != nil {
		return nil, err
	}
	if countryCode == "" { // pays donné à l'inscription, gardé dans l'annuaire
		if cc := country.Normalize(keycloakUser.Country); country.Valid(cc) {
			countryCode = cc
		}
	}
	user, err := s.users.FindByKeycloakUserID(ctx, keycloakUserID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	created := false
	if user == nil {
		user, err = s.createBootstrapUser(ctx, keycloakUserID, email, fullName, phoneNumber, countryCode, signupApp(keycloakUser.SignupApp), now)
		if err != nil {
			return nil, err
		}
		created = true
	} else {
		mutated, err := s.repairBootstrapUser(ctx, user, email, fullName, phoneNumber, countryCode, now)
		if err != nil {
			return nil, err
		}
		created = created || mutated
	}
	if app != AppConsole {
		// Réseau privé (ADR 0004 de Bisonet) : profil et organisation, sans
		// projet ; le premier projet se crée au premier passage dans la console.
		org, err := s.organizations.EnsurePersonal(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		return &identitytypes.BootstrapResponse{
			Created: created, InternalUserID: user.ID.String(), KeycloakUserID: keycloakUserID,
			Email: user.Email, FullName: user.FullName, PhoneNumber: derefString(user.PhoneNumber),
			Country: strings.TrimSpace(user.Country), OrganizationID: org.String(),
		}, nil
	}
	member, project, memberCreated, err := s.ensureProject(ctx, user, req, now)
	if err != nil {
		return nil, err
	}
	created = created || memberCreated
	_ = s.ensureKeycloakRole(ctx, keycloakUserID)
	roleName, membershipStatus := "", ""
	if member != nil {
		roleName = member.Role.Name
		membershipStatus = member.Status
	}
	return &identitytypes.BootstrapResponse{
		Created: created, InternalUserID: user.ID.String(), KeycloakUserID: keycloakUserID,
		Email: user.Email, FullName: user.FullName, PhoneNumber: derefString(user.PhoneNumber),
		Country: strings.TrimSpace(user.Country), Role: roleName, MembershipStatus: membershipStatus, Project: project,
	}, nil
}

func (s *service) BootstrapStatus(ctx context.Context, principal BootstrapPrincipal) (*identitytypes.BootstrapStatusResponse, error) {
	if s == nil || s.keycloak == nil {
		return nil, ErrIdentityServiceUnavailable
	}
	keycloakUserID := strings.TrimSpace(principal.KeycloakUserID)
	if keycloakUserID == "" {
		return nil, ErrBootstrapInputInvalid
	}
	keycloakUser, err := s.keycloak.GetUserByID(ctx, keycloakUserID)
	if err != nil {
		return nil, err
	}
	email := firstNonEmpty(normalizeEmail(principal.Email), normalizeEmail(keycloakUser.Email))
	status := &identitytypes.BootstrapStatusResponse{
		Bootstrapped: false, RequiresBootstrap: true, KeycloakUserID: keycloakUserID, Email: email,
		FullName: strings.TrimSpace(keycloakUser.FullName), PhoneNumber: strings.TrimSpace(keycloakUser.PhoneNumber),
	}
	user, err := s.users.FindByKeycloakUserID(ctx, keycloakUserID)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	// Pas encore de profil local (première visite) : le dépôt renvoie nil, nil.
	if user == nil {
		status.NeverBootstrapped = true
		return status, nil
	}
	internalUserID := user.ID.String()
	status.InternalUserID = &internalUserID
	status.Email = firstNonEmpty(user.Email, status.Email)
	status.FullName = firstNonEmpty(strings.TrimSpace(user.FullName), status.FullName)
	status.PhoneNumber = firstNonEmpty(derefString(user.PhoneNumber), status.PhoneNumber)
	// CHAR(2) : un pays vide revient complété d'espaces.
	status.Country = strings.TrimSpace(user.Country)
	status.SignupApp = user.SignupApp
	if s.organizations != nil {
		org, err := s.organizations.PersonalID(ctx, user.ID)
		if err != nil {
			return nil, err
		}
		if org != uuid.Nil {
			status.OrganizationID = org.String()
		}
	}
	status.Role = user.Role.String()
	member, err := s.projectMembers.FindFirstActiveByUser(ctx, user.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// Profil créé à la connexion, mais aucun projet jamais préparé ?
			if s.hasOrganization != nil {
				has, hErr := s.hasOrganization(ctx, user.ID)
				if hErr != nil {
					return nil, hErr
				}
				status.NeverBootstrapped = !has
			}
			return status, nil
		}
		return nil, err
	}
	projectID := member.ProjectID.String()
	status.ProjectID = &projectID
	status.MembershipStatus = member.Status
	status.Role = member.Role.Name
	if member.Status == domain.ProjectMemberStatusActive || member.Status == domain.ProjectMemberStatusApproved {
		status.Bootstrapped = true
		status.RequiresBootstrap = false
	}
	project, err := s.projects.GetProjectStatus(ctx, member.ProjectID.String())
	if err == nil {
		status.Project = mapProjectStatusToDTO(project)
	}
	return status, nil
}

func (s *service) createBootstrapUser(ctx context.Context, keycloakUserID, email, fullName, phoneNumber, country, app string, now time.Time) (*domain.User, error) {
	user := &domain.User{ID: uuid.New(), KeycloakUserID: keycloakUserID, Email: email, FullName: fullName,
		PhoneNumber: optionalString(phoneNumber), Country: country, SignupApp: app, Role: domain.RoleTypes.User,
		Status: "active", IsActive: true, IsVerified: true, CreatedAt: now, UpdatedAt: now}
	if err := s.users.CreateUser(ctx, user); err != nil {
		return nil, err
	}
	return user, nil
}

func (s *service) repairBootstrapUser(ctx context.Context, user *domain.User, email, fullName, phoneNumber, country string, now time.Time) (bool, error) {
	if user == nil {
		return false, errors.New("user is required")
	}
	mutated := false
	if email != "" && !strings.EqualFold(user.Email, email) {
		user.Email = email
		mutated = true
	}
	if fullName != "" && strings.TrimSpace(user.FullName) != fullName {
		user.FullName = fullName
		mutated = true
	}
	if phoneNumber != "" && derefString(user.PhoneNumber) != phoneNumber {
		user.PhoneNumber = optionalString(phoneNumber)
		mutated = true
	}
	if country != "" && user.Country != country {
		user.Country = country
		mutated = true
	}
	if user.Role.IsZero() {
		user.Role = domain.RoleTypes.User
		mutated = true
	}
	if user.Status != "active" {
		user.Status = "active"
		mutated = true
	}
	if !user.IsActive {
		user.IsActive = true
		mutated = true
	}
	user.LastLoginAt = &now
	if mutated {
		user.UpdatedAt = now
		if err := s.users.UpdateUser(ctx, user); err != nil {
			return false, err
		}
	}
	return mutated, nil
}

func (s *service) ensureProject(ctx context.Context, user *domain.User, req identitytypes.BootstrapRequest, now time.Time) (*domain.ProjectMember, *identitytypes.ProjectDTO, bool, error) {
	member, err := s.projectMembers.FindFirstActiveByUser(ctx, user.ID)
	if err == nil {
		ps, err := s.projects.GetProjectStatus(ctx, member.ProjectID.String())
		if err != nil {
			return member, nil, false, err
		}
		return member, mapProjectStatusToDTO(ps), false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, false, err
	}
	// Sans nom (préparation silencieuse après une connexion Google ou GitHub) :
	// nom par défaut, renommable ensuite depuis la console.
	projectName := strings.TrimSpace(req.ProjectName)
	if projectName == "" {
		projectName = DefaultBootstrapProjectName
	}
	projectResp, err := s.projects.CreateProject(ctx, projectsTypes.CreateProjectRequest{
		Name: projectName, Description: strings.TrimSpace(req.ProjectDescription),
	}, user.ID.String())
	if err != nil {
		return nil, nil, false, err
	}
	projectID, err := uuid.Parse(strings.TrimSpace(projectResp.ProjectID))
	if err != nil {
		return nil, nil, false, err
	}
	member = &domain.ProjectMember{ProjectID: projectID, UserID: user.ID,
		Status: domain.ProjectMemberStatusActive, JoinedAt: now, CreatedAt: now, UpdatedAt: now,
		Role: domain.Role{Name: domain.RoleTypes.Owner.String()}}
	if err := s.projectMembers.Upsert(ctx, member); err != nil {
		return nil, nil, false, err
	}
	dto := &identitytypes.ProjectDTO{ID: projectResp.ProjectID, Name: projectName,
		Description: strings.TrimSpace(req.ProjectDescription), CpuLimit: projectsSvc.DefaultProjectCPU,
		MemoryLimit: projectsSvc.DefaultProjectMemory, Status: projectResp.Status, CreatedAt: now, UpdatedAt: now}
	return member, dto, true, nil
}

func (s *service) ensureKeycloakRole(ctx context.Context, keycloakUserID string) error {
	if s.oidcClientID == "" {
		return nil
	}
	return s.keycloak.AssignClientRole(ctx, keycloakUserID, s.oidcClientID, domain.RoleTypes.Owner.String())
}

func mapProjectStatusToDTO(p *projectsTypes.ProjectStatusResponse) *identitytypes.ProjectDTO {
	if p == nil {
		return nil
	}
	return &identitytypes.ProjectDTO{ID: p.ProjectID, Status: p.Status, CurrentPhase: p.Phase, CreatedAt: p.CreatedAt}
}

func optionalString(v string) *string {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	return &v
}
func derefString(v *string) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(*v)
}
func normalizeEmail(v string) string { return strings.ToLower(strings.TrimSpace(v)) }

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v != "" {
			return v
		}
	}
	return ""
}

func deriveDisplayName(email string) string {
	email = normalizeEmail(email)
	if email == "" {
		return "User"
	}
	if idx := strings.Index(email, "@"); idx > 0 {
		email = email[:idx]
	}
	email = strings.NewReplacer(".", " ", "_", " ", "-", " ").Replace(email)
	parts := strings.Fields(email)
	if len(parts) == 0 {
		return "User"
	}
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + strings.ToLower(p[1:])
		}
	}
	return strings.Join(parts, " ")
}
