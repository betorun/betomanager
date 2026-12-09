// Package mail : envoi des emails transactionnels de betorun (vérification
// d'adresse, mot de passe oublié…). Ils partent au nom de betorun : jamais
// de l'annuaire d'identité (docs/architecture/auth.md §7).
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// Message : email à envoyer, en texte et en HTML.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
	// Unsubscribe : URL de désabonnement en un clic (RFC 8058) ; vide : aucune.
	Unsubscribe string
	// FromName : nom d'expéditeur de ce message (« Bisonet » pour les
	// e-mails de l'application Bisonet) ; l'adresse reste celle de la
	// configuration (réputation du domaine d'envoi). Vide : mail.from_name.
	FromName string `json:",omitempty"`
	// ReplyTo : adresse de réponse (support, propriétaire…) ; vide : l'expéditeur.
	ReplyTo string `json:",omitempty"`
	// Attachments : pièces jointes (factures PDF…).
	Attachments []Attachment `json:",omitempty"`
}

// Attachment : pièce jointe ; Data voyage en base64 dans la file d'envoi.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// MaxAttachmentsBytes : taille totale des pièces jointes d'un message (la
// file les garde en mémoire Redis le temps de l'envoi).
const MaxAttachmentsBytes = 5 << 20

// Message invalide : réessayer ne servirait à rien (IsInvalid).
var (
	ErrInvalidMessage    = errors.New("mail: invalid message")
	ErrInvalidAttachment = errors.New("mail: invalid attachment")
	ErrInvalidReplyTo    = errors.New("mail: invalid reply-to address")
)

// IsInvalid : le message lui-même est refusé (en-tête, pièce jointe).
func IsInvalid(err error) bool {
	return errors.Is(err, ErrInvalidMessage) || errors.Is(err, ErrInvalidAttachment) || errors.Is(err, ErrInvalidReplyTo)
}

// Sender : envoi d'un email.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// Config : serveur SMTP. Port 465 : TLS direct ; sinon STARTTLS dès que le
// serveur le propose (exigé si RequireTLS).
type Config struct {
	Host       string
	Port       int
	User       string
	Password   string
	FromEmail  string
	FromName   string
	RequireTLS bool
	Timeout    time.Duration
}

// SMTP : envoi par un serveur SMTP.
type SMTP struct {
	cfg  Config
	from mail.Address
}

