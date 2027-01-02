// Package httpapi — HTTP-слой: список пакетов и комнат, вход в комнату,
// поток состояния (Server-Sent Events), приём действий и раздача медиа из .siq.
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/usecase/game"
)

const (
	bytesPerMB  = 1 << 20
	maxJSONBody = 1 << 20 // тело любого JSON-запроса
)

// Options — настройки сервера. Нулевые поля получают значения по умолчанию.
type Options struct {
	PacksDir    string        // папка с .siq (по умолчанию game_examples)
	UploadDir   string        // куда сохранять загруженные пакеты
	SaveDir     string        // куда сохранять игры (saves.go); пусто — не сохранять
	SaveEvery   time.Duration // как часто записывать изменившиеся игры
	Static      fs.FS         // веб-клиент
	Game        entity.Config // тайминги
	MaxUpload   int64         // предел размера загрузки, байт
	MaxUploads  int           // сколько загруженных пакетов держать на диске
	MaxStored   int64         // сколько места они могут занять вместе, байт
	UploadTTL   time.Duration // сколько ждать, пока загруженный пакет возьмут в комнату
	RoomIdleTTL time.Duration // через сколько удалять комнату, если за столом никого нет в сети
	RoomQuiet   time.Duration // через сколько удалять комнату, где есть люди, но никто ничего не делает
	Timeouts    Timeouts      // таймауты HTTP; нулевые поля — из DefaultTimeouts
	Limits      Limits        // ограничения на посетителя; нулевые поля — из DefaultLimits

	// ClientIPHeader — заголовок, в котором прокси или туннель передаёт адрес
	// игрока. Пусто — заголовкам не верим.
	ClientIPHeader string
	// TrustedProxies — адреса, с которых принимается ClientIPHeader
	// (по умолчанию этот же компьютер).
	TrustedProxies []netip.Prefix
	// HostKey — ключ, без которого нельзя загружать пакеты, создавать комнаты и
	// смотреть их списки (host.go). Пусто — можно всем, как в локальной сети.
	HostKey string
	// Instance — метка запуска, её возвращает GET /api/host.
	Instance string
}

// Server обслуживает HTTP API, поток состояния и веб-клиент.
type Server struct {
	opt   Options
	packs *PackStore
	mux   *http.ServeMux
	// handler is mux wrapped in headers common to all responses.
	handler http.Handler

	addrs     *clientAddrs
	joins     *limiter
	passwords *limiter
	creates   *limiter
	uploads   *limiter
	uploading *gate
	media     *gate
	actions   *limiter
	calls     *limiter // all other API requests
	hostKeys  *limiter
	streams   *streams

	// creating is held from the check of the room limits until the new room is
	// in the map, so that simultaneous requests cannot slip past them.
	creating sync.Mutex

	// stopping is closed when the server begins to shut down: event streams and
	// the janitor end. See shutdown.go.
	stopping    chan struct{}
	stop        func() // closes stopping, once
	janitorDone chan struct{}
	requests    *inflight
	saves       *roomSaves // nil — games are not saved

	mu     sync.RWMutex
	rooms  map[string]*game.Room
	owners map[string]clientAddr // room ID → where it was created from
	// closed are rooms that are gone, but their saves are not yet: until then
	// they hold on to their packs. See saves.go.
	closed map[string]*game.Room
}

// withDefaults fills in what is not set.
func (o *Options) withDefaults() Options {
	opt := *o
	if opt.MaxUpload == 0 {
		opt.MaxUpload = 256 << 20
	}
	if opt.MaxUploads == 0 {
		opt.MaxUploads = 32
	}
	if opt.MaxStored == 0 {
		opt.MaxStored = 4 << 30
	}
	if opt.RoomQuiet == 0 {
		opt.RoomQuiet = 12 * time.Hour
	}
	if opt.UploadTTL == 0 {
		opt.UploadTTL = 15 * time.Minute
	}
	if opt.RoomIdleTTL == 0 {
		opt.RoomIdleTTL = 30 * time.Minute
	}
	if opt.TrustedProxies == nil {
		opt.TrustedProxies = loopbackProxies()
	}
	if opt.SaveEvery == 0 {
		opt.SaveEvery = time.Second
	}
	opt.Timeouts = opt.Timeouts.withDefaults()
	opt.Limits = opt.Limits.withDefaults()
	return opt
}

