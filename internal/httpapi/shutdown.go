package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"
)

// This file is about how the server ends. Timeouts.Shutdown limits all of it:
//
//  0. Games are put on pause, so that nobody loses a turn while disconnected.
//  1. New connections are refused, event streams say goodbye and end.
//  2. Running requests get most of the time to finish. Those that do not (a
//     slow upload or video) are cut off.
//  3. Nobody uses rooms and packs any more: games are saved for the last time,
//     timers stop, uploads are deleted, except the packs of saved games. A
//     disk that does not answer is not waited for: what the last round of
//     saving has written stays, and the rest is left for the next start.

// errStillRunning means that some request did not end even after its
// connection was closed. Uploads it may be using are left for the next start.
var errStillRunning = errors.New("запросы не завершились вовремя")

// Serve answers requests from ln until ctx is done and then shuts the server
// down. It returns nil after a clean stop, also if slow requests had to be cut
// off. The server cannot be used again.
func (s *Server) Serve(ctx context.Context, ln net.Listener) error {
	hs := s.HTTPServer()
	hs.RegisterOnShutdown(s.stop) // by then nobody can connect again
	failed := make(chan error, 1)
	go func() { failed <- hs.Serve(ln) }()

	var err error
	select {
	case err = <-failed:
		err = fmt.Errorf("приём соединений: %w", err)
	case <-ctx.Done():
	}
	return errors.Join(err, s.shutdown(context.WithoutCancel(ctx), hs))
}

func (s *Server) shutdown(ctx context.Context, hs *http.Server) error {
	total := s.opt.Timeouts.Shutdown
	ctx, cancel := context.WithTimeout(ctx, total)
	defer cancel()
	s.suspendRooms()
	finishRequests(ctx, hs, total*3/4) //nolint:mnd // остаток — на завершение оборванных запросов и уборку
	s.stop()
	// A stuck request must not take the time of the last save.
	//nolint:mnd // половина того, что осталось после finishRequests
	drainCtx, cancelDrain := context.WithTimeout(ctx, total/8)
	defer cancelDrain()
	if err := errors.Join(s.requests.drain(drainCtx), s.finishSaving(ctx)); err != nil {
		return err
	}
	select {
	case <-s.janitorDone:
	case <-ctx.Done(): // it may be waiting for the disk too
		return errSaveStuck
	}
	s.closeRooms()
	s.packs.Close()
	return nil
}

func (s *Server) closeRooms() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, room := range s.rooms {
		room.Close()
		if s.saves != nil {
			s.packs.Detach(room.Pack())
		}
	}
	for _, room := range s.closed { // their saves are still there
		s.packs.Detach(room.Pack())
	}
	s.rooms, s.owners, s.closed = nil, nil, nil
}

// finishRequests lets running requests finish for as long as patience, and
// then closes their connections.
func finishRequests(ctx context.Context, hs *http.Server, patience time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	err := hs.Shutdown(ctx)
	if err == nil {
		return
	}
	if errors.Is(err, context.DeadlineExceeded) {
		log.Printf("остановка: за %v завершились не все запросы, обрываем оставшиеся", patience)
	} else {
		log.Printf("остановка: %v", err)
	}
	if err := hs.Close(); err != nil {
		log.Printf("остановка: %v", err)
	}
}

// inflight counts running requests. Unlike http.Server.Shutdown it also knows
// when the handlers of closed connections have returned.
type inflight struct {
	mu     sync.Mutex
	n      int
	closed bool
	idle   chan struct{} // closed when there are none and will be none
}

func newInflight() *inflight { return &inflight{idle: make(chan struct{})} }

// enter reports whether a request may run; if so, it must leave.
func (f *inflight) enter() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return false
	}
	f.n++
	return true
}

func (f *inflight) leave() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.closed && f.n == 0 {
		close(f.idle)
	}
}

// drain lets no more requests in and waits for the running ones. Call it once.
func (f *inflight) drain(ctx context.Context) error {
	f.mu.Lock()
	f.closed = true
	if f.n == 0 {
		close(f.idle)
	}
	f.mu.Unlock()
	select {
	case <-f.idle:
		return nil
	case <-ctx.Done():
		return errStillRunning
	}
}
