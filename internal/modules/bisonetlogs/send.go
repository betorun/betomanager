package bisonetlogs

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	bisonetv2 "github.com/thekrauss/kubemanager/internal/infrastructure/bisonet/bisonetv2"
)

// Réglages de l'envoyeur.
const (
	DefaultEvery   = 10 * time.Second
	pagesPerCycle  = 10 // 10 000 événements au plus par destination et par tour
	minBackoff     = 10 * time.Second
	maxBackoff     = 10 * time.Minute
	lockRetry      = 30 * time.Second
	lockKey        = "bisonet:log-streams"
	maxErrorLength = 300
)

// Source : lecture du journal dans l'ordre (CloudSyncServiceClient).
type Source interface {
	ReadLogStream(ctx context.Context, in *bisonetv2.LogStreamRequest, opts ...grpc.CallOption) (*bisonetv2.LogStreamPage, error)
}

// Locker : verrou PostgreSQL de session (bisonet/repository.Store) : une
// seule instance envoie.
type Locker interface {
	Lock(ctx context.Context, key string) (locked context.Context, release func(), ok bool, err error)
}

// Sender : envoie le journal aux destinations actives.
type Sender struct {
	Service *Service
	Source  Source
	Locker  Locker
	Logger  *zap.SugaredLogger
	Every   time.Duration
}