// New создаёт сервер, возвращает сохранённые комнаты и запускает фоновую уборку
// комнат и загрузок.
func New(options *Options) (*Server, error) {
	opt := options.withDefaults()
	if opt.HostKey != "" {
		if err := checkHostKey(opt.HostKey); err != nil {
			return nil, err
		}
	}
	ps, err := NewPackStore(opt.PacksDir, opt.UploadDir, opt.MaxUploads, opt.MaxStored)
	if err != nil {
		return nil, err
	}
	lim := opt.Limits
	s := &Server{
		opt: opt, packs: ps, mux: http.NewServeMux(),
		addrs:     &clientAddrs{header: opt.ClientIPHeader, proxies: opt.TrustedProxies},
		joins:     newLimiter(lim.Join, maxBuckets),
		passwords: newLimiter(lim.Password, maxBuckets),
		creates:   newLimiter(lim.Create, maxBuckets),
		uploads:   newLimiter(lim.Upload, maxBuckets),
		uploading: newGate(lim.UploadsPerAddr, 0),
		media:     newGate(lim.MediaPerAddr, lim.Unpack),
		actions:   newLimiter(lim.Action, maxBuckets),
		calls:     newLimiter(lim.Call, maxBuckets),
		hostKeys:  newLimiter(lim.HostKey, maxBuckets),
		streams:   newStreams(&lim),
		rooms:     map[string]*game.Room{},
		owners:    map[string]clientAddr{},
		closed:    map[string]*game.Room{},
	}
	s.stopping, s.janitorDone, s.requests = make(chan struct{}), make(chan struct{}), newInflight()
	s.stop = sync.OnceFunc(func() { close(s.stopping) })
	s.routes()
	s.handler = withSecurityHeaders(s.mux)
	s.restoreRooms()
	go s.janitor()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !s.requests.enter() {
		writeErr(w, http.StatusServiceUnavailable, "Сервер остановлен")
		return
	}
	defer s.requests.leave()
	s.handler.ServeHTTP(w, r)
}

func (s *Server) routes() {
	for pattern, handle := range map[string]http.HandlerFunc{
		"GET /api/host":              s.handleHost,
		"POST /api/host":             s.hostOnly(s.handleHostCheck),
		"GET /api/packs":             s.hostOnly(s.handlePacks),
		"POST /api/packs":            s.hostOnly(s.handleUpload),
		"GET /api/timers":            s.handleTimers,
		"GET /api/rooms":             s.hostOnly(s.handleRooms),
		"POST /api/rooms":            s.hostOnly(s.handleCreate),
		"GET /api/rooms/{id}":        s.handleRoom,
		"POST /api/rooms/{id}/join":  s.handleJoin,
		"GET /api/rooms/{id}/events": s.handleEvents,
	} {
		s.mux.HandleFunc(pattern, s.limited(s.calls, handle))
	}
	// Actions are counted apart: whatever the pages load, the button works.
	s.mux.HandleFunc("POST /api/rooms/{id}/action", s.limited(s.actions, s.handleAction))
	s.mux.Handle("GET /api/rooms/{id}/media", withCSP(mediaCSP, http.HandlerFunc(s.handleMedia)))
	s.mux.Handle("/", withCSP(appCSP, spa(s.opt.Static)))
}

// ---- пакеты ----

