package bisonet

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/thekrauss/kubemanager/internal/core/configs"
)

// clientPair : certificat client et clé de test, écrits dans dir.
func clientPair(t *testing.T, dir string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "bisocloud"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	require.NoError(t, err)
	kder, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)
	cert, keyFile := filepath.Join(dir, "c.crt"), filepath.Join(dir, "c.key")
	require.NoError(t, os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	require.NoError(t, os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600))
	return cert, keyFile
}

func TestTransportCredentials(t *testing.T) {
	dir := t.TempDir()
	cert, key := clientPair(t, dir)

	// Production (ADR 0014 de Bisonet) : control en certificat public, pas d'AC fournie.
	_, _, err := transportCredentials(configs.BisonetConfig{CertFile: cert, KeyFile: key}, "control.bisonet.example.com:8443")
	require.NoError(t, err, "ca_file vide : autorités du système")

	// AC privée (dev, essais) : toujours lue.
	_, _, err = transportCredentials(configs.BisonetConfig{CAFile: cert, CertFile: cert, KeyFile: key}, "127.0.0.1:18443")
	require.NoError(t, err)
	_, _, err = transportCredentials(configs.BisonetConfig{CAFile: filepath.Join(dir, "absent.crt"), CertFile: cert, KeyFile: key}, "x:1")
	require.Error(t, err, "AC illisible refusée")

	// Le certificat client reste obligatoire (mTLS).
	_, _, err = transportCredentials(configs.BisonetConfig{CertFile: cert}, "x:1")
	require.Error(t, err)
}

// DialPlatform : certificat du back-office s'il est donné, celui de la
// console sinon (fichiers absents : l'erreur nomme celui qui est lu).
func TestDialPlatformCertificate(t *testing.T) {
	cfg := configs.BisonetConfig{Endpoint: "control.test:8443", CertFile: "/nope/console.crt", KeyFile: "/nope/console.key"}
	if _, err := DialPlatform(cfg); err == nil {
		t.Fatal("certificat absent accepté")
	}
	cfg.PlatformCertFile, cfg.PlatformKeyFile = "/nope/ops.crt", "/nope/ops.key"
	_, err := DialPlatform(cfg)
	if err == nil || !strings.Contains(err.Error(), "ops.crt") {
		t.Fatalf("certificat du back-office non lu : %v", err)
	}
	if _, err := Dial(cfg); err == nil || !strings.Contains(err.Error(), "console.crt") {
		t.Fatalf("la console lit son propre certificat : %v", err)
	}
}
