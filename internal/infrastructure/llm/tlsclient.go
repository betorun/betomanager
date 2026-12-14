package llm

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"os"
)

// HTTPClientWithCA : client HTTP qui ne fait confiance qu'aux autorités du
// fichier PEM caFile. Sert à joindre la passerelle Bisonet vers les modèles
// (ADR 0023 de Bisonet), dont le certificat est signé par la racine Bisonet
// (/etc/bisonet/root.crt sur une machine où tourne l'agent).
func HTTPClientWithCA(caFile string) (*http.Client, error) {
	pem, err := os.ReadFile(caFile) //nolint:gosec // chemin de la configuration
	if err != nil {
		return nil, fmt.Errorf("llm: autorité %s : %w", caFile, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("llm: autorité " + caFile + " : aucun certificat PEM")
	}
	t, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return nil, errors.New("llm: transport HTTP inattendu")
	}
	t = t.Clone()
	t.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	return &http.Client{Transport: t}, nil
}
