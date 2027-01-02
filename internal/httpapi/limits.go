package httpapi

import (
	"container/list"
	"context"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"time"
)

// Rate allows Burst requests at once and then one more every Every.
type Rate struct {
	Burst int
	Every time.Duration
}

// Limits keep one visitor from taking the whole server. "Per address" means
// per client address as clientAddrs sees it: people in one home share it, so
// every value leaves room for a full table of players behind one router.
type Limits struct {
	Join     Rate // entering rooms, per address
	Password Rate // wrong passwords, per address
	Create   Rate // creating rooms, per address
	Upload   Rate // uploading packs, per address
	HostKey  Rate // wrong host keys, per address
	Action   Rate // moves in the game, per address
	Call     Rate // all other API requests but media, per address

	Rooms          int // rooms on the server
	RoomsPerAddr   int // rooms created from one address and still alive
	UploadsPerAddr int // packs being received from one address at once
	MediaPerAddr   int // media files being sent to one address at once
	// StreamsPerClient is for one participant: tabs, and what sleeping phones
	// left behind. The newest stays, see streams.enter.
	StreamsPerClient int
	StreamsPerAddr   int // event streams open from one address
	Streams          int // event streams on the server

	Unpack int // compressed files being fast-forwarded at once, all addresses together
}

// DefaultLimits fits friends playing at one or several homes.
func DefaultLimits() Limits {
	return Limits{
		Join:     Rate{Burst: 40, Every: 3 * time.Second},
		Password: Rate{Burst: 20, Every: 10 * time.Second},
		Create:   Rate{Burst: 10, Every: time.Minute},
		Upload:   Rate{Burst: 5, Every: 2 * time.Minute},
		HostKey:  Rate{Burst: 10, Every: time.Minute},
		// A table of 12 behind one router may all hammer the button at once.
		Action: Rate{Burst: 300, Every: 20 * time.Millisecond},
		Call:   Rate{Burst: 300, Every: 100 * time.Millisecond},

		Rooms:          100,
		RoomsPerAddr:   10,
		UploadsPerAddr: 3,
		MediaPerAddr:   100,

		StreamsPerClient: 4,
		StreamsPerAddr:   60,
		Streams:          1000,

		Unpack: max(1, runtime.GOMAXPROCS(0)/2), //nolint:mnd // половина ядер остаётся самой игре
	}
}

// withDefaults fills zero fields from DefaultLimits.
func (l Limits) withDefaults() Limits {
	d := DefaultLimits()
	for _, f := range []struct{ v, def *Rate }{
		{&l.Join, &d.Join},
		{&l.Password, &d.Password},
		{&l.Create, &d.Create},
		{&l.Upload, &d.Upload},
		{&l.HostKey, &d.HostKey},
		{&l.Action, &d.Action},
		{&l.Call, &d.Call},
	} {
		if f.v.Burst <= 0 || f.v.Every <= 0 {
			*f.v = *f.def
		}
	}
	for _, f := range []struct{ v, def *int }{
		{&l.Rooms, &d.Rooms},
		{&l.RoomsPerAddr, &d.RoomsPerAddr},
		{&l.UploadsPerAddr, &d.UploadsPerAddr},
		{&l.MediaPerAddr, &d.MediaPerAddr},
		{&l.StreamsPerClient, &d.StreamsPerClient},
		{&l.StreamsPerAddr, &d.StreamsPerAddr},
		{&l.Streams, &d.Streams},
		{&l.Unpack, &d.Unpack},
	} {
		if *f.v <= 0 {
			*f.v = *f.def
		}
	}
	return l
}

const (
	// sharedFactor multiplies per-address limits for the shared address, where
	// everybody behind an unconfigured tunnel ends up together.
	sharedFactor = 10
	// maxBuckets bounds the memory of one limiter (about 200 bytes each).
	maxBuckets = 10_000

	retryBusy  = 10 * time.Second // too many requests at once: they end soon
	retryRooms = time.Minute      // too many rooms: they are swept once a minute
)

// limiter applies a Rate to each address separately.
type limiter struct {
	rate Rate
	max  int // buckets kept

	mu      sync.Mutex
	buckets map[clientAddr]*list.Element
	recent  *list.List // of *bucket, most recently used first
}

// bucket stores the only thing the algorithm (GCRA) needs: when the address
// will have its whole burst back. A time in the past means "now".
type bucket struct {
	addr clientAddr
	full time.Time
}

