package events

import (
	"sync"
	"time"
)

// Bus delivers published events to every subscriber in publication order.
//
// Publish assigns each event its run's next sequence number and a timestamp
// while holding the bus lock, then hands it to every subscriber before
// releasing the lock, so all subscribers see the same order and that order
// matches the sequence numbers, even with concurrent publishers.
//
// Each subscriber has a bounded buffer. A lossless subscriber (the store)
// never misses an event: when its buffer is full, Publish blocks until it
// catches up, which slows the publishers down (backpressure). A lossy
// subscriber (the terminal view) drops UsageUpdated events when its buffer is
// full, since a later update supersedes them; it still blocks for every other
// type.
type Bus struct {
	// Now returns the time stamped on events; nil means time.Now.
	Now func() time.Time

	mu     sync.Mutex
	seq    map[string]int64
	subs   []*Subscription
	closed bool
}

// NewBus returns an empty bus.
func NewBus() *Bus { return &Bus{} }

// SubscribeOptions configures a subscription.
type SubscribeOptions struct {
	// Buffer is the channel capacity; values below 1 mean 64.
	Buffer int
	// Lossy lets the bus drop UsageUpdated events when the buffer is full.
	Lossy bool
}

// Subscription receives events from a bus.
type Subscription struct {
	bus     *Bus
	ch      chan Event
	done    chan struct{}
	lossy   bool
	once    sync.Once
	dropped int64 // guarded by bus.mu
}

// C returns the channel events arrive on. It is closed when the subscription
// or the bus is closed.
func (s *Subscription) C() <-chan Event { return s.ch }

// Dropped returns how many events a lossy subscription has dropped.
func (s *Subscription) Dropped() int64 {
	s.bus.mu.Lock()
	defer s.bus.mu.Unlock()
	return s.dropped
}

// Close stops delivery to s and closes its channel. A publisher blocked on s
// is released. Close is idempotent.
func (s *Subscription) Close() {
	s.once.Do(func() {
		close(s.done)
		s.bus.mu.Lock()
		defer s.bus.mu.Unlock()
		for i, x := range s.bus.subs {
			if x == s {
				s.bus.subs = append(s.bus.subs[:i:i], s.bus.subs[i+1:]...)
				close(s.ch)
				return
			}
		}
	})
}

// Subscribe adds a subscriber. Events published before it subscribed are not
// replayed. On a closed bus it returns a subscription whose channel is closed.
func (b *Bus) Subscribe(opts SubscribeOptions) *Subscription {
	n := opts.Buffer
	if n < 1 {
		n = 64
	}
	s := &Subscription{bus: b, ch: make(chan Event, n), done: make(chan struct{}), lossy: opts.Lossy}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		close(s.ch)
		s.once.Do(func() { close(s.done) })
		return s
	}
	b.subs = append(b.subs, s)
	return s
}

// Continue makes runID's next event number seq+1: a resumed run's events
// follow those already stored.
func (b *Bus) Continue(runID string, seq int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seq == nil {
		b.seq = map[string]int64{}
	}
	if seq > b.seq[runID] {
		b.seq[runID] = seq
	}
}

// Publish stamps ev with its run's next sequence number (starting at 1) and
// the current time, delivers it, and returns the stamped event. Publishing on
// a closed bus stamps and returns the event without delivering it.
func (b *Bus) Publish(ev Event) Event {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.seq == nil {
		b.seq = map[string]int64{}
	}
	b.seq[ev.RunID]++
	ev.Seq = b.seq[ev.RunID]
	now := time.Now
	if b.Now != nil {
		now = b.Now
	}
	ev.Time = now().UTC()
	if b.closed {
		return ev
	}
	for _, s := range b.subs {
		if s.lossy && ev.Type == UsageUpdated {
			select {
			case s.ch <- ev:
			case <-s.done:
			default:
				s.dropped++
			}
			continue
		}
		select {
		case s.ch <- ev:
		case <-s.done:
		}
	}
	return ev
}

// Close closes every subscription's channel. Subscribers drain what is left in
// their buffers. Later publishes are not delivered.
func (b *Bus) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	for _, s := range b.subs {
		close(s.ch)
	}
	b.subs = nil
}
