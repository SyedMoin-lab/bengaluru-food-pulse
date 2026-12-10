package events

import (
	"context"
	"encoding/json"
	"log/slog"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Message is one notification received on Channel, numbered by the hub.
type Message struct {
	ID    uint64          // hub-local sequence number (SSE id:)
	Type  string          // Event.Type ("message" when it does not parse)
	RunID int64           // Event.RunID (0 when absent)
	Data  json.RawMessage // the payload exactly as published
}

// Subscription receives messages until Close or hub shutdown (C is closed).
type Subscription struct {
	C       <-chan Message
	c       chan Message
	hub     *Hub
	dropped atomic.Int64
	once    sync.Once
}

// Dropped is how many messages this subscriber missed because its buffer was full.
func (s *Subscription) Dropped() int64 { return s.dropped.Load() }

// Close unsubscribes; safe to call more than once and after hub shutdown.
func (s *Subscription) Close() { s.hub.remove(s) }

// Hub holds ONE dedicated connection that LISTENs on Channel and fans each
// notification out to every subscriber through a buffered channel. A slow
// subscriber never blocks the hub: when its buffer is full the message is
// dropped for it and counted. The connection is re-established with
// exponential backoff (1s .. 30s) after any error.
type Hub struct {
	pool   *pgxpool.Pool
	log    *slog.Logger
	buffer int

	mu      sync.Mutex
	subs    map[*Subscription]struct{}
	closed  bool
	seq     uint64
	dropped atomic.Int64
	done    chan struct{}
	stop    context.CancelFunc
	wg      sync.WaitGroup
	ready   chan struct{}
	readyMu sync.Once
}

// NewHub builds a hub; call Start to begin listening.
func NewHub(pool *pgxpool.Pool, log *slog.Logger) *Hub {
	if log == nil {
		log = slog.Default()
	}
	return &Hub{pool: pool, log: log.With("component", "events_hub"), buffer: 64,
		subs: map[*Subscription]struct{}{}, done: make(chan struct{}), ready: make(chan struct{})}
}

// Start runs the LISTEN loop in a goroutine until ctx ends or Stop is called.
func (h *Hub) Start(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	h.mu.Lock()
	h.stop = cancel
	h.mu.Unlock()
	h.wg.Add(1)
	go func() {
		defer h.wg.Done()
		h.loop(ctx)
		h.shutdown()
	}()
}

// Ready is closed once the first LISTEN succeeded (tests wait on it).
func (h *Hub) Ready() <-chan struct{} { return h.ready }

// Done is closed when the hub has stopped; SSE handlers return on it.
func (h *Hub) Done() <-chan struct{} { return h.done }

// Stop ends the LISTEN loop, closes every subscription and waits for the
// loop to exit. Safe to call more than once.
func (h *Hub) Stop() {
	h.mu.Lock()
	cancel := h.stop
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	h.wg.Wait()
	h.shutdown()
}

// Dropped is the total number of messages dropped for slow subscribers.
func (h *Hub) Dropped() int64 { return h.dropped.Load() }

// Subscribers is the current subscriber count.
func (h *Hub) Subscribers() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.subs)
}

// Subscribe registers a subscriber. After hub shutdown it returns a
// subscription whose channel is already closed.
func (h *Hub) Subscribe() *Subscription {
	c := make(chan Message, h.buffer)
	s := &Subscription{C: c, c: c, hub: h}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		s.once.Do(func() { close(c) })
		return s
	}
	h.subs[s] = struct{}{}
	return s
}

func (h *Hub) remove(s *Subscription) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[s]; ok {
		delete(h.subs, s)
	}
	s.once.Do(func() { close(s.c) })
}

func (h *Hub) shutdown() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.closed = true
	for s := range h.subs {
		delete(h.subs, s)
		s.once.Do(func() { close(s.c) })
	}
	close(h.done)
}

func (h *Hub) broadcast(payload string) {
	var head struct {
		Type  string `json:"type"`
		RunID int64  `json:"run_id"`
	}
	data := json.RawMessage(payload)
	if err := json.Unmarshal(data, &head); err != nil || head.Type == "" {
		head.Type = "message"
		b, _ := json.Marshal(map[string]string{"raw": payload})
		data = b
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return
	}
	h.seq++
	m := Message{ID: h.seq, Type: head.Type, RunID: head.RunID, Data: data}
	for s := range h.subs {
		select {
		case s.c <- m:
		default:
			s.dropped.Add(1)
			h.dropped.Add(1)
		}
	}
}

func (h *Hub) loop(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		err := h.listenOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		h.log.Warn("listen connection lost; reconnecting", "err", err, "backoff", backoff.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

func (h *Hub) listenOnce(ctx context.Context) error {
	pc, err := h.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	// Take the connection out of the pool: it carries a LISTEN and must never
	// be handed to another caller.
	conn := pc.Hijack()
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+Channel); err != nil {
		return err
	}
	h.readyMu.Do(func() { close(h.ready) })
	h.log.Info("listening", "channel", Channel)
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		h.broadcast(n.Payload)
	}
}

// FormatID renders a message id for the SSE id: field.
func (m Message) FormatID() string { return strconv.FormatUint(m.ID, 10) }
