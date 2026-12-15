package bisonet

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	betoerrors "github.com/thekrauss/beto-shared/pkg/errors"

	"github.com/thekrauss/kubemanager/internal/core/httpheader"
	"github.com/thekrauss/kubemanager/internal/iam/sts"
	"github.com/thekrauss/kubemanager/internal/middleware/security"
)

// ── Connexion d'un appareil par le navigateur (lot 5 de Bisonet) ──────────
//
// `sudo bisonet up` sans clé : l'agent demande un code (RFC 8628), affiche le
// lien vers la console Bisonet, puis sonde. La personne connectée voit
// l'appareil (nom, système, adresse d'origine) et donne son accord pour une
// organisation : l'agent reçoit alors un jeton d'inscription Bisonet de
// 5 minutes (aud=bisonet, ADR 0002), jamais une session Bisorun. Ce n'est
// donc pas /identity/device, qui ouvre une session complète de la CLI.

const (
	deviceTTL      = 10 * time.Minute
	deviceInterval = 5 * time.Second
	// deviceStartsPerIP : demandes de code par adresse et par heure.
	deviceStartsPerIP = 20
	// deviceLookupsPerUser : codes lus ou validés par personne et par heure
	// (8 lettres sur 20 : ~2,6e10 codes, la devinette reste vaine).
	deviceLookupsPerUser = 60
	userCodeLength       = 8
	// userCodeAlphabet : sans voyelles ni caractères ambigus (RFC 8628 §6.1).
	userCodeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"

	deviceStatusPending  = "pending"
	deviceStatusApproved = "approved"
	deviceStatusDenied   = "denied"
)

var (
	// Même règle que le nom d'hôte côté Bisonet (normalisé ensuite par le control).
	deviceHostnameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
	deviceOSRe       = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
)

// DeviceStore : état des demandes (Redis, partagé entre instances).
type DeviceStore interface {
	SetValue(ctx context.Context, key, value string, ttl time.Duration) error
	GetValue(ctx context.Context, key string) (string, error)
	DeleteValue(ctx context.Context, key string) error
}

// DeviceLimiter : compteur à fenêtre (Redis).
type DeviceLimiter interface {
	Increment(ctx context.Context, key string, window time.Duration) (int64, error)
}

// DeviceController : routes /bisonet/device/* (publiques, pour l'agent) et
// /organizations/:id/bisonet/device* (la personne qui donne son accord).
type DeviceController struct {
	Store   DeviceStore
	Limiter DeviceLimiter
	STS     Minter
	Names   OrgNames
	// ConnectURL : page de la console Bisonet où l'on valide
	// (<application mesh>/app/connect).
	ConnectURL string
	Now        func() time.Time
}

type deviceState struct {
	UserCode     string    `json:"user_code"`
	Hostname     string    `json:"hostname"`
	OS           string    `json:"os"`
	IP           string    `json:"ip"`
	Status       string    `json:"status"`
	CreatedAt    time.Time `json:"created_at"`
	LastPoll     time.Time `json:"last_poll,omitzero"`
	Token        string    `json:"token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitzero"`
	Organization uuid.UUID `json:"organization,omitzero"`
}

// DeviceCodeRequest : appareil qui demande à rejoindre un réseau.
type DeviceCodeRequest struct {
	Hostname string `json:"hostname"`
	OS       string `json:"os"`
}

// DeviceCodeResponse : RFC 8628 §3.2.
type DeviceCodeResponse struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

// DeviceTokenResponse : jeton d'inscription remis à l'agent, une seule fois.
type DeviceTokenResponse struct {
	Token          string    `json:"token"`
	ExpiresAt      time.Time `json:"expires_at"`
	Audience       string    `json:"audience"`
	OrganizationID uuid.UUID `json:"organization_id"`
}

// DeviceQuery : code saisi ou reçu dans le lien.
type DeviceQuery struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
	Code           string `query:"code" validate:"required" description:"Code affiché par l'appareil (8 lettres, tiret facultatif)"`
}

// DeviceInfo : demande montrée à la personne avant son accord.
type DeviceInfo struct {
	UserCode    string    `json:"user_code" description:"Code de la demande"`
	Hostname    string    `json:"hostname" description:"Nom de l'appareil"`
	OS          string    `json:"os" description:"Système de l'appareil"`
	IP          string    `json:"ip" description:"Adresse d'où vient la demande"`
	RequestedAt time.Time `json:"requested_at" description:"Heure de la demande"`
	ExpiresAt   time.Time `json:"expires_at" description:"Fin de validité de la demande"`
}

// DeviceApproveRequest : accord ou refus.
type DeviceApproveRequest struct {
	OrganizationID string `path:"id" description:"Identifiant de l'organisation"`
	UserCode       string `json:"user_code" validate:"required" description:"Code affiché par l'appareil"`
	Approve        bool   `json:"approve" description:"Vrai : l'appareil rejoint le réseau de l'organisation ; faux : la demande est refusée"`
}

