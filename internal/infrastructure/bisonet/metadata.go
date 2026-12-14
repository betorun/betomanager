package bisonet

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
	"github.com/thekrauss/kubemanager/internal/iam"
)

// Métadonnées lues par Bisonet (ADR 0002 §7 et ADR 0003 de Bisonet).
const (
	// ActingUserHeader : personne pour qui Bisocloud appelle AdminService
	// (« user:<uuid> », identifiant interne) ou compte de service
	// (« sa:<uuid> », ADR 0028) ; Bisonet l'inscrit à l'audit et
	// refuse un appel AdminService qui ne la porte pas.
	ActingUserHeader = "x-bisonet-acting-user"
	// ActingRoleHeader : rôle de cette personne dans l'organisation (« admin »
	// ou « member »). Bisonet s'en sert seulement pour autogroup:admin, le
	// propriétaire par défaut des étiquettes (ADR 0005 de Bisonet) : qui peut
	// appeler AdminService reste décidé ici.
	ActingRoleHeader = "x-bisonet-acting-role"
	// StaffHeader : personne de l'équipe Bisocloud derrière un geste réservé
	// à l'exploitation (« staff:<uuid> »), inscrite au journal de Bisonet ;
	// ne donne aucun droit.
	StaffHeader = "x-bisonet-staff"
	// LanguageHeader : langue des messages d'erreur renvoyés.
	LanguageHeader = "accept-language"
)

// Role : rôle transmis à Bisonet pour une personne.
type Role string

// Rôles reconnus par Bisonet.
const (
	// RoleAdmin : propriétaire ou éditeur de l'organisation.
	RoleAdmin Role = "admin"
	// RoleMember : tout autre rôle (développeur, lecteur, rôle personnalisé).
	RoleMember Role = "member"
	// RoleOperator : compte de service de l'opérateur Kubernetes (ADR 0028).
	// Le control le borne à ce qu'il a créé : ses clés, ses services, les
	// appareils inscrits avec ses clés. Jamais transmis pour une personne.
	RoleOperator Role = "operator"
)

// RoleFor : rôle Bisonet d'une personne d'après ses rôles IAM sur
// l'organisation — admin pour roles/owner et roles/editor, member sinon.
func RoleFor(iamRoles ...string) Role {
	for _, r := range iamRoles {
		if r == iam.RoleOwner || r == iam.RoleEditor {
			return RoleAdmin
		}
	}
	return RoleMember
}

type acting struct {
	user uuid.UUID
	role Role
	// sa : user est un compte de service (« sa:<uuid> »), pas une personne.
	sa bool
}

type actingUserKey struct{}

// WithActingUser : les appels faits avec ce contexte le sont pour user, qui
// a role dans l'organisation (RoleFor). Obligatoire pour AdminService et
// PolicyEngineService ; jamais pour CloudSyncService (appels de la
// plateforme). L'autorisation de user est vérifiée par Bisocloud avant
// l'appel. Un rôle inconnu est transmis comme member.
func WithActingUser(ctx context.Context, user uuid.UUID, role Role) context.Context {
	if role != RoleAdmin {
		role = RoleMember
	}
	return context.WithValue(ctx, actingUserKey{}, acting{user: user, role: role})
}

// WithActingServiceAccount : les appels faits avec ce contexte le sont pour
// le compte de service sa (« sa:<uuid> »), avec le rôle operator
// (ADR 0028). Sa permission est vérifiée par Bisocloud avant l'appel.
func WithActingServiceAccount(ctx context.Context, sa uuid.UUID) context.Context {
	return context.WithValue(ctx, actingUserKey{}, acting{user: sa, role: RoleOperator, sa: true})
}

type staffKey struct{}

// WithStaff : les appels faits avec ce contexte le sont par la plateforme
// pour la personne de l'équipe user (back-office). Ignoré si une personne
// agissante est aussi posée : un geste de la plateforme n'en porte jamais.
func WithStaff(ctx context.Context, user uuid.UUID) context.Context {
	return context.WithValue(ctx, staffKey{}, user)
}

// StaffUser : personne de l'équipe posée par WithStaff (false sinon).
func StaffUser(ctx context.Context) (uuid.UUID, bool) {
	u, ok := ctx.Value(staffKey{}).(uuid.UUID)
	return u, ok
}

// ActingUser : personne et rôle posés par WithActingUser (false sinon).
func ActingUser(ctx context.Context) (uuid.UUID, Role, bool) {
	a, ok := ctx.Value(actingUserKey{}).(acting)
	return a.user, a.role, ok
}

// outgoing : métadonnées à joindre à un appel d'après le contexte. La
// langue n'est transmise que si la requête en a posé une (console) : un
// worker laisse Bisonet appliquer sa langue par défaut, la même.
func outgoing(ctx context.Context) context.Context {
	var kv []string
	if a, ok := ctx.Value(actingUserKey{}).(acting); ok && a.user != uuid.Nil {
		actor := "user:" + a.user.String()
		if a.sa {
			actor = "sa:" + a.user.String()
		}
		kv = append(kv, ActingUserHeader, actor, ActingRoleHeader, string(a.role))
	} else if staff, ok := ctx.Value(staffKey{}).(uuid.UUID); ok && staff != uuid.Nil {
		kv = append(kv, StaffHeader, "staff:"+staff.String())
	}
	if i18n.IsSet(ctx) {
		kv = append(kv, LanguageHeader, string(i18n.From(ctx)))
	}
	if len(kv) == 0 {
		return ctx
	}
	return metadata.AppendToOutgoingContext(ctx, kv...)
}

func unaryMetadata() grpc.UnaryClientInterceptor {
	return func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoker grpc.UnaryInvoker, opts ...grpc.CallOption) error {
		return invoker(outgoing(ctx), method, req, reply, cc, opts...)
	}
}

func streamMetadata() grpc.StreamClientInterceptor {
	return func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, streamer grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
		return streamer(outgoing(ctx), desc, cc, method, opts...)
	}
}
