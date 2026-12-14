package bisonet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// RenewEvery : vérification de l'échéance (le renouvellement tombe aux deux
// tiers de la validité : 60 jours pour 90 ; un retard de quelques minutes
// est sans effet).
const RenewEvery = 10 * time.Minute

// ServiceRenewer : appel de renouvellement du control.
type ServiceRenewer interface {
	RenewServiceCertificate(ctx context.Context, in *bisonetv2.RenewServiceCertificateRequest, opts ...grpc.CallOption) (*bisonetv2.CertificateResponse, error)
}

// LockFunc : verrou entre processus (PostgreSQL) ; ok faux : un autre
// processus le tient.
type LockFunc func(ctx context.Context, key string) (locked context.Context, release func(), ok bool, err error)

// Renewer : renouvelle le certificat de service d'une source aux deux tiers
// de sa validité (ADR 0014 de Bisonet). Un seul processus par identité
// renouvelle (Lock) ; les autres relisent le dossier et suivent.
type Renewer struct {
	Source *CertSource
	Crypto ServiceRenewer
	Lock   LockFunc
	// Alert : à surveiller (vol possible du certificat, écriture
	// impossible) ; Info : déroulé normal.
	Alert func(msg string, kv ...any)
	Info  func(msg string, kv ...any)
	Now   func() time.Time

	mu sync.Mutex
	// refused : certificats déjà renouvelés selon le control
	// (ALREADY_EXISTS) : jamais redemandés.
	refused map[string]bool
}

// Due : le certificat a passé les deux tiers de sa validité.
func Due(leaf *x509.Certificate, now time.Time) bool {
	if leaf == nil {
		return false
	}
	life := leaf.NotAfter.Sub(leaf.NotBefore)
	return !now.Before(leaf.NotBefore.Add(life * 2 / 3))
}

// Run : vérifie tout de suite, puis toutes les every.
func (r *Renewer) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := r.Tick(ctx); err != nil && ctx.Err() == nil {
			r.info("bisonet certificate renewal will retry", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick : relit le dossier ; renouvelle si l'échéance est passée et que ce
// processus prend le verrou.
func (r *Renewer) Tick(ctx context.Context) error {
	if changed, err := r.Source.Reload(); err != nil {
		return err
	} else if changed {
		r.info("bisonet client certificate reloaded", "service", r.Source.ServiceName(), "expires_at", r.Source.Leaf().NotAfter)
	}
	leaf := r.Source.Leaf()
	if !Due(leaf, r.now()) || r.wasRefused(leaf) {
		return nil
	}
	name := r.Source.ServiceName()
	if name == "" {
		return errors.New("bisonet: client certificate has no service identity")
	}
	if r.Lock != nil {
		locked, release, ok, err := r.Lock(ctx, "bisonet-cert-renew:"+name)
		if err != nil || !ok {
			return err
		}
		defer release()
		ctx = locked
		// Un autre processus a pu renouveler juste avant.
		if _, err := r.Source.Reload(); err != nil {
			return err
		}
		if leaf = r.Source.Leaf(); !Due(leaf, r.now()) || r.wasRefused(leaf) {
			return nil
		}
	}
	return r.renew(ctx, name, leaf)
}

func (r *Renewer) renew(ctx context.Context, name string, leaf *x509.Certificate) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return fmt.Errorf("bisonet: generate key: %w", err)
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{}, key)
	if err != nil {
		return fmt.Errorf("bisonet: certificate request: %w", err)
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := r.Crypto.RenewServiceCertificate(callCtx, &bisonetv2.RenewServiceCertificateRequest{CertificateRequest: csr})
	switch status.Code(err) {
	case codes.OK:
	case codes.AlreadyExists:
		// Ce certificat a déjà servi à un renouvellement que nous n'avons
		// pas : quelqu'un d'autre détient peut-être sa clé.
		r.refuse(leaf)
		r.alert("bisonet service certificate was already renewed by someone else: possible key theft, issue a new certificate by hand and revoke this one",
			"service", name, "serial", leaf.SerialNumber.Text(16))
		return nil
	case codes.FailedPrecondition:
		return fmt.Errorf("bisonet: renewal refused for now: %w", err)
	default:
		return fmt.Errorf("bisonet: renew certificate: %w", err)
	}
	chain, err := chainPEM(resp)
	if err != nil {
		r.alert("bisonet renewed certificate unusable: the current one stays accepted 24 h after renewal, then a certificate must be issued by hand",
			"service", name, "error", err)
		return nil
	}
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("bisonet: encode key: %w", err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder})
	if err := r.Source.Install(keyPEM, chain); IsUnusableCertificate(err) {
		r.alert("bisonet renewed certificate unusable: the current one stays accepted 24 h after renewal, then a certificate must be issued by hand",
			"service", name, "error", err)
		return nil
	} else if err != nil {
		r.alert("bisonet renewed certificate could not be saved: in use until this process stops, the previous one stays accepted 24 h",
			"service", name, "error", err)
		return nil
	}
	r.info("bisonet service certificate renewed", "service", name, "serial", resp.GetSerialNumber(),
		"expires_at", resp.GetExpiresAt().AsTime())
	return nil
}

// chainPEM : chaîne rendue (certificat puis AC émettrice) ; à défaut, le
// certificat seul, en PEM.
func chainPEM(resp *bisonetv2.CertificateResponse) ([]byte, error) {
	if c := resp.GetCertificateChain(); len(c) > 0 {
		return c, nil
	}
	raw := resp.GetCertificatePemOrDer()
	if len(raw) == 0 {
		return nil, errors.New("empty certificate")
	}
	if b, _ := pem.Decode(raw); b != nil {
		return raw, nil
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), nil
}

func (r *Renewer) wasRefused(leaf *x509.Certificate) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.refused[leaf.SerialNumber.String()]
}

func (r *Renewer) refuse(leaf *x509.Certificate) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.refused == nil {
		r.refused = map[string]bool{}
	}
	r.refused[leaf.SerialNumber.String()] = true
}

func (r *Renewer) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Renewer) alert(msg string, kv ...any) {
	if r.Alert != nil {
		r.Alert(msg, kv...)
	}
}

func (r *Renewer) info(msg string, kv ...any) {
	if r.Info != nil {
		r.Info(msg, kv...)
	}
}
