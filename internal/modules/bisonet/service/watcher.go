// Package service : lecture du flux d'événements de Bisonet
// (CloudSyncService.WatchEvents). Une seule instance lit à la fois (verrou
// PostgreSQL) ; la position est un curseur en base ; un événement déjà vu
// (event_id) n'est pas traité deux fois, la livraison étant « au moins une
// fois » côté Bisonet.
package service

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
)

// Statuts d'un événement vu (colonne status de bisonet_events_seen).
const (
	StatusHandled = "handled"
	StatusIgnored = "ignored" // aucun traitement pour ce type
	StatusFailed  = "failed"  // traitement en échec après MaxAttempts essais
)

// Réglages par défaut.
const (
	DefaultMaxAttempts = 5
	DefaultMinBackoff  = time.Second
	DefaultMaxBackoff  = time.Minute
	DefaultLockRetry   = 30 * time.Second
	// DefaultSeenRetention : les event_id vus sont gardés au-delà de la
	// fenêtre de rejeu de Bisonet.
	DefaultSeenRetention = 30 * 24 * time.Hour
	purgeEvery           = 24 * time.Hour
	// healthyStream : un flux ouvert depuis plus longtemps remet l'attente à zéro.
	healthyStream = time.Minute
	lockKey       = "bisonet:watch-events"
)

// Source : flux d'événements de Bisonet (repository.GRPCSource).
type Source interface {
	Watch(ctx context.Context, cursor string, types []string) (Stream, error)
}

// Stream : un flux ouvert ; Recv rend io.EOF quand le serveur le ferme.
type Stream interface {
	Recv() (*domain.Event, error)
}

// Store : curseur, événements vus et verrou (repository.Store).
type Store interface {
	Cursor(ctx context.Context, consumer string) (string, error)
	Seen(ctx context.Context, eventID string) (bool, error)
	// Commit : marque l'événement vu et avance le curseur, dans une transaction.
	// status vide : événement déjà vu, seul le curseur avance.
	Commit(ctx context.Context, consumer string, ev domain.Event, status string) error
	PurgeSeen(ctx context.Context, before time.Time) (int64, error)
	// Lock : verrou de session non bloquant. ok=false : une autre instance lit.
	// Le contexte rendu est annulé si la connexion qui tient le verrou est perdue.
	Lock(ctx context.Context, key string) (locked context.Context, release func(), ok bool, err error)
}

// Handler : traitement d'un type d'événement ; doit supporter d'être rejoué.
type Handler interface {
	Handle(ctx context.Context, ev domain.Event) error
}

// HandlerFunc : fonction en Handler.
type HandlerFunc func(ctx context.Context, ev domain.Event) error

func (f HandlerFunc) Handle(ctx context.Context, ev domain.Event) error { return f(ctx, ev) }

// Watcher : lecteur du flux.
type Watcher struct {
	Source Source
	Store  Store
	// Handlers : traitement par type d'événement ; un type absent est noté
	// « ignored » et le curseur avance.
	Handlers map[string]Handler
	// Types : filtre envoyé à Bisonet (vide : tous).
	Types  []string
	Logger *zap.SugaredLogger

	MaxAttempts   int
	MinBackoff    time.Duration
	MaxBackoff    time.Duration
	LockRetry     time.Duration
	SeenRetention time.Duration
	// Now, Sleep : horloge et attente (tests).
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) bool

	lastPurge time.Time
}

// Run : lit jusqu'à l'annulation de ctx, en se reconnectant avec une attente
// croissante (1 s à 1 min, avec aléa).
func (w *Watcher) Run(ctx context.Context) {
	w.defaults()
	backoff := w.MinBackoff
	for ctx.Err() == nil {
		locked, release, ok, err := w.Store.Lock(ctx, lockKey)
		if err != nil || !ok {
			if err != nil {
				w.Logger.Warnw("bisonet watch: lock failed", zap.Error(err))
			}
			w.Sleep(ctx, w.LockRetry)
			continue
		}
		w.purge(locked)
		started := w.Now()
		received, err := w.consume(locked)
		release()
		if ctx.Err() != nil {
			return
		}
		long := w.Now().Sub(started) >= healthyStream
		if received || long {
			backoff = w.MinBackoff
		}
		switch {
		case err == nil:
		case long && status.Code(err) == codes.Unavailable:
			// Le control ferme ses connexions toutes les 12 h environ
			// (MaxConnectionAge) pour qu'elles reprennent le certificat
			// courant : reprise normale depuis le curseur, sans alerte.
			w.Logger.Infow("bisonet watch: stream closed by the control, reconnecting", "retry_in", backoff)
		default:
			w.Logger.Warnw("bisonet watch: stream interrupted", zap.Error(err), "retry_in", backoff)
		}
		w.Sleep(ctx, jitter(backoff))
		backoff = min(backoff*2, w.MaxBackoff)
	}
}