func (s *Server) handlePacks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.packs.List())
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	addr := s.addrs.of(r)
	if s.uploading.enter(addr) == nil {
		s.refuseUpload(w, r, retryBusy, "Слишком много загрузок одновременно")
		return
	}
	defer s.uploading.leave(addr)
	if wait := s.uploads.take(addr, time.Now()); wait > 0 {
		s.refuseUpload(w, r, wait, "Слишком много загрузок")
		return
	}
	s.receivePack(w, r)
}

func (s *Server) receivePack(w http.ResponseWriter, r *http.Request) {
	// A pack may be hundreds of megabytes. Both deadlines need widening:
	// WriteTimeout counts from the end of the headers, so a long body read
	// would otherwise leave no time to send the response.
	until := time.Now().Add(s.opt.Timeouts.Upload)
	if err := setReadDeadline(w, until); err != nil {
		log.Printf("upload: read deadline: %v", err)
	}
	if err := setWriteDeadline(w, until.Add(s.opt.Timeouts.Write)); err != nil {
		log.Printf("upload: write deadline: %v", err)
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.opt.MaxUpload)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Ожидается файл .siq")
		return
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			writeErr(w, http.StatusBadRequest, "Файл не передан")
			return
		}
		if part.FormName() != "file" {
			continue
		}
		name := part.FileName()
		if !strings.EqualFold(path.Ext(name), packExt) {
			writeErr(w, http.StatusBadRequest, "Нужен файл с расширением .siq")
			return
		}
		info, err := s.packs.Add(part, name)
		if errors.Is(err, ErrTooManyUploads) || errors.Is(err, errNoSpace) {
			s.refuseUpload(w, r, retryRooms, "Сервер перегружен загрузками")
			return
		}
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(w, http.StatusRequestEntityTooLarge,
				fmt.Sprintf("Пакет больше %d МБ", s.opt.MaxUpload/bytesPerMB))
			return
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, info)
		return
	}
}

// refuseUpload answers an upload over a limit. A browser reads the answer only
// after sending the file, and a connection closed before that looks to it like
// a network failure, so the file is received first, for as long as an ordinary
// request may take, and thrown away.
func (s *Server) refuseUpload(w http.ResponseWriter, r *http.Request, wait time.Duration, msg string) {
	until := time.Now().Add(s.opt.Timeouts.Read)
	if err := setReadDeadline(w, until); err != nil {
		log.Printf("upload: read deadline: %v", err)
	}
	if err := setWriteDeadline(w, until.Add(s.opt.Timeouts.Write)); err != nil {
		log.Printf("upload: write deadline: %v", err)
	}
	if _, err := io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, s.opt.MaxUpload)); err != nil {
		log.Printf("upload: лишняя загрузка не дочитана: %v", err)
	}
	writeTooMany(w, wait, msg)
}

// ---- комнаты ----

func (s *Server) handleRooms(w http.ResponseWriter, _ *http.Request) {
	s.mu.RLock()
	list := make([]game.RoomInfo, 0, len(s.rooms))
	for _, room := range s.rooms {
		list = append(list, room.Info())
	}
	s.mu.RUnlock()
	slices.SortFunc(list, func(a, b game.RoomInfo) int { return strings.Compare(a.Name, b.Name) })
	writeJSON(w, http.StatusOK, list)
}

// handleTimers tells the client which timers a new room may have.
func (s *Server) handleTimers(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.opt.Game.TimerOptions())
}

type createReq struct {
	UserName   string      `json:"userName"`
	RoomName   string      `json:"roomName"`
	Password   string      `json:"password"`
	PackID     string      `json:"packId"`
	MaxPlayers int         `json:"maxPlayers"`
	Role       entity.Role `json:"role"`
	// Timers may be left out: the room then keeps the server's timings.
	Timers *entity.TimerSettings `json:"timers,omitempty"`
}

