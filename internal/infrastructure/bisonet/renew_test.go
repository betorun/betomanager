package bisonet

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// testCA : AC émettrice de test, certificats SPIFFE de service.
type testCA struct {
	key    *ecdsa.PrivateKey
	cert   *x509.Certificate
	serial int64
}

func newTestCA(t *testing.T) *testCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "issuer"},
		NotBefore: time.Now().Add(-24 * time.Hour), NotAfter: time.Now().Add(365 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	return &testCA{key: key, cert: cert, serial: 10}
}

// issue : chaîne PEM (certificat puis AC) pour pub, service name.
func (ca *testCA) issue(t *testing.T, pub any, name string, from, to time.Time) []byte {
	t.Helper()
	ca.serial++
	u, _ := url.Parse("spiffe://bisonet.test/service/" + name)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(ca.serial), Subject: pkix.Name{CommonName: name}, URIs: []*url.URL{u},
		NotBefore: from, NotAfter: to, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tpl, ca.cert, pub, ca.key)
	require.NoError(t, err)
	return append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})...)
}

// pair : clé et certificat écrits dans dir/<file>.{crt,key}.
func (ca *testCA) pair(t *testing.T, dir, file, name string, from, to time.Time) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	kder, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	cf, kf := filepath.Join(dir, file+".crt"), filepath.Join(dir, file+".key")
	require.NoError(t, os.WriteFile(cf, ca.issue(t, &key.PublicKey, name, from, to), 0o600))
	require.NoError(t, os.WriteFile(kf, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kder}), 0o600))
	return cf, kf
}

// fakeRenewer : control de test ; signe la CSR reçue, une fois par certificat.
type fakeRenewer struct {
	t     *testing.T
	ca    *testCA
	name  string
	life  time.Duration
	calls int
	err   error
}

func (f *fakeRenewer) RenewServiceCertificate(_ context.Context, in *bisonetv2.RenewServiceCertificateRequest, _ ...grpc.CallOption) (*bisonetv2.CertificateResponse, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	csr, err := x509.ParseCertificateRequest(in.GetCertificateRequest())
	require.NoError(f.t, err)
	require.NoError(f.t, csr.CheckSignature())
	now := time.Now()
	return &bisonetv2.CertificateResponse{CertificateChain: f.ca.issue(f.t, csr.PublicKey, f.name, now.Add(-time.Minute), now.Add(f.life)),
		SerialNumber: "renewed"}, nil
}

type logs struct{ alerts, infos []string }

func (l *logs) alert(msg string, _ ...any) { l.alerts = append(l.alerts, msg) }
func (l *logs) info(msg string, _ ...any)  { l.infos = append(l.infos, msg) }

func freeLock(ctx context.Context, _ string) (context.Context, func(), bool, error) {
	return ctx, func() {}, true, nil
}

func newSource(t *testing.T, cf, kf, dir string) *CertSource {
	t.Helper()
	s := &CertSource{certFile: cf, keyFile: kf, dir: dir, now: time.Now}
	_, err := s.Reload()
	require.NoError(t, err)
	return s
}

func TestDue(t *testing.T) {
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	leaf := &x509.Certificate{NotBefore: from, NotAfter: from.Add(90 * 24 * time.Hour)}
	assert.False(t, Due(leaf, from.Add(59*24*time.Hour)))
	assert.True(t, Due(leaf, from.Add(60*24*time.Hour)), "deux tiers de 90 jours")
	assert.False(t, Due(nil, from))
}

// Renouvellement complet : la clé et la chaîne sont écrites (0600), la
// source bascule, un autre processus de même identité suit à la relecture.
func TestRenewerRenews(t *testing.T) {
	ca := newTestCA(t)
	manual, renewDir := t.TempDir(), t.TempDir()
	now := time.Now()
	cf, kf := ca.pair(t, manual, "bisocloud", "bisocloud", now.Add(-70*24*time.Hour), now.Add(20*24*time.Hour))
	src := newSource(t, cf, kf, renewDir)
	other := newSource(t, cf, kf, renewDir)
	old := src.Leaf()

	ctrl := &fakeRenewer{t: t, ca: ca, name: "bisocloud", life: 90 * 24 * time.Hour}
	l := &logs{}
	r := &Renewer{Source: src, Crypto: ctrl, Lock: freeLock, Alert: l.alert, Info: l.info}
	require.NoError(t, r.Tick(context.Background()))
	assert.Equal(t, 1, ctrl.calls)
	assert.Empty(t, l.alerts)
	assert.False(t, src.Leaf().Equal(old), "bascule tout de suite")
	assert.Equal(t, "bisocloud", src.ServiceName())
	got, err := src.GetClientCertificate(nil)
	require.NoError(t, err)
	assert.Len(t, got.Certificate, 2, "toute la chaîne est présentée")
	for _, f := range []string{"bisocloud.crt", "bisocloud.key"} {
		st, err := os.Stat(filepath.Join(renewDir, f))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o600), st.Mode().Perm(), f)
	}

	// Plus dû : pas de second appel.
	require.NoError(t, r.Tick(context.Background()))
	assert.Equal(t, 1, ctrl.calls)

	// L'autre processus relit le dossier et prend le nouveau.
	changed, err := other.Reload()
	require.NoError(t, err)
	assert.True(t, changed)
	assert.True(t, other.Leaf().Equal(src.Leaf()))

	// Redémarrage : le certificat posé à la main est plus ancien, le
	// renouvelé est gardé.
	restarted := newSource(t, cf, kf, renewDir)
	assert.True(t, restarted.Leaf().Equal(src.Leaf()))
}