func NewSMTP(cfg Config) (*SMTP, error) {
	if cfg.Host == "" || cfg.Port == 0 || cfg.FromEmail == "" {
		return nil, errors.New("mail: smtp host, port and sender are required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	return &SMTP{cfg: cfg, from: mail.Address{Name: cfg.FromName, Address: cfg.FromEmail}}, nil
}

func (s *SMTP) Send(ctx context.Context, m Message) error {
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return fmt.Errorf("mail: recipient: %w", err)
	}
	body, err := s.compose(to, m)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(s.cfg.Host, strconv.Itoa(s.cfg.Port))
	dialer := &net.Dialer{Timeout: s.cfg.Timeout}
	var conn net.Conn
	if s.cfg.Port == 465 {
		tlsDialer := &tls.Dialer{NetDialer: dialer, Config: &tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mail: connect: %w", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(s.cfg.Timeout))
	}
	// Annulation du contexte : la connexion est fermée, l'échange s'arrête
	// (sans cela, un serveur muet bloquait jusqu'à l'échéance).
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("mail: smtp: %w", err)
	}
	defer c.Close()
	if s.cfg.Port != 465 {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: s.cfg.Host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		} else if s.cfg.RequireTLS {
			return errors.New("mail: server does not offer STARTTLS")
		}
	}
	if s.cfg.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.cfg.User, s.cfg.Password, s.cfg.Host)); err != nil {
			return fmt.Errorf("mail: auth: %w", err)
		}
	}
	if err := c.Mail(s.from.Address); err != nil {
		return fmt.Errorf("mail: from: %w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return fmt.Errorf("mail: rcpt: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("mail: data: %w", err)
	}
	if _, err := w.Write(body); err != nil {
		return fmt.Errorf("mail: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("mail: send: %w", err)
	}
	return c.Quit()
}

// fromFor : expéditeur du message ; un nom propre au message s'il est
// présentable (une ligne, 64 caractères au plus), sinon celui par défaut.
func (s *SMTP) fromFor(m Message) *mail.Address {
	name := strings.TrimSpace(m.FromName)
	if name == "" || len([]rune(name)) > 64 || strings.ContainsAny(name, "\r\n<>\"") {
		return &s.from
	}
	return &mail.Address{Name: name, Address: s.from.Address}
}

// compose : message MIME multipart/alternative (texte puis HTML).
func (s *SMTP) compose(to *mail.Address, m Message) ([]byte, error) {
	boundary, err := randomBoundary()
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	header := func(k, v string) { fmt.Fprintf(&b, "%s: %s\r\n", k, v) }
	header("From", s.fromFor(m).String())
	header("To", to.String())
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", time.Now().UTC().Format(time.RFC1123Z))
	header("Message-ID", fmt.Sprintf("<%s@%s>", boundary[:24], domainOf(s.from.Address)))
	if m.Unsubscribe != "" && !strings.ContainsAny(m.Unsubscribe, "\r\n<>") {
		header("List-Unsubscribe", "<"+m.Unsubscribe+">")
		header("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
	}
	if m.ReplyTo != "" {
		rt, err := mail.ParseAddress(m.ReplyTo)
		if err != nil {
			return nil, ErrInvalidReplyTo
		}
		header("Reply-To", rt.String())
	}
	header("MIME-Version", "1.0")
	alt := boundary
	if len(m.Attachments) > 0 {
		// multipart/mixed : le corps (alternative texte/HTML), puis les pièces.
		alt = boundary + "-alt"
		header("Content-Type", `multipart/mixed; boundary="`+boundary+`"`)
		b.WriteString("\r\n")
		fmt.Fprintf(&b, "--%s\r\nContent-Type: multipart/alternative; boundary=\"%s\"\r\n\r\n", boundary, alt)
	} else {
		header("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
		b.WriteString("\r\n")
	}
	for _, part := range []struct{ kind, content string }{{"text/plain", m.Text}, {"text/html", m.HTML}} {
		if part.content == "" {
			continue
		}
		fmt.Fprintf(&b, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n",
			alt, part.kind)
		qp := quotedprintable.NewWriter(&b)
		if _, err := qp.Write([]byte(part.content)); err != nil {
			return nil, err
		}
		if err := qp.Close(); err != nil {
			return nil, err
		}
		b.WriteString("\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", alt)
	if len(m.Attachments) == 0 {
		return b.Bytes(), nil
	}
	total := 0
	for _, a := range m.Attachments {
		total += len(a.Data)
		if a.Filename == "" || len(a.Data) == 0 || strings.ContainsAny(a.Filename, "\r\n\"") || total > MaxAttachmentsBytes {
			return nil, ErrInvalidAttachment
		}
		ct := a.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		if _, _, err := mime.ParseMediaType(ct); err != nil {
			return nil, ErrInvalidAttachment
		}
		fmt.Fprintf(&b, "\r\n--%s\r\nContent-Type: %s\r\nContent-Disposition: %s\r\nContent-Transfer-Encoding: base64\r\n\r\n",
			boundary, ct, mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
		enc := base64.StdEncoding.EncodeToString(a.Data)
		for len(enc) > 76 {
			b.WriteString(enc[:76] + "\r\n")
			enc = enc[76:]
		}
		b.WriteString(enc + "\r\n")
	}
	fmt.Fprintf(&b, "--%s--\r\n", boundary)
	return b.Bytes(), nil
}

func randomBoundary() (string, error) {
	r := make([]byte, 16)
	if _, err := rand.Read(r); err != nil {
		return "", err
	}
	return "btr-" + hex.EncodeToString(r), nil
}

func domainOf(addr string) string {
	if i := strings.LastIndexByte(addr, '@'); i >= 0 {
		return addr[i+1:]
	}
	return "betorun"
}