type joinResp struct {
	RoomID string `json:"roomId"`
	Token  string `json:"token"`
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	addr := s.addrs.of(r)
	if wait := s.creates.take(addr, time.Now()); wait > 0 {
		writeTooMany(w, wait, "Слишком много новых комнат")
		return
	}
	var req createReq
	if !readJSON(w, r, &req) {
		return
	}
	cfg, err := s.opt.Game.WithTimers(req.Timers)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.creating.Lock()
	defer s.creating.Unlock()
	if msg := s.roomsFull(addr); msg != "" {
		writeTooMany(w, retryRooms, msg)
		return
	}
	pack, err := s.packs.Take(req.PackID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.MaxPlayers == 0 {
		req.MaxPlayers = 3
	}
	room := game.NewRoom(req.RoomName, req.Password, pack, req.MaxPlayers, cfg)
	c, err := room.Join(req.UserName, req.Role, req.Password)
	if err != nil {
		room.Close()
		s.packs.Release(pack)
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	s.rooms[room.ID] = room
	s.owners[room.ID] = addr
	s.mu.Unlock()
	log.Printf("комната %s «%s» создана, пакет «%s»", room.ID, room.Name, pack.Name())
	writeJSON(w, http.StatusOK, joinResp{RoomID: room.ID, Token: c.Token})
}

// roomsFull explains why addr may not create one more room; "" if it may.
func (s *Server) roomsFull(addr clientAddr) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.rooms) >= s.opt.Limits.Rooms {
		return "На сервере слишком много комнат"
	}
	if isShared(addr) {
		return ""
	}
	own := 0
	for _, owner := range s.owners {
		if owner == addr {
			own++
		}
	}
	if own >= s.opt.Limits.RoomsPerAddr {
		return "Вы создали слишком много комнат, пустые скоро удалятся"
	}
	return ""
}

type roomResp struct {
	Room game.RoomInfo `json:"room"`
	// ClientID is set if the request came from a member of the room. It names
	// them in the URL of the event stream.
	ClientID string `json:"clientId,omitempty"`
}

func (s *Server) handleRoom(w http.ResponseWriter, r *http.Request) {
	room := s.room(w, r)
	if room == nil {
		return
	}
	resp := roomResp{Room: room.Info()}
	if c := room.ClientByToken(bearerToken(r)); c != nil {
		resp.ClientID = c.ID
		s.setStreamCookie(w, r, room, c)
	}
	writeJSON(w, http.StatusOK, resp)
}

type joinReq struct {
	UserName string      `json:"userName"`
	Password string      `json:"password"`
	Role     entity.Role `json:"role"`
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	room := s.room(w, r)
	if room == nil {
		return
	}
	addr := s.addrs.of(r)
	if wait := s.joins.take(addr, time.Now()); wait > 0 {
		writeTooMany(w, wait, "Слишком много попыток входа")
		return
	}
	var req joinReq
	if !readJSON(w, r, &req) {
		return
	}
	if room.HasPassword() {
		// Spent before the check, so that parallel guesses cannot all pass,
		// and given back below unless the password was wrong.
		if wait := s.passwords.take(addr, time.Now()); wait > 0 {
			writeTooMany(w, wait, "Слишком много неверных паролей")
			return
		}
	}
	c, err := room.Join(req.UserName, req.Role, req.Password)
	if room.HasPassword() && !errors.Is(err, game.ErrPassword) {
		s.passwords.refund(addr)
	}
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, game.ErrPassword) {
			code = http.StatusForbidden
		}
		writeErr(w, code, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, joinResp{RoomID: room.ID, Token: c.Token})
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if fromOtherSite(r) {
		writeErr(w, http.StatusForbidden, "Запрос с другого сайта")
		return
	}
	room := s.room(w, r)
	if room == nil {
		return
	}
	c := streamClient(r, room)
	if c == nil {
		writeErr(w, http.StatusForbidden, "Вы не участник этой комнаты")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "Потоковая передача не поддерживается")
		return
	}
	open := s.streams.enter(c, s.addrs.of(r))
	if open == nil {
		writeTooMany(w, retryBusy, "Слишком много открытых страниц игры")
		return
	}
	defer s.streams.leave(open)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")

	st := &stream{w: w, flusher: flusher, timeouts: s.opt.Timeouts, stopping: s.stopping, replaced: open.replaced}
	if !st.extend() {
		return
	}
	updates, unsubscribe := room.Subscribe(c)
	defer unsubscribe()
	st.run(r.Context(), updates, func() game.View { return room.View(c) })
}