// Pas encore dû, verrou tenu ailleurs : aucun appel.
func TestRenewerWaits(t *testing.T) {
	ca := newTestCA(t)
	dir := t.TempDir()
	now := time.Now()
	cf, kf := ca.pair(t, dir, "c", "bisocloud", now.Add(-10*24*time.Hour), now.Add(80*24*time.Hour))
	ctrl := &fakeRenewer{t: t, ca: ca, name: "bisocloud", life: time.Hour}
	r := &Renewer{Source: newSource(t, cf, kf, t.TempDir()), Crypto: ctrl, Lock: freeLock}
	require.NoError(t, r.Tick(context.Background()))
	assert.Zero(t, ctrl.calls, "avant les deux tiers")

	cf, kf = ca.pair(t, dir, "d", "bisocloud", now.Add(-70*24*time.Hour), now.Add(20*24*time.Hour))
	r.Source = newSource(t, cf, kf, t.TempDir())
	r.Lock = func(ctx context.Context, _ string) (context.Context, func(), bool, error) {
		return nil, nil, false, nil
	}
	require.NoError(t, r.Tick(context.Background()))
	assert.Zero(t, ctrl.calls, "un autre processus renouvelle")
}

// ALREADY_EXISTS : alerte (vol possible), jamais redemandé ;
// FAILED_PRECONDITION : réessayé plus tard, sans alerte.
func TestRenewerRefusals(t *testing.T) {
	ca := newTestCA(t)
	now := time.Now()
	cf, kf := ca.pair(t, t.TempDir(), "c", "bisocloud", now.Add(-70*24*time.Hour), now.Add(20*24*time.Hour))
	ctrl := &fakeRenewer{t: t, ca: ca, name: "bisocloud", err: status.Error(codes.FailedPrecondition, "too early")}
	l := &logs{}
	r := &Renewer{Source: newSource(t, cf, kf, t.TempDir()), Crypto: ctrl, Lock: freeLock, Alert: l.alert, Info: l.info}
	require.Error(t, r.Tick(context.Background()))
	assert.Empty(t, l.alerts)

	ctrl.err = status.Error(codes.AlreadyExists, "already renewed")
	require.NoError(t, r.Tick(context.Background()))
	require.Len(t, l.alerts, 1)
	assert.Contains(t, l.alerts[0], "possible key theft")
	require.NoError(t, r.Tick(context.Background()))
	assert.Equal(t, 2, ctrl.calls, "pas de nouvel essai pour ce certificat")
	assert.Len(t, l.alerts, 1)
}

// Écriture impossible : alerte, mais le nouveau certificat sert déjà
// (l'ancien n'est plus accepté que 24 h).
func TestRenewerWriteFailure(t *testing.T) {
	ca := newTestCA(t)
	now := time.Now()
	cf, kf := ca.pair(t, t.TempDir(), "c", "bisocloud", now.Add(-70*24*time.Hour), now.Add(20*24*time.Hour))
	src := newSource(t, cf, kf, filepath.Join(t.TempDir(), "absent"))
	old := src.Leaf()
	l := &logs{}
	r := &Renewer{Source: src, Crypto: &fakeRenewer{t: t, ca: ca, name: "bisocloud", life: 90 * 24 * time.Hour}, Lock: freeLock, Alert: l.alert}
	require.NoError(t, r.Tick(context.Background()))
	require.Len(t, l.alerts, 1)
	assert.Contains(t, l.alerts[0], "could not be saved")
	assert.False(t, src.Leaf().Equal(old))
}

// Une chaîne d'une autre identité n'est jamais installée ; un certificat
// renouvelé d'une autre identité dans le dossier est ignoré.
func TestCertSourceIdentity(t *testing.T) {
	ca := newTestCA(t)
	now := time.Now()
	cf, kf := ca.pair(t, t.TempDir(), "c", "bisocloud", now.Add(-time.Hour), now.Add(24*time.Hour))
	dir := t.TempDir()
	src := newSource(t, cf, kf, dir)
	l := &logs{}
	r := &Renewer{Source: src, Crypto: &fakeRenewer{t: t, ca: ca, name: "bisocloud-ops", life: 48 * time.Hour}, Lock: freeLock, Alert: l.alert,
		Now: func() time.Time { return now.Add(20 * time.Hour) }}
	require.NoError(t, r.Tick(context.Background()))
	assert.Equal(t, "bisocloud", src.ServiceName(), "identité inchangée")
	require.Len(t, l.alerts, 1)
	assert.Contains(t, l.alerts[0], "unusable")

	// Fichier renouvelé posé au nom d'un autre service : ignoré.
	ocf, okf := ca.pair(t, t.TempDir(), "x", "bisocloud-ops", now.Add(-time.Hour), now.Add(72*time.Hour))
	raw, _ := os.ReadFile(ocf)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bisocloud.crt"), raw, 0o600))
	raw, _ = os.ReadFile(okf)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bisocloud.key"), raw, 0o600))
	changed, err := src.Reload()
	require.NoError(t, err)
	assert.False(t, changed)
}