// consume : un flux, du curseur enregistré jusqu'à sa fin ou une erreur.
// received : au moins un événement a été traité.
func (w *Watcher) consume(ctx context.Context) (received bool, err error) {
	cursor, err := w.Store.Cursor(ctx, domain.Consumer)
	if err != nil {
		return false, err
	}
	stream, err := w.Source.Watch(ctx, cursor, w.Types)
	if err != nil {
		return false, err
	}
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return received, nil
		}
		if err != nil {
			return received, err
		}
		if err := w.process(ctx, *ev); err != nil {
			return received, err
		}
		received = true
	}
}

// process : un événement. Rend une erreur seulement si le curseur n'a pas pu
// avancer (le flux est alors rouvert depuis le dernier curseur enregistré).
func (w *Watcher) process(ctx context.Context, ev domain.Event) error {
	if ev.Cursor == "" {
		return errors.New("bisonet watch: event without cursor")
	}
	if ev.ID != "" {
		seen, err := w.Store.Seen(ctx, ev.ID)
		if err != nil {
			return err
		}
		if seen {
			return w.Store.Commit(ctx, domain.Consumer, ev, "")
		}
	}
	return w.Store.Commit(ctx, domain.Consumer, ev, w.handle(ctx, ev))
}

// handle : traitement avec essais espacés ; rend le statut à enregistrer.
func (w *Watcher) handle(ctx context.Context, ev domain.Event) string {
	h, ok := w.Handlers[ev.Type]
	if !ok || h == nil {
		w.Logger.Debugw("bisonet event ignored", "event_type", ev.Type, "event_id", ev.ID)
		return StatusIgnored
	}
	wait := w.MinBackoff
	for attempt := 1; ; attempt++ {
		err := h.Handle(ctx, ev)
		if err == nil {
			return StatusHandled
		}
		if attempt >= w.MaxAttempts || ctx.Err() != nil {
			w.Logger.Errorw("bisonet event handling failed", "event_type", ev.Type, "event_id", ev.ID,
				"attempts", attempt, zap.Error(err))
			return StatusFailed
		}
		w.Sleep(ctx, wait)
		wait = min(wait*2, w.MaxBackoff)
	}
}

// purge : au plus une fois par jour, oublie les event_id trop anciens.
func (w *Watcher) purge(ctx context.Context) {
	now := w.Now()
	if !w.lastPurge.IsZero() && now.Sub(w.lastPurge) < purgeEvery {
		return
	}
	w.lastPurge = now
	if n, err := w.Store.PurgeSeen(ctx, now.Add(-w.SeenRetention)); err != nil {
		w.Logger.Warnw("bisonet watch: purge failed", zap.Error(err))
	} else if n > 0 {
		w.Logger.Infow("bisonet watch: seen events purged", "count", n)
	}
}

func (w *Watcher) defaults() {
	if w.Logger == nil {
		w.Logger = zap.NewNop().Sugar()
	}
	if w.MaxAttempts <= 0 {
		w.MaxAttempts = DefaultMaxAttempts
	}
	if w.MinBackoff <= 0 {
		w.MinBackoff = DefaultMinBackoff
	}
	if w.MaxBackoff <= 0 {
		w.MaxBackoff = DefaultMaxBackoff
	}
	if w.LockRetry <= 0 {
		w.LockRetry = DefaultLockRetry
	}
	if w.SeenRetention <= 0 {
		w.SeenRetention = DefaultSeenRetention
	}
	if w.Now == nil {
		w.Now = time.Now
	}
	if w.Sleep == nil {
		w.Sleep = sleep
	}
}

// sleep : attend d, ou moins si ctx est annulé (rend false).
func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// jitter : d ± 20 %.
func jitter(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	delta := time.Duration(rand.Int64N(int64(d)/5 + 1))
	if rand.IntN(2) == 0 {
		return d - delta
	}
	return d + delta
}