// stream is one client's SSE connection.
type stream struct {
	w        http.ResponseWriter
	flusher  http.Flusher
	timeouts Timeouts
	stopping <-chan struct{} // closed when the server shuts down
	replaced <-chan struct{} // closed when the client has opened too many
}

// stopEvent tells the client that the server has stopped, as opposed to a
// broken connection. An event without data would not reach the page.
const stopEvent = "event: stop\ndata: {}\n\n"

// replacedEvent makes the browser wait before it reconnects: if the page is
// still open, it and the newer ones would keep replacing each other.
const replacedEvent = "retry: 30000\n\n"

// extend moves the write deadline for the next event. The stream outlives
// WriteTimeout: the deadline is kept one heartbeat plus StreamWrite ahead. A
// healthy client gets a ping before it expires, a stalled one is cut off. (An
// expired ReadTimeout does not end the stream; a disconnect is noticed at the
// next write at the latest.)
func (st *stream) extend() bool {
	if err := setWriteDeadline(st.w, time.Now().Add(st.timeouts.Ping+st.timeouts.StreamWrite)); err != nil {
		log.Printf("events: write deadline: %v", err)
		return false
	}
	return true
}

// send writes one event. It reports false when the client is gone or too slow.
func (st *stream) send(event string) bool {
	if !st.extend() {
		return false
	}
	if _, err := io.WriteString(st.w, event); err != nil {
		return false
	}
	st.flusher.Flush()
	return true
}

// run sends the view after every update, and heartbeats in between, until the
// client disconnects, the room is closed or the server stops.
func (st *stream) run(ctx context.Context, updates <-chan struct{}, view func() game.View) {
	ping := time.NewTicker(st.timeouts.Ping)
	defer ping.Stop()
	for {
		event := ": ping\n\n"
		select {
		case <-ctx.Done():
			return
		case <-st.stopping:
			st.send(stopEvent)
			return
		case <-st.replaced:
			st.send(replacedEvent)
			return
		case <-ping.C:
		case _, ok := <-updates:
			if !ok {
				return
			}
			data, err := json.Marshal(view())
			if err != nil {
				log.Printf("view: %v", err)
				return
			}
			event = "data: " + string(data) + "\n\n"
		}
		if !st.send(event) {
			return
		}
	}
}

