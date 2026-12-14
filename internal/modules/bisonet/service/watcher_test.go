package service

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/thekrauss/kubemanager/internal/modules/bisonet/domain"
)

// fakeStore : curseur et événements vus en mémoire.
type fakeStore struct {
	mu       sync.Mutex
	cursor   string
	seen     map[string]string
	commits  []string // curseurs enregistrés, dans l'ordre
	lockOK   bool
	locks    int
	purged   int
	failSeen error
}

func newStore() *fakeStore { return &fakeStore{seen: map[string]string{}, lockOK: true} }

func (s *fakeStore) Cursor(context.Context, string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor, nil
}

func (s *fakeStore) Seen(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failSeen != nil {
		return false, s.failSeen
	}
	_, ok := s.seen[id]
	return ok, nil
}

func (s *fakeStore) Commit(_ context.Context, _ string, ev domain.Event, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status != "" && ev.ID != "" {
		if _, ok := s.seen[ev.ID]; !ok {
			s.seen[ev.ID] = status
		}
	}
	s.cursor = ev.Cursor
	s.commits = append(s.commits, ev.Cursor)
	return nil
}

func (s *fakeStore) PurgeSeen(context.Context, time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.purged++
	return 0, nil
}

func (s *fakeStore) Lock(ctx context.Context, _ string) (context.Context, func(), bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.locks++
	if !s.lockOK {
		return nil, nil, false, nil
	}
	return ctx, func() {}, true, nil
}

// fakeSource : une suite de flux ; chaque Watch rend le suivant et note le curseur demandé.
type fakeSource struct {
	mu      sync.Mutex
	streams [][]*domain.Event
	ends    []error // fin de chaque flux (nil : io.EOF)
	asked   []string
	types   []string
}

func (s *fakeSource) Watch(_ context.Context, cursor string, types []string) (Stream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, cursor)
	s.types = types
	if len(s.streams) == 0 {
		return nil, errors.New("no more streams")
	}
	evs := s.streams[0]
	s.streams = s.streams[1:]
	var end = io.EOF
	if len(s.ends) > 0 {
		if s.ends[0] != nil {
			end = s.ends[0]
		}
		s.ends = s.ends[1:]
	}
	return &sliceStream{evs: evs, end: end}, nil
}

type sliceStream struct {
	evs []*domain.Event
	end error
}

func (s *sliceStream) Recv() (*domain.Event, error) {
	if len(s.evs) == 0 {
		return nil, s.end
	}
	ev := s.evs[0]
	s.evs = s.evs[1:]
	return ev, nil
}

func ev(id, cursor, typ string) *domain.Event {
	return &domain.Event{ID: id, Cursor: cursor, Type: typ, TenantID: "t1"}
}

// watcher : lecteur de test ; s'arrête (cancel) après stopAfter attentes.
func watcher(src Source, st Store, handlers map[string]Handler, stopAfter int) (*Watcher, context.Context, *[]time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	var sleeps []time.Duration
	w := &Watcher{
		Source: src, Store: st, Handlers: handlers,
		MinBackoff: time.Second, MaxBackoff: 8 * time.Second,
		Sleep: func(ctx context.Context, d time.Duration) bool {
			sleeps = append(sleeps, d)
			if len(sleeps) >= stopAfter {
				cancel()
			}
			return ctx.Err() == nil
		},
	}
	return w, ctx, &sleeps
}

func TestWatcherHandlesAndAdvancesCursor(t *testing.T) {
	src := &fakeSource{streams: [][]*domain.Event{{ev("e1", "c1", "NodeApproved"), ev("e2", "c2", "NodeEnrolled")}}}
	st := newStore()
	var got []string
	handlers := map[string]Handler{"NodeApproved": HandlerFunc(func(_ context.Context, e domain.Event) error {
		got = append(got, e.ID)
		return nil
	})}
	w, ctx, _ := watcher(src, st, handlers, 1)
	w.Types = []string{"NodeApproved"}
	w.Run(ctx)

	assert.Equal(t, []string{"e1"}, got)
	assert.Equal(t, []string{"c1", "c2"}, st.commits)
	assert.Equal(t, StatusHandled, st.seen["e1"])
	assert.Equal(t, StatusIgnored, st.seen["e2"], "type sans traitement : noté et dépassé")
	assert.Equal(t, []string{""}, src.asked, "premier flux depuis le début")
	assert.Equal(t, []string{"NodeApproved"}, src.types)
	assert.Equal(t, 1, st.purged)
}

