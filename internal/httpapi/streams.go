package httpapi

import (
	"slices"
	"sync"

	"svoyak/internal/usecase/game"
)

// streams counts open event streams. Each costs a connection, a goroutine and
// a copy of the view after every change of the room.
type streams struct {
	perClient, perAddr, max int

	mu      sync.Mutex
	clients map[*game.Client][]*openStream // oldest first, without the replaced
	addrs   map[clientAddr]int
	total   int
}

type openStream struct {
	client   *game.Client
	addr     clientAddr
	replaced chan struct{} // closed when newer streams of the client take its place
}

func newStreams(l *Limits) *streams {
	return &streams{
		perClient: l.StreamsPerClient, perAddr: l.StreamsPerAddr, max: l.Streams,
		clients: map[*game.Client][]*openStream{}, addrs: map[clientAddr]int{},
	}
}

// enter opens a stream, or returns nil if there are too many. A client over
// their own limit loses the oldest stream instead: it is most likely the one a
// phone left behind when it fell asleep, and the new one is the page they are
// looking at. The replaced stream counts for the address until it has left, so
// that stuck ones cannot pile up.
func (s *streams) enter(c *game.Client, addr clientAddr) *openStream {
	perAddr := s.perAddr
	if isShared(addr) {
		perAddr *= sharedFactor
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.total >= s.max || s.addrs[addr] >= perAddr {
		return nil
	}
	if own := s.clients[c]; len(own) >= s.perClient {
		close(own[0].replaced)
		s.clients[c] = slices.Delete(own, 0, 1)
	}
	st := &openStream{client: c, addr: addr, replaced: make(chan struct{})}
	s.clients[c] = append(s.clients[c], st)
	s.addrs[addr]++
	s.total++
	return st
}

func (s *streams) leave(st *openStream) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i := slices.Index(s.clients[st.client], st); i >= 0 {
		s.clients[st.client] = slices.Delete(s.clients[st.client], i, i+1)
	}
	if len(s.clients[st.client]) == 0 {
		delete(s.clients, st.client)
	}
	s.addrs[st.addr]--
	if s.addrs[st.addr] == 0 {
		delete(s.addrs, st.addr)
	}
	s.total--
}
