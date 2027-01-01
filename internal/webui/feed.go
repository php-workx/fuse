package webui

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/php-workx/fuse/internal/monitor"
)

const (
	maxSessionStreams = 4
	maxGlobalStreams  = 16
	revisionInterval  = 400 * time.Millisecond
	heartbeatInterval = 5 * time.Second
	statusInterval    = 15 * time.Second
)

// Invalidation never carries event IDs, command text, or pending identities.
type Invalidation struct {
	Epoch     string    `json:"epoch"`
	Sequence  uint64    `json:"sequence"`
	Changed   []string  `json:"changed"`
	ServerNow time.Time `json:"server_now"`
}

type subscriber struct {
	session sessionID
	queue   chan Invalidation
}

type changeBroker struct {
	mu          sync.Mutex
	epoch       string
	sequence    uint64
	next        uint64
	closed      bool
	subscribers map[uint64]subscriber
}

func newChangeBroker() (*changeBroker, error) {
	epoch, err := randomToken()
	if err != nil {
		return nil, err
	}
	return &changeBroker{epoch: epoch, subscribers: make(map[uint64]subscriber)}, nil
}

func (b *changeBroker) subscribe(ctx context.Context, id sessionID) (<-chan Invalidation, func(), error) {
	b.mu.Lock()
	if b.closed || ctx.Err() != nil {
		b.mu.Unlock()
		return nil, nil, errUnauthorized
	}
	count := 0
	for _, s := range b.subscribers {
		if s.session == id {
			count++
		}
	}
	if count >= maxSessionStreams || len(b.subscribers) >= maxGlobalStreams {
		b.mu.Unlock()
		return nil, nil, errRate
	}
	b.next++
	key := b.next
	queue := make(chan Invalidation, 1)
	queue <- b.frame([]string{"refresh"})
	b.subscribers[key] = subscriber{session: id, queue: queue}
	b.mu.Unlock()
	remove := func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if s, ok := b.subscribers[key]; ok {
			delete(b.subscribers, key)
			close(s.queue)
		}
	}
	stop := context.AfterFunc(ctx, remove)
	return queue, func() { stop(); remove() }, nil
}

func (b *changeBroker) frame(changed []string) Invalidation {
	return Invalidation{Epoch: b.epoch, Sequence: b.sequence, Changed: slices.Clone(changed), ServerNow: time.Now().UTC()}
}

func (b *changeBroker) publish(changed ...string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed || len(changed) == 0 {
		return
	}
	b.sequence++
	frame := b.frame(changed)
	for _, s := range b.subscribers {
		select {
		case s.queue <- frame:
		default:
			// If the consumer was behind, discard the older notice and require a full refresh.
			select {
			case <-s.queue:
			default:
			}
			s.queue <- b.frame([]string{"refresh"})
		}
	}
}

func (b *changeBroker) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	for key, s := range b.subscribers {
		close(s.queue)
		delete(b.subscribers, key)
	}
}

// One local revision poller observes cross-process changes; clients receive
// bounded coalesced notifications rather than perform their own DB polling.
type changeFeed struct {
	broker  *changeBroker
	summary *summaryCache
	reader  *monitor.Reader
	auth    *authStore
	cancel  context.CancelFunc
	done    chan struct{}
}

func newChangeFeed(reader *monitor.Reader, auth *authStore) (*changeFeed, error) {
	b, err := newChangeBroker()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	f := &changeFeed{broker: b, reader: reader, auth: auth, cancel: cancel, done: make(chan struct{})}
	f.summary = newSummaryCache(ctx, reader.Summary, func() { b.publish("summary") })
	go f.run(ctx)
	return f, nil
}

func (f *changeFeed) close() { f.cancel(); <-f.done; f.summary.close() }

func (f *changeFeed) run(ctx context.Context) {
	defer close(f.done)
	defer f.broker.close()
	revisionTicker := time.NewTicker(revisionInterval)
	defer revisionTicker.Stop()
	heartbeatTicker := time.NewTicker(heartbeatInterval)
	defer heartbeatTicker.Stop()
	statusTicker := time.NewTicker(statusInterval)
	defer statusTicker.Stop()
	var previous *monitor.RevisionSnapshot
	var unavailable bool
	for {
		select {
		case <-ctx.Done():
			return
		case <-revisionTicker.C:
			if f.auth.activeCount() == 0 {
				previous = nil
				f.summary.reset()
				unavailable = false
				continue
			}
			current, err := f.reader.Revision(ctx)
			if err != nil {
				if !unavailable {
					f.summary.reset()
					f.broker.publish("unavailable")
				}
				unavailable = true
				continue
			}
			if previous != nil && !current.SameDatabase(*previous) {
				f.summary.reset()
			}
			changed := revisionChanges(previous, current, unavailable)
			unavailable = false
			previous = &current
			f.broker.publish(changed...)
		case <-heartbeatTicker.C:
			if f.auth.activeCount() > 0 {
				f.broker.publish(heartbeatChanges(previous, unavailable)...)
			}
		case <-statusTicker.C:
			if f.auth.activeCount() > 0 {
				f.broker.publish("status")
			}
		}
	}
}

func revisionChanges(previous *monitor.RevisionSnapshot, current monitor.RevisionSnapshot, recovered bool) []string {
	if previous == nil || recovered || !current.SameDatabase(*previous) {
		return []string{"refresh"}
	}
	var changed []string
	if current.Events != previous.Events {
		changed = append(changed, "events", "summary")
	}
	if current.Pending != previous.Pending {
		changed = append(changed, "pending")
	}
	return changed
}

// Only the first bounded page is fingerprinted. While pending rows overflow,
// a shared heartbeat also refreshes continuation pages (not every poll).
func heartbeatChanges(previous *monitor.RevisionSnapshot, unavailable bool) []string {
	if previous != nil && previous.PendingOverflow && !unavailable {
		return []string{"heartbeat", "pending"}
	}
	return []string{"heartbeat"}
}
