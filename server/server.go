// Package server — HTTP-слой: список пакетов и комнат, вход в комнату,
// поток состояния (Server-Sent Events), приём действий и раздача медиа из .siq.
package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"svoyak/game"
)

const (
	bytesPerMB  = 1 << 20
	maxJSONBody = 1 << 20 // тело любого JSON-запроса
)

// Options — настройки сервера. Нулевые поля получают значения по умолчанию.
type Options struct {
	PacksDir    string        // папка с .siq (по умолчанию game_examples)
	UploadDir   string        // куда сохранять загруженные пакеты
	Static      fs.FS         // веб-клиент
	Game        game.Config   // тайминги
	MaxUpload   int64         // предел размера загрузки, байт
	MaxUploads  int           // сколько загруженных пакетов держать на диске
	UploadTTL   time.Duration // сколько ждать, пока загруженный пакет возьмут в комнату
	RoomIdleTTL time.Duration // через сколько удалять пустую комнату
	Timeouts    Timeouts      // таймауты HTTP; нулевые поля — из DefaultTimeouts
}

// Server обслуживает HTTP API, поток состояния и веб-клиент.
type Server struct {
	opt   Options
	packs *PackStore
	mux   *http.ServeMux
	// handler is mux wrapped in headers common to all responses.
	handler http.Handler

	mu    sync.RWMutex
	rooms map[string]*game.Room
}

// New создаёт сервер и запускает фоновую уборку комнат и загрузок.
func New(opt Options) (*Server, error) {
	if opt.MaxUpload == 0 {
		opt.MaxUpload = 256 << 20
	}
	if opt.MaxUploads == 0 {
		opt.MaxUploads = 32
	}
	if opt.UploadTTL == 0 {
		opt.UploadTTL = 15 * time.Minute
	}
	if opt.RoomIdleTTL == 0 {
		opt.RoomIdleTTL = 30 * time.Minute
	}
	opt.Timeouts = opt.Timeouts.withDefaults()
	ps, err := NewPackStore(opt.PacksDir, opt.UploadDir, opt.MaxUploads)
	if err != nil {
		return nil, err
	}
	s := &Server{opt: opt, packs: ps, mux: http.NewServeMux(), rooms: map[string]*game.Room{}}
	s.routes()
	s.handler = withSecurityHeaders(s.mux)
	go s.janitor()
	return s, nil
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.handler.ServeHTTP(w, r) }

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/packs", s.handlePacks)
	s.mux.HandleFunc("POST /api/packs", s.handleUpload)
	s.mux.HandleFunc("GET /api/rooms", s.handleRooms)
	s.mux.HandleFunc("POST /api/rooms", s.handleCreate)
	s.mux.HandleFunc("GET /api/rooms/{id}", s.handleRoom)
	s.mux.HandleFunc("POST /api/rooms/{id}/join", s.handleJoin)
	s.mux.HandleFunc("GET /api/rooms/{id}/events", s.handleEvents)
	s.mux.HandleFunc("POST /api/rooms/{id}/action", s.handleAction)
	s.mux.Handle("GET /api/rooms/{id}/media", withCSP(mediaCSP, http.HandlerFunc(s.handleMedia)))
	s.mux.Handle("/", withCSP(appCSP, spa(s.opt.Static)))
}

// ---- пакеты ----

func (s *Server) handlePacks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.packs.List())
}

