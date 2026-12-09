package bisonet

import (
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fromGRPC : erreur du control traduite pour l'API. Le message du control
// est gardé quand il parle de la demande de la personne (règles invalides,
// machine introuvable, étiquette non permise) : il est déjà dans sa langue
// (accept-language, ADR 0003 de Bisonet). Le reste est remplacé par un
// message générique, sans détail interne.
func fromGRPC(err error) error {
	st, ok := status.FromError(err)
	if !ok {
		return betoerrors.Wrap(err, betoerrors.CodeInternal, "Bisonet request failed")
	}
	msg := st.Message()
	switch st.Code() {
	case codes.InvalidArgument, codes.OutOfRange:
		return betoerrors.New(betoerrors.CodeInvalidInput, msg)
	case codes.NotFound:
		return betoerrors.New(betoerrors.CodeNotFound, msg)
	case codes.AlreadyExists, codes.Aborted:
		return betoerrors.New(betoerrors.CodeConflict, msg)
	case codes.FailedPrecondition, codes.ResourceExhausted:
		return betoerrors.New(betoerrors.CodeUnprocessable, msg)
	case codes.PermissionDenied:
		return betoerrors.New(betoerrors.CodeForbidden, msg)
	case codes.DeadlineExceeded, codes.Canceled:
		return betoerrors.Wrap(err, betoerrors.CodeTimeout, "Bisonet did not answer in time")
	case codes.Unimplemented:
		return betoerrors.Wrap(err, betoerrors.CodeNotImplemented, "not available yet in Bisonet")
	case codes.Unavailable:
		return betoerrors.Wrap(err, betoerrors.CodeServiceUnavailable, "Bisonet is unavailable, try again in a moment")
	default:
		// Unauthenticated : certificat de service refusé, pas l'affaire de la personne.
		return betoerrors.Wrap(err, betoerrors.CodeInternal, "Bisonet request failed")
	}
}
