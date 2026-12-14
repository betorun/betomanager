package bisonet

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ── Certificat de service, renouvelé par l'API (ADR 0014 de Bisonet) ─────
//
// Le premier certificat est posé à la main (cert_file, key_file, en lecture
// seule) ; les suivants sont obtenus par RenewServiceCertificate et écrits
// dans bisonet.renew_dir (volume inscriptible, partagé par les processus
// qui ont la même identité). Chaque processus garde le certificat valide qui
// finit le plus tard, et relit le dossier : celui qui renouvelle bascule,
// les autres suivent.

// CertSource : certificat client courant, remplaçable sans couper les
// connexions établies (tls.Config.GetClientCertificate).
type CertSource struct {
	certFile, keyFile, dir string
	now                    func() time.Time

	mu   sync.RWMutex
	cur  *tls.Certificate
	leaf *x509.Certificate
}

var (
	sourcesMu sync.Mutex
	sources   = map[string]*CertSource{}
)

// sharedCertSource : une source par certificat configuré et par processus
// (plusieurs connexions au control, un seul renouvellement).
func sharedCertSource(certFile, keyFile, dir string) (*CertSource, error) {
	key := certFile + "\x00" + keyFile + "\x00" + dir
	sourcesMu.Lock()
	defer sourcesMu.Unlock()
	if s, ok := sources[key]; ok {
		return s, nil
	}
	s := &CertSource{certFile: certFile, keyFile: keyFile, dir: dir, now: time.Now}
	if _, err := s.Reload(); err != nil {
		return nil, err
	}
	sources[key] = s
	return s, nil
}

// serviceNameRe : identité SPIFFE d'un service Bisonet
// (spiffe://<domaine>/service/<nom>).
var serviceNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)

// ServiceName : nom du service dans le certificat courant (« bisocloud »,
// « bisocloud-ops ») ; nom des fichiers du dossier de renouvellement.
func (s *CertSource) ServiceName() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return serviceName(s.leaf)
}

func serviceName(leaf *x509.Certificate) string {
	if leaf == nil {
		return ""
	}
	for _, u := range leaf.URIs {
		if u.Scheme != "spiffe" {
			continue
		}
		if name, ok := strings.CutPrefix(u.Path, "/service/"); ok && serviceNameRe.MatchString(name) {
			return name
		}
	}
	return ""
}

// Leaf : certificat courant (copie du pointeur, ne pas modifier).
func (s *CertSource) Leaf() *x509.Certificate {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.leaf
}

// GetClientCertificate : pour tls.Config.
func (s *CertSource) GetClientCertificate(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.cur, nil
}

// renewedPaths : fichiers du certificat renouvelé de ce service.
func (s *CertSource) renewedPaths(name string) (cert, key string) {
	return filepath.Join(s.dir, name+".crt"), filepath.Join(s.dir, name+".key")
}

// Reload : relit le certificat configuré et, s'il existe, le certificat
// renouvelé du même service ; garde, avec le courant, celui qui est valide
// et finit le plus tard. Rend true si le certificat courant a changé.
func (s *CertSource) Reload() (bool, error) {
	var cands []*tls.Certificate
	base, err := loadPair(s.certFile, s.keyFile)
	switch {
	case err == nil:
		cands = append(cands, base)
	case s.Leaf() == nil:
		return false, err
	}
	// Le certificat posé à la main peut avoir été retiré après un
	// renouvellement : le nom vient alors du courant.
	name := s.ServiceName()
	if base != nil {
		name = serviceName(base.Leaf)
	}
	if s.dir != "" && name != "" {
		cf, kf := s.renewedPaths(name)
		if renewed, err := loadPair(cf, kf); err == nil && serviceName(renewed.Leaf) == name {
			cands = append(cands, renewed)
		}
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var best *tls.Certificate
	if s.cur != nil && better(s.leaf, nil, now) {
		best = s.cur
	}
	for _, c := range cands {
		if better(c.Leaf, best, now) {
			best = c
		}
	}
	if best == nil {
		if s.cur != nil {
			// Rien de valide : on garde le courant, le control dira pourquoi.
			return false, errors.New("bisonet: no valid client certificate")
		}
		best = cands[0]
	}
	if best == s.cur || (s.leaf != nil && best.Leaf.Equal(s.leaf)) {
		return false, nil
	}
	s.cur, s.leaf = best, best.Leaf
	return true, nil
}

// better : leaf est valide maintenant et finit après cur (ou cur n'est
// plus valide).
func better(leaf *x509.Certificate, cur *tls.Certificate, now time.Time) bool {
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return false
	}
	if cur == nil || cur.Leaf == nil || !now.Before(cur.Leaf.NotAfter) {
		return true
	}
	return leaf.NotAfter.After(cur.Leaf.NotAfter)
}

func loadPair(certFile, keyFile string) (*tls.Certificate, error) {
	c, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("bisonet: load client certificate: %w", err)
	}
	if c.Leaf == nil {
		if c.Leaf, err = x509.ParseCertificate(c.Certificate[0]); err != nil {
			return nil, fmt.Errorf("bisonet: parse client certificate: %w", err)
		}
	}
	return &c, nil
}

// Install : écrit le certificat renouvelé (clé d'abord, puis la chaîne,
// chacun par fichier temporaire et rename, droits 0600), puis bascule. Une
// erreur d'écriture est rendue après la bascule (certificat gardé en
// mémoire jusqu'à l'arrêt du processus) ; une chaîne qui ne va pas avec la
// clé, ou d'une autre identité, ne bascule pas.
func (s *CertSource) Install(keyPEM, chainPEM []byte) error {
	if s.dir == "" {
		return errors.New("bisonet: renew_dir is not set")
	}
	pair, err := tls.X509KeyPair(chainPEM, keyPEM)
	if err != nil {
		return unusableError{"it does not match its key: " + err.Error()}
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return unusableError{err.Error()}
	}
	name := serviceName(leaf)
	if name == "" || name != s.ServiceName() {
		return unusableError{fmt.Sprintf("it is for %q, not %q", name, s.ServiceName())}
	}
	pair.Leaf = leaf
	cf, kf := s.renewedPaths(name)
	werr := writeAtomic(kf, keyPEM)
	if werr == nil {
		werr = writeAtomic(cf, chainPEM)
	}
	// Bascule même si l'écriture a échoué : le control ne redonne jamais un
	// certificat pour le même, et l'ancien n'est plus accepté que 24 h.
	s.mu.Lock()
	s.cur, s.leaf = &pair, leaf
	s.mu.Unlock()
	return werr
}

// unusableError : certificat renouvelé refusé avant la bascule (clé
// différente, autre identité, illisible). Journal seulement.
type unusableError struct{ detail string }

func (e unusableError) Error() string { return "bisonet: renewed certificate is unusable: " + e.detail }

// IsUnusableCertificate : l'erreur d'Install vient d'un certificat refusé
// avant la bascule (et non d'une écriture ratée).
func IsUnusableCertificate(err error) bool {
	var u unusableError
	return errors.As(err, &u)
}

func writeAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return fmt.Errorf("bisonet: write %s: %w", path, err)
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("bisonet: write %s: %w", path, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("bisonet: write %s: %w", path, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("bisonet: write %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("bisonet: write %s: %w", path, err)
	}
	if err := os.Rename(name, path); err != nil {
		return fmt.Errorf("bisonet: write %s: %w", path, err)
	}
	return nil
}