// Run : tient le verrou et envoie à chaque tour jusqu'à l'annulation de ctx.
func (s *Sender) Run(ctx context.Context) {
	every := s.Every
	if every <= 0 {
		every = DefaultEvery
	}
	for ctx.Err() == nil {
		locked, release, ok, err := s.Locker.Lock(ctx, lockKey)
		if err != nil && s.Logger != nil {
			s.Logger.Warnw("log streams: lock failed", "error", err)
		}
		if !ok {
			sleep(ctx, lockRetry)
			continue
		}
		for locked.Err() == nil {
			s.Cycle(locked)
			sleep(locked, every)
		}
		release()
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// Cycle : un tour sur les destinations dues (actives, non suspendues,
// heure du prochain essai passée).
func (s *Sender) Cycle(ctx context.Context) {
	var rows []row
	if err := s.Service.DB.WithContext(ctx).Where("enabled AND paused_reason = '' AND next_attempt_at <= ?", s.Service.now()).
		Order("next_attempt_at").Find(&rows).Error; err != nil {
		if s.Logger != nil && ctx.Err() == nil {
			s.Logger.Warnw("log streams: list failed", "error", err)
		}
		return
	}
	for i := range rows {
		if ctx.Err() != nil {
			return
		}
		s.drain(ctx, &rows[i])
	}
}

// drain : lit et envoie jusqu'à être à jour, pagesPerCycle pages au plus.
// Une panne de Bisonet ne compte pas comme un échec de la destination.
func (s *Sender) drain(ctx context.Context, r *row) {
	kind := bisonetv2.LogKind_LOG_KIND_CONFIGURATION
	if r.Kind == KindNetwork {
		kind = bisonetv2.LogKind_LOG_KIND_NETWORK
	}
	for range pagesPerCycle {
		p, err := s.Source.ReadLogStream(ctx, &bisonetv2.LogStreamRequest{TenantId: r.OrganizationID.String(),
			Kind: kind, AfterSeq: r.AfterSeq, Limit: BatchEvents})
		if err != nil {
			if s.Logger != nil && ctx.Err() == nil {
				s.Logger.Warnw("log streams: read failed", "stream", r.ID, "error", err)
			}
			return
		}
		evs := make([]Event, 0, len(p.GetConfiguration())+len(p.GetNetwork()))
		for _, e := range p.GetConfiguration() {
			evs = append(evs, fromAudit(e))
		}
		for _, f := range p.GetNetwork() {
			evs = append(evs, fromFlow(f))
		}
		if len(evs) == 0 {
			s.caughtUp(ctx, r)
			return
		}
		// Trou : des événements après la position ont été purgés par la
		// rétention avant d'être envoyés (une nouvelle destination part du
		// plus ancien gardé : pas de trou).
		gap := r.AfterSeq > 0 && r.AfterSeq < p.GetPurgedSeq()
		for _, b := range split(evs, gap) {
			err := s.Service.deliver(ctx, r, b, false)
			s.record(ctx, r, b, err)
			var pe *partialError
			if errors.As(err, &pe) {
				err = nil // refus propres aux événements : un nouvel essai n'y changerait rien
			}
			if err != nil {
				s.fail(ctx, r, b, err)
				return
			}
			if !s.advance(ctx, r, b) {
				return // destination changée ou supprimée entre-temps
			}
		}
		if len(evs) < BatchEvents {
			s.caughtUp(ctx, r)
			return
		}
	}
}

func (s *Sender) record(ctx context.Context, r *row, b batch, err error) {
	d := deliveryRow{StreamID: r.ID, Delivery: Delivery{At: s.Service.now(), Events: len(b.Events),
		FirstSeq: b.first(), LastSeq: b.last(), Status: "ok", Gap: b.Gap}}
	var se *sendError
	var pe *partialError
	if errors.As(err, &pe) {
		d.Status, d.Error = "partial", truncate(pe.Error())
	} else if errors.As(err, &se) {
		d.Status = se.status
		if se.err != nil {
			d.Error = truncate(se.err.Error())
		}
	} else if err != nil {
		d.Status, d.Error = "error", truncate(err.Error())
	}
	db := s.Service.DB.WithContext(ctx)
	if db.Create(&d).Error != nil {
		return
	}
	_ = db.Exec(`DELETE FROM bisonet_log_deliveries WHERE stream_id = ? AND id NOT IN (
		SELECT id FROM bisonet_log_deliveries WHERE stream_id = ? ORDER BY id DESC LIMIT ?)`, r.ID, r.ID, MaxDeliveries).Error
}

// advance : position après le lot envoyé ; false si la ligne a changé
// (supprimée, ou position remise par ailleurs).
func (s *Sender) advance(ctx context.Context, r *row, b batch) bool {
	now := s.Service.now()
	last := b.Events[len(b.Events)-1].OccurredAt
	res := s.Service.DB.WithContext(ctx).Model(&row{}).Where("id = ? AND after_seq = ?", r.ID, r.AfterSeq).
		Updates(map[string]any{"after_seq": b.last(), "last_event_at": last, "caught_up": false, "attempts": 0,
			"failing_since": nil, "pending_since": nil, "last_success_at": now})
	if res.Error != nil || res.RowsAffected == 0 {
		return false
	}
	r.AfterSeq, r.LastEventAt, r.Attempts, r.FailingSince = b.last(), &last, 0, nil
	return true
}

func (s *Sender) caughtUp(ctx context.Context, r *row) {
	_ = s.Service.DB.WithContext(ctx).Model(&row{}).Where("id = ?", r.ID).
		Updates(map[string]any{"caught_up": true, "pending_since": nil, "next_attempt_at": s.Service.now()}).Error
}

// fail : nouvel essai après une attente croissante ; suspendu après
// FailingTimeout d'échecs sans interruption.
func (s *Sender) fail(ctx context.Context, r *row, b batch, err error) {
	now := s.Service.now()
	since := now
	if r.FailingSince != nil {
		since = *r.FailingSince
	}
	wait := minBackoff << min(r.Attempts, 6)
	wait = min(wait, maxBackoff)
	set := map[string]any{"attempts": r.Attempts + 1, "next_attempt_at": now.Add(wait), "failing_since": since,
		"last_error_at": now, "last_error": truncate(err.Error()), "caught_up": false, "pending_since": b.Events[0].OccurredAt}
	if now.Sub(since) >= FailingTimeout {
		set["paused_reason"] = PausedFailing
		if s.Logger != nil {
			s.Logger.Warnw("log streams: paused after 24 h of failures", "stream", r.ID, "organization", r.OrganizationID)
		}
	}
	_ = s.Service.DB.WithContext(ctx).Model(&row{}).Where("id = ?", r.ID).Updates(set).Error
}

func truncate(s string) string {
	if len(s) > maxErrorLength {
		return s[:maxErrorLength]
	}
	return s
}