func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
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
		if !strings.EqualFold(path.Ext(name), ".siq") {
			writeErr(w, http.StatusBadRequest, "Нужен файл с расширением .siq")
			return
		}
		info, err := s.packs.Add(part, name)
		if errors.Is(err, ErrTooManyUploads) {
			writeErr(w, http.StatusServiceUnavailable, err.Error())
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

type createReq struct {
	UserName   string    `json:"userName"`
	RoomName   string    `json:"roomName"`
	Password   string    `json:"password"`
	PackID     string    `json:"packId"`
	MaxPlayers int       `json:"maxPlayers"`
	Role       game.Role `json:"role"`
}

type joinResp struct {
	RoomID string `json:"roomId"`
	Token  string `json:"token"`
}

func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if !readJSON(w, r, &req) {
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
	room := game.NewRoom(req.RoomName, req.Password, pack, req.MaxPlayers, s.opt.Game)
	c, err := room.Join(req.UserName, req.Role, req.Password)
	if err != nil {
		room.Close()
		s.packs.Release(pack)
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.mu.Lock()
	s.rooms[room.ID] = room
	s.mu.Unlock()
	log.Printf("комната %s «%s» создана, пакет «%s»", room.ID, room.Name, pack.Name())
	writeJSON(w, http.StatusOK, joinResp{RoomID: room.ID, Token: c.Token})
}

type roomResp struct {
	Room   game.RoomInfo `json:"room"`
	Member bool          `json:"member"`
}

func (s *Server) handleRoom(w http.ResponseWriter, r *http.Request) {
	room := s.room(w, r)
	if room == nil {
		return
	}
	writeJSON(w, http.StatusOK, roomResp{
		Room:   room.Info(),
		Member: room.ClientByToken(r.URL.Query().Get("token")) != nil,
	})
}

type joinReq struct {
	UserName string    `json:"userName"`
	Password string    `json:"password"`
	Role     game.Role `json:"role"`
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	room := s.room(w, r)
	if room == nil {
		return
	}
	var req joinReq
	if !readJSON(w, r, &req) {
		return
	}
	c, err := room.Join(req.UserName, req.Role, req.Password)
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
	room := s.room(w, r)
	if room == nil {
		return
	}
	c := room.ClientByToken(r.URL.Query().Get("token"))
	if c == nil {
		writeErr(w, http.StatusForbidden, "Вы не участник этой комнаты")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "Потоковая передача не поддерживается")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")

	st := &stream{w: w, flusher: flusher, timeouts: s.opt.Timeouts}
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
}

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
// client disconnects.
func (st *stream) run(ctx context.Context, updates <-chan struct{}, view func() game.View) {
	ping := time.NewTicker(st.timeouts.Ping)
	defer ping.Stop()
	for {
		event := ": ping\n\n"
		select {
		case <-ctx.Done():
			return
		case <-ping.C:
		case <-updates:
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
	c := room.ClientByToken(r.URL.Query().Get("token"))
	if c == nil {
		writeErr(w, http.StatusForbidden, "Вы не участник этой комнаты")
		return
	}
	var a game.Action
	if !readJSON(w, r, &a) {
		return
	}
	if err := room.Do(c, a); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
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
	p := r.URL.Query().Get("p")
	f, err := room.Media(r.Context(), p)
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
	w.Header().Set("Cache-Control", "private, max-age=3600")
	mw := &mediaWriter{ResponseWriter: w, stall: s.opt.Timeouts.Media}
	mw.extend()
	http.ServeContent(mw, r, path.Base(p), time.Time{}, f)
}

// mediaWriter moves the write deadline with every piece of the file sent. A
// player reads a long video at the pace it is watched, so there is no limit
// on the whole response, only on how long the client may accept nothing.
type mediaWriter struct {
	http.ResponseWriter

	stall time.Duration
}

func (w *mediaWriter) Write(p []byte) (int, error) {
	w.extend()
	return w.ResponseWriter.Write(p) //nolint:wrapcheck // обёртка прозрачна: ошибку соединения отдаём как есть
}

func (w *mediaWriter) extend() {
	if err := setWriteDeadline(w.ResponseWriter, time.Now().Add(w.stall)); err != nil {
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
	for now := range time.Tick(time.Minute) {
		s.sweep(now)
	}
}

func (s *Server) sweep(now time.Time) {
	var gone []*game.Room
	s.mu.Lock()
	for id, room := range s.rooms {
		if room.Idle(s.opt.RoomIdleTTL) {
			delete(s.rooms, id)
			gone = append(gone, room)
		}
	}
	s.mu.Unlock()
	for _, room := range gone {
		room.Close()
		s.packs.Release(room.Pack())
		log.Printf("комната %s удалена: пустует", room.ID)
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

type errorResp struct {
	Error string `json:"error"`
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, errorResp{Error: msg})
}