var (
	errDeviceUnknown = betoerrors.New(betoerrors.CodeNotFound, "this code is unknown or has expired: run bisonet up again on the device")
	errDeviceBusy    = betoerrors.New(betoerrors.CodeRateLimited, "too many attempts, try again later")
	errDeviceStore   = betoerrors.New(betoerrors.CodeServiceUnavailable, "device sign-in is temporarily unavailable")
)

func (h *DeviceController) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func deviceDigest(v string) string {
	sum := sha256.Sum256([]byte(v))
	return hex.EncodeToString(sum[:])
}

func newDeviceSecret() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newUserCode() (string, error) {
	b := make([]byte, userCodeLength)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	out := make([]byte, userCodeLength)
	for i, v := range b {
		out[i] = userCodeAlphabet[int(v)%len(userCodeAlphabet)]
	}
	return string(out[:4]) + "-" + string(out[4:]), nil
}

// normalizeUserCode : « bcdf ghjk », « BCDFGHJK » → « BCDF-GHJK » ; "" si invalide.
func normalizeUserCode(code string) string {
	code = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(code)))
	if len(code) != userCodeLength || strings.Trim(code, userCodeAlphabet) != "" {
		return ""
	}
	return code[:4] + "-" + code[4:]
}

func (h *DeviceController) limit(ctx context.Context, key string, max int64) error {
	if h.Limiter == nil {
		return nil
	}
	n, err := h.Limiter.Increment(ctx, "bisonet:device:limit:"+key, time.Hour)
	if err != nil {
		return errDeviceStore
	}
	if n > max {
		return errDeviceBusy
	}
	return nil
}

func (h *DeviceController) save(ctx context.Context, key string, st deviceState) error {
	ttl := st.CreatedAt.Add(deviceTTL).Sub(h.now())
	if ttl <= 0 {
		return errDeviceUnknown
	}
	raw, _ := json.Marshal(st)
	if err := h.Store.SetValue(ctx, "bisonet:device:"+key, string(raw), ttl); err != nil {
		return errDeviceStore
	}
	return nil
}

func (h *DeviceController) load(ctx context.Context, key string) (*deviceState, error) {
	raw, err := h.Store.GetValue(ctx, "bisonet:device:"+key)
	if err != nil || raw == "" {
		return nil, errDeviceUnknown
	}
	var st deviceState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return nil, errDeviceUnknown
	}
	return &st, nil
}

// pending : demande en attente pour ce code (sinon inconnue).
func (h *DeviceController) pending(ctx context.Context, userCode string) (string, *deviceState, error) {
	code := normalizeUserCode(userCode)
	if code == "" {
		return "", nil, errDeviceUnknown
	}
	key, err := h.Store.GetValue(ctx, "bisonet:device:user:"+code)
	if err != nil || key == "" {
		return "", nil, errDeviceUnknown
	}
	st, err := h.load(ctx, key)
	if err != nil || st.Status != deviceStatusPending || !st.CreatedAt.Add(deviceTTL).After(h.now()) {
		return "", nil, errDeviceUnknown
	}
	return key, st, nil
}

// ── Agent (routes publiques, réponses RFC 8628)

// Start : POST /bisonet/device/code.
func (h *DeviceController) Start(c *gin.Context) {
	c.Header(httpheader.CacheControl, httpheader.NoStore)
	var in DeviceCodeRequest
	if err := c.ShouldBindJSON(&in); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	in.Hostname, in.OS = strings.TrimSpace(in.Hostname), strings.ToLower(strings.TrimSpace(in.OS))
	if !deviceHostnameRe.MatchString(in.Hostname) || !deviceOSRe.MatchString(in.OS) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request", "error_description": "hostname or os is invalid"})
		return
	}
	ctx := c.Request.Context()
	if err := h.limit(ctx, "ip:"+c.ClientIP(), deviceStartsPerIP); err != nil {
		deviceError(c, err)
		return
	}
	secret, err := newDeviceSecret()
	if err != nil {
		deviceError(c, errDeviceStore)
		return
	}
	userCode, err := newUserCode()
	if err != nil {
		deviceError(c, errDeviceStore)
		return
	}
	key := deviceDigest(secret)
	st := deviceState{UserCode: userCode, Hostname: in.Hostname, OS: in.OS, IP: c.ClientIP(), Status: deviceStatusPending, CreatedAt: h.now()}
	if err := h.save(ctx, key, st); err != nil {
		deviceError(c, err)
		return
	}
	if err := h.Store.SetValue(ctx, "bisonet:device:user:"+userCode, key, deviceTTL); err != nil {
		deviceError(c, errDeviceStore)
		return
	}
	c.JSON(http.StatusOK, DeviceCodeResponse{
		DeviceCode: secret, UserCode: userCode, VerificationURI: h.ConnectURL,
		VerificationURIComplete: h.ConnectURL + "?" + url.Values{"code": {userCode}}.Encode(),
		ExpiresIn:               int(deviceTTL.Seconds()), Interval: int(deviceInterval.Seconds()),
	})
}

