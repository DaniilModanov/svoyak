package httpapi

import (
	"errors"
	"net/http"
	"time"
)

// Timeouts bound how long one connection may hold the server. Most requests
// are small JSON calls and live within Read/Write; the SSE stream, pack
// uploads and media downloads extend their own deadlines per request through
// http.ResponseController.
type Timeouts struct {
	ReadHeader  time.Duration // request line and headers
	Read        time.Duration // whole request, body included (uploads get Upload)
	Write       time.Duration // whole response (SSE and media override it)
	Idle        time.Duration // keep-alive wait for the next request
	Upload      time.Duration // reading an uploaded pack
	Media       time.Duration // no progress in sending a media file; a client stalled longer is dropped
	MediaTotal  time.Duration // sending one media file, however slowly it is read
	StreamWrite time.Duration // one SSE event; a client stalled longer is dropped
	Ping        time.Duration // SSE heartbeat, also keeps proxies from closing the stream
	Shutdown    time.Duration // the whole graceful shutdown, whatever requests are running
}

// DefaultTimeouts suits a game played over the internet: JSON calls are
// tiny, while a pack upload or a video may take minutes on a slow link.
func DefaultTimeouts() Timeouts {
	return Timeouts{
		ReadHeader:  10 * time.Second,
		Read:        30 * time.Second,
		Write:       30 * time.Second,
		Idle:        2 * time.Minute,
		Upload:      10 * time.Minute,
		Media:       10 * time.Minute,
		MediaTotal:  time.Hour,
		StreamWrite: 30 * time.Second,
		Ping:        20 * time.Second,
		// Docker kills a container 10 s after asking it to stop.
		Shutdown: 8 * time.Second,
	}
}

// withDefaults fills zero fields from DefaultTimeouts.
func (t Timeouts) withDefaults() Timeouts {
	d := DefaultTimeouts()
	for _, f := range []struct{ v, def *time.Duration }{
		{&t.ReadHeader, &d.ReadHeader},
		{&t.Read, &d.Read},
		{&t.Write, &d.Write},
		{&t.Idle, &d.Idle},
		{&t.Upload, &d.Upload},
		{&t.Media, &d.Media},
		{&t.MediaTotal, &d.MediaTotal},
		{&t.StreamWrite, &d.StreamWrite},
		{&t.Ping, &d.Ping},
		{&t.Shutdown, &d.Shutdown},
	} {
		if *f.v <= 0 {
			*f.v = *f.def
		}
	}
	return t
}

// HTTPServer returns an http.Server for s with the configured timeouts.
// Long-lived handlers widen their own deadlines, so a global WriteTimeout is
// safe even with SSE.
func (s *Server) HTTPServer() *http.Server {
	t := s.opt.Timeouts
	return &http.Server{
		Handler:           s,
		ReadHeaderTimeout: t.ReadHeader,
		ReadTimeout:       t.Read,
		WriteTimeout:      t.Write,
		IdleTimeout:       t.Idle,
	}
}

// setReadDeadline and setWriteDeadline move the connection deadline for this
// request; a zero time removes it. Writers that cannot do it (httptest
// recorders) are left alone.
func setReadDeadline(w http.ResponseWriter, t time.Time) error {
	return ignoreUnsupported(http.NewResponseController(w).SetReadDeadline(t))
}

func setWriteDeadline(w http.ResponseWriter, t time.Time) error {
	return ignoreUnsupported(http.NewResponseController(w).SetWriteDeadline(t))
}

func ignoreUnsupported(err error) error {
	if errors.Is(err, http.ErrNotSupported) {
		return nil
	}
	return err
}