func (s *Server) handleAction(w http.ResponseWriter, r *http.Request) {
	room := s.room(w, r)
	if room == nil {
		return
	}
	c := room.ClientByToken(bearerToken(r))
	if c == nil {
		writeErr(w, http.StatusForbidden, "Вы не участник этой комнаты")
		return
	}
	var a entity.Action
	if !readJSON(w, r, &a) {
		return
	}
	if err := room.Do(c, a); err != nil {
		resp := errorResp{Error: err.Error()}
		if errors.Is(err, game.ErrAnswerSent) {
			resp.Code = codeAnswerSent
		}
		writeJSON(w, http.StatusConflict, resp)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMedia(w http.ResponseWriter, r *http.Request) {
	room := s.room(w, r)
	if room == nil {
		return
	}
	if !room.MediaKeyOK(r.URL.Query().Get("k")) {
		writeErr(w, http.StatusForbidden, "Нет доступа к файлам комнаты")
		return
	}
	addr := s.addrs.of(r)
	v := s.media.enter(addr)
	if v == nil {
		writeTooMany(w, retryBusy, "Слишком много файлов одновременно")
		return
	}
	defer s.media.leave(addr)
	p := r.URL.Query().Get("p")
	f, err := room.Media(r.Context(), p, v.unpackTurn)
	if err != nil {
		writeErr(w, http.StatusNotFound, err.Error())
		return
	}
	defer func() {
		if err := f.Close(); err != nil {
			log.Printf("media: %v", err)
		}
	}()
	// Players ask for one range at a time. A list of ranges jumping back and
	// forth would unpack a compressed file anew for each of them, so it is
	// ignored, as RFC 9110 allows: the client gets the whole file.
	if strings.Contains(r.Header.Get("Range"), ",") {
		r.Header.Del("Range")
	}
	// A room never changes its pack, so the file at this address is always the
	// same. Without immutable, some browsers download it anew when the page is
	// refreshed: there is no ETag to ask by.
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	mw := &mediaWriter{
		ResponseWriter: w,
		stall:          s.opt.Timeouts.Media,
		until:          time.Now().Add(s.opt.Timeouts.MediaTotal),
	}
	mw.extend()
	http.ServeContent(mw, r, path.Base(p), time.Time{}, f)
}

// mediaWriter moves the write deadline with every piece of the file sent. A
// player reads a long video at the pace it is watched, so the whole response
// gets far more time than a stall, but not forever: until ends it even if the
// client keeps accepting a few bytes now and then. A player cut off there asks
// for the rest with Range.
type mediaWriter struct {
	http.ResponseWriter

	stall time.Duration
	until time.Time
}

func (w *mediaWriter) Write(p []byte) (int, error) {
	w.extend()
	return w.ResponseWriter.Write(p) //nolint:wrapcheck // обёртка прозрачна: ошибку соединения отдаём как есть
}

func (w *mediaWriter) extend() {
	deadline := time.Now().Add(w.stall)
	if deadline.After(w.until) {
		deadline = w.until
	}
	if err := setWriteDeadline(w.ResponseWriter, deadline); err != nil {
		log.Printf("media: write deadline: %v", err)
	}
}

func (s *Server) room(w http.ResponseWriter, r *http.Request) *game.Room {
	s.mu.RLock()
	room := s.rooms[r.PathValue("id")]
	s.mu.RUnlock()
	if room == nil {
		writeErr(w, http.StatusNotFound, "Комната не найдена")
	}
	return room
}

// janitor раз в минуту убирает пустующие комнаты и невостребованные загрузки.
func (s *Server) janitor() {
	defer close(s.janitorDone)
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-s.stopping:
			return
		case now := <-tick.C:
			s.sweep(now)
		}
	}
}

func (s *Server) sweep(now time.Time) {
	var gone []*game.Room
	s.mu.Lock()
	for id, room := range s.rooms {
		if room.Idle(s.opt.RoomIdleTTL, s.opt.RoomQuiet) {
			delete(s.rooms, id)
			delete(s.owners, id)
			if s.saves != nil {
				s.closed[id] = room
			}
			gone = append(gone, room)
		}
	}
	s.mu.Unlock()
	for _, room := range gone {
		room.Close()
		if s.saves == nil {
			s.packs.Release(room.Pack())
		}
		log.Printf("комната %s удалена: в ней давно не играют", room.ID)
	}
	if len(gone) > 0 {
		s.saveRooms() // deletes the saves, and then the packs
	}
	s.packs.Expire(now, s.opt.UploadTTL)
}

// ---- статика ----

// spa раздаёт клиент; неизвестные пути отдают index.html.
func spa(static fs.FS) http.Handler {
	files := http.FileServer(http.FS(static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" {
			name = "index.html"
		}
		if _, err := fs.Stat(static, name); err != nil {
			r.URL.Path = "/"
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	})
}

// ---- JSON ----

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBody)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "Некорректный запрос")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("json: ответ не отправлен: %v", err) // обычно клиент уже отключился
	}
}

// codeAnswerSent — ответ этого игрока на вопрос уже принят раньше.
const codeAnswerSent = "answerSent"

type errorResp struct {
	Error string `json:"error"`
	Code  string `json:"code,omitempty"` // для отказов, которые клиент отличает от остальных
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, errorResp{Error: msg})
}