// Poll : POST /bisonet/device/token. Le jeton n'est remis qu'une fois.
func (h *DeviceController) Poll(c *gin.Context) {
	c.Header(httpheader.CacheControl, httpheader.NoStore)
	var in struct {
		DeviceCode string `json:"device_code"`
	}
	if err := c.ShouldBindJSON(&in); err != nil || strings.TrimSpace(in.DeviceCode) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid_request"})
		return
	}
	ctx := c.Request.Context()
	key := deviceDigest(strings.TrimSpace(in.DeviceCode))
	st, err := h.load(ctx, key)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "expired_token"})
		return
	}
	switch st.Status {
	case deviceStatusDenied:
		_ = h.Store.DeleteValue(ctx, "bisonet:device:"+key)
		c.JSON(http.StatusBadRequest, gin.H{"error": "access_denied"})
		return
	case deviceStatusApproved:
		_ = h.Store.DeleteValue(ctx, "bisonet:device:"+key)
		if !st.ExpiresAt.After(h.now()) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "expired_token"})
			return
		}
		c.JSON(http.StatusOK, DeviceTokenResponse{Token: st.Token, ExpiresAt: st.ExpiresAt, Audience: sts.BisonetAudience, OrganizationID: st.Organization})
		return
	}
	now := h.now()
	tooFast := now.Sub(st.LastPoll) < deviceInterval
	st.LastPoll = now
	if err := h.save(ctx, key, *st); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "expired_token"})
		return
	}
	if tooFast {
		c.JSON(http.StatusBadRequest, gin.H{"error": "slow_down"})
		return
	}
	c.JSON(http.StatusBadRequest, gin.H{"error": "authorization_pending"})
}

func deviceError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errDeviceBusy):
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "slow_down"})
	case errors.Is(err, errDeviceUnknown):
		c.JSON(http.StatusBadRequest, gin.H{"error": "expired_token"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "temporarily_unavailable"})
	}
}

// ── Personne connectée (console Bisonet) ───────

func personOf(c *gin.Context) (uuid.UUID, error) {
	user, ok := security.InternalUserID(c)
	if _, _, okSession := security.PersonSession(c); !ok || !okSession {
		return uuid.Nil, betoerrors.New(betoerrors.CodeForbidden, "only a signed-in person can connect a device to Bisonet")
	}
	return user, nil
}

// Info : GET /organizations/:id/bisonet/device?code=… (demande à valider).
func (h *DeviceController) Info(c *gin.Context, in *DeviceQuery) (*DeviceInfo, error) {
	user, err := personOf(c)
	if err != nil {
		return nil, err
	}
	ctx := c.Request.Context()
	if err := h.limit(ctx, "user:"+user.String(), deviceLookupsPerUser); err != nil {
		return nil, err
	}
	_, st, err := h.pending(ctx, in.Code)
	if err != nil {
		return nil, err
	}
	return &DeviceInfo{UserCode: st.UserCode, Hostname: st.Hostname, OS: st.OS, IP: st.IP,
		RequestedAt: st.CreatedAt, ExpiresAt: st.CreatedAt.Add(deviceTTL)}, nil
}

// Approve : POST /organizations/:id/bisonet/device/approve. L'accord émet le
// jeton d'inscription de la personne pour cette organisation (même jeton que
// /enroll-token), gardé jusqu'à ce que l'agent le relève.
func (h *DeviceController) Approve(c *gin.Context, in *DeviceApproveRequest) error {
	org, err := uuid.Parse(in.OrganizationID)
	if err != nil {
		return betoerrors.New(betoerrors.CodeInvalidInput, "invalid organization id")
	}
	user, err := personOf(c)
	if err != nil {
		return err
	}
	ctx := c.Request.Context()
	if err := h.limit(ctx, "user:"+user.String(), deviceLookupsPerUser); err != nil {
		return err
	}
	key, st, err := h.pending(ctx, in.UserCode)
	if err != nil {
		return err
	}
	if !in.Approve {
		st.Status = deviceStatusDenied
		_ = h.Store.DeleteValue(ctx, "bisonet:device:user:"+st.UserCode)
		return h.save(ctx, key, *st)
	}
	session, acr, _ := security.PersonSession(c)
	token, exp, err := h.STS.MintBisonetEnrollment(sts.BisonetEnrollment{UserID: user, SessionID: session, ACR: acr, Organization: org,
		OrganizationName: orgName(ctx, h.Names, org)})
	if err != nil {
		return betoerrors.Wrap(err, betoerrors.CodeInternal, "the Bisonet enrollment token could not be issued")
	}
	st.Status, st.Token, st.ExpiresAt, st.Organization = deviceStatusApproved, token, exp, org
	_ = h.Store.DeleteValue(ctx, "bisonet:device:user:"+st.UserCode)
	return h.save(ctx, key, *st)
}
