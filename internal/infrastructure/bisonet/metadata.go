package bisonet

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"

	"github.com/thekrauss/kubemanager/internal/core/i18n"
)

// Métadonnées lues par Bisonet (ADR 0002 §7 et ADR 0003 de Bisonet).
const (
	// ActingUserHeader : personne pour qui Bisocloud appelle AdminService
	// (« user:<uuid> », identifiant interne) ; Bisonet l'inscrit à l'audit et
	// refuse un appel AdminService qui ne la porte pas.
	ActingUserHeader = "x-bisonet-acting-user"
	// LanguageHeader : langue des messages d'erreur renvoyés.
	LanguageHeader = "accept-language"
)

type actingUserKey struct{}

// WithActingUser : les appels faits avec ce contexte le sont pour user.
// Obligatoire pour AdminService ; jamais pour CloudSyncService (appels de
// la plateforme). L'autorisation de user est vérifiée par Bisocloud avant
// l'appel : Bisonet ne connaît pas les rôles.
func WithActingUser(ctx context.Context, user uuid.UUID) context.Context {
	return context.WithValue(ctx, actingUserKey{}, user)
}

// outgoing : métadonnées à joindre à un appel d'après le contexte. La
// langue n'est transmise que si la requête en a posé une (console) : un
// worker laisse Bisonet appliquer sa langue par défaut, la même.
func outgoing(ctx context.Context) context.Context {
	var kv []string
	if u, ok := ctx.Value(actingUserKey{}).(uuid.UUID); ok && u != uuid.Nil {
		kv = append(kv, ActingUserHeader, "user:"+u.String())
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