func TestWatcherResumesFromCursorAndSkipsSeen(t *testing.T) {
	// Le flux est coupé après e1 ; Bisonet relivre e1 (au moins une fois) puis e2.
	src := &fakeSource{
		streams: [][]*domain.Event{{ev("e1", "c1", "T")}, {ev("e1", "c1", "T"), ev("e2", "c2", "T")}},
		ends:    []error{errors.New("connection reset"), nil},
	}
	st := newStore()
	calls := map[string]int{}
	handlers := map[string]Handler{"T": HandlerFunc(func(_ context.Context, e domain.Event) error {
		calls[e.ID]++
		return nil
	})}
	w, ctx, _ := watcher(src, st, handlers, 2)
	w.Run(ctx)

	assert.Equal(t, []string{"", "c1"}, src.asked, "reprise au dernier curseur enregistré")
	assert.Equal(t, map[string]int{"e1": 1, "e2": 1}, calls, "e1 relivré mais traité une seule fois")
	assert.Equal(t, "c2", st.cursor)
}

func TestWatcherRetriesThenRecordsFailure(t *testing.T) {
	src := &fakeSource{streams: [][]*domain.Event{{ev("e1", "c1", "T"), ev("e2", "c2", "T")}}}
	st := newStore()
	attempts := map[string]int{}
	handlers := map[string]Handler{"T": HandlerFunc(func(_ context.Context, e domain.Event) error {
		attempts[e.ID]++
		if e.ID == "e1" {
			return errors.New("smtp down")
		}
		return nil
	})}
	// 3 attentes : 2 entre les essais de e1, puis celle avant la reconnexion.
	w, ctx, sleeps := watcher(src, st, handlers, 3)
	w.MaxAttempts = 3
	w.Run(ctx)

	assert.Equal(t, 3, attempts["e1"])
	assert.Equal(t, StatusFailed, st.seen["e1"], "un événement en échec ne bloque pas le flux")
	assert.Equal(t, StatusHandled, st.seen["e2"])
	require.Len(t, *sleeps, 3)
	assert.Equal(t, []time.Duration{time.Second, 2 * time.Second}, (*sleeps)[:2], "essais espacés")
}

func TestWatcherWaitsWhenAnotherInstanceHoldsTheLock(t *testing.T) {
	src := &fakeSource{}
	st := newStore()
	st.lockOK = false
	w, ctx, sleeps := watcher(src, st, nil, 2)
	w.LockRetry = 30 * time.Second
	w.Run(ctx)

	assert.Empty(t, src.asked, "aucun flux sans le verrou")
	assert.Equal(t, []time.Duration{30 * time.Second, 30 * time.Second}, *sleeps)
}

func TestWatcherBackoffGrowsOnFailuresAndCapsAtMax(t *testing.T) {
	src := &fakeSource{} // chaque Watch échoue
	st := newStore()
	w, ctx, sleeps := watcher(src, st, nil, 6)
	w.Run(ctx)

	require.Len(t, *sleeps, 6)
	bases := []time.Duration{1, 2, 4, 8, 8, 8}
	for i, d := range *sleeps {
		base := bases[i] * time.Second
		assert.InDelta(t, float64(base), float64(d), float64(base)/5+1, "attente %d", i)
	}
}

func TestWatcherReconnectsOnMissingCursor(t *testing.T) {
	src := &fakeSource{streams: [][]*domain.Event{{ev("e1", "", "T")}}}
	st := newStore()
	w, ctx, _ := watcher(src, st, nil, 1)
	w.Run(ctx)

	assert.Empty(t, st.commits, "sans curseur, rien n'est enregistré")
}

// Fermeture prévue par le control (MaxConnectionAge, UNAVAILABLE après un
// flux long) : reprise depuis le curseur, journal en info ; une coupure
// courte reste un avertissement.
func TestWatcherPlannedCloseIsNotAWarning(t *testing.T) {
	core, logs := observer.New(zapcore.InfoLevel)
	clock := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	src := &fakeSource{streams: [][]*domain.Event{{ev("e1", "c1", "T")}, {}},
		ends: []error{status.Error(codes.Unavailable, "max connection age"), status.Error(codes.Unavailable, "reset")}}
	st := newStore()
	w, ctx, _ := watcher(src, st, nil, 2)
	w.Logger = zap.New(core).Sugar()
	// Premier flux : 12 h ; le second se coupe tout de suite.
	w.Now = func() time.Time {
		if len(src.asked) >= 1 {
			return clock.Add(12 * time.Hour)
		}
		return clock
	}
	w.Run(ctx)

	assert.Equal(t, []string{"", "c1"}, src.asked, "reprise depuis le dernier curseur")
	assert.Equal(t, 1, logs.FilterMessage("bisonet watch: stream closed by the control, reconnecting").Len())
	warns := logs.FilterLevelExact(zapcore.WarnLevel)
	require.Equal(t, 1, warns.Len(), "la coupure courte reste un avertissement")
	assert.Equal(t, "bisonet watch: stream interrupted", warns.All()[0].Message)
}