func newLimiter(rate Rate, maxKept int) *limiter {
	return &limiter{rate: rate, max: maxKept, buckets: map[clientAddr]*list.Element{}, recent: list.New()}
}

// take spends one request. A non-zero result means it is over the limit, not
// counted, and may be repeated after that long.
func (l *limiter) take(addr clientAddr, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucket(addr)
	full := b.full
	if full.Before(now) {
		full = now
	}
	full = full.Add(l.cost(addr))
	if wait := full.Sub(now) - time.Duration(l.rate.Burst)*l.rate.Every; wait > 0 {
		return wait
	}
	b.full = full
	return 0
}

// refund gives back a request spent by take.
func (l *limiter) refund(addr clientAddr) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if e, ok := l.buckets[addr]; ok {
		b := bucketOf(e)
		b.full = b.full.Add(-l.cost(addr))
	}
}

func (l *limiter) cost(addr clientAddr) time.Duration {
	if isShared(addr) {
		return l.rate.Every / sharedFactor
	}
	return l.rate.Every
}

// bucket finds or adds the bucket of addr. When there are too many, the one
// unused for longest is forgotten: that forgives its address some requests,
// but nobody is ever refused because of strangers.
func (l *limiter) bucket(addr clientAddr) *bucket {
	if e, ok := l.buckets[addr]; ok {
		l.recent.MoveToFront(e)
		return bucketOf(e)
	}
	if l.recent.Len() >= l.max {
		oldest := l.recent.Back()
		delete(l.buckets, bucketOf(oldest).addr)
		l.recent.Remove(oldest)
	}
	b := &bucket{addr: addr}
	l.buckets[addr] = l.recent.PushFront(b)
	return b
}

func bucketOf(e *list.Element) *bucket {
	return e.Value.(*bucket) //nolint:errcheck,forcetypeassert,revive // в списке recent лежат только *bucket
}

// gate counts the requests each address has in progress. It remembers an
// address only while there are some.
type gate struct {
	perAddr int
	// unpack limits work on compressed media for everybody, visitor.unpack
	// for one address: whatever it asks for, others get their turn.
	unpack chan struct{}

	mu       sync.Mutex
	visitors map[clientAddr]*visitor
}

type visitor struct {
	gate   *gate
	active int
	unpack chan struct{}
}

func newGate(perAddr, unpack int) *gate {
	return &gate{perAddr: perAddr, unpack: make(chan struct{}, unpack), visitors: map[clientAddr]*visitor{}}
}

// enter starts a request, or returns nil if the address has too many already.
// The caller must leave after a successful enter.
func (g *gate) enter(addr clientAddr) *visitor {
	limit, unpack := g.perAddr, max(1, cap(g.unpack)*3/4) //nolint:mnd // четверть мест всегда остаётся остальным
	if isShared(addr) {
		limit, unpack = limit*sharedFactor, cap(g.unpack)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.visitors[addr]
	if v == nil {
		v = &visitor{gate: g, unpack: make(chan struct{}, unpack)}
		g.visitors[addr] = v
	}
	if v.active >= limit {
		return nil
	}
	v.active++
	return v
}

func (g *gate) leave(addr clientAddr) {
	g.mu.Lock()
	defer g.mu.Unlock()
	v := g.visitors[addr]
	v.active--
	if v.active == 0 {
		delete(g.visitors, addr)
	}
}

// unpackTurn waits for a turn to unpack a piece of a file (siq.Turn).
func (v *visitor) unpackTurn(ctx context.Context) (done func(), err error) {
	// Own turn first: while waiting for it, nothing shared is held.
	for i, turns := range []chan struct{}{v.unpack, v.gate.unpack} {
		select {
		case turns <- struct{}{}:
		case <-ctx.Done():
			if i > 0 {
				<-v.unpack
			}
			return nil, fmt.Errorf("wait to unpack: %w", ctx.Err())
		}
	}
	return func() {
		<-v.gate.unpack
		<-v.unpack
	}, nil
}

// writeTooMany refuses a request over a limit and says when to come back.
func writeTooMany(w http.ResponseWriter, wait time.Duration, msg string) {
	seconds := int(math.Ceil(wait.Seconds()))
	w.Header().Set("Retry-After", strconv.Itoa(seconds))
	after := fmt.Sprintf("%d с", seconds)
	if wait > time.Minute {
		after = fmt.Sprintf("%d мин", int(math.Ceil(wait.Minutes())))
	}
	writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("%s. Попробуйте через %s", msg, after))
}
