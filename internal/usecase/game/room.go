package game

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"log"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"svoyak/internal/entity"
	"svoyak/internal/randhex"
	"svoyak/internal/siq"
)

// Ошибки входа в комнату. Тексты показываются пользователю как есть.
var (
	ErrPassword = errors.New("Неверный пароль")
	ErrName     = errors.New("Введите имя")
)

const (
	maxRoomPlayers = 12
	maxRoomNameLen = 60  // символов
	maxUserNameLen = 32  // символов
	maxFeedLen     = 200 // записей ленты, более старые отбрасываются

	secretBytes   = 16 // 128 бит: ID комнаты, ключ медиа, токен участника
	clientIDBytes = 8  // ID участника виден всем, секретом не служит
)

// Проверка письменного ответа (seat.verdict, SeatView.Verdict).
const (
	verdictWrong = -1
	verdictNone  = 0
	verdictRight = 1
)

// mediaNotFoundError — путь файла, которого нет в пакете.
type mediaNotFoundError string

func (e mediaNotFoundError) Error() string {
	return fmt.Sprintf("файл %q не найден в пакете", string(e))
}

// Client — участник комнаты (ведущий, игрок или зритель).
type Client struct {
	ID    string
	Token string
	Name  string

	conns  int
	lostAt time.Time // когда закрылось последнее соединение
	subs   map[chan struct{}]struct{}
	away   *away // nil — на связи
	left   *left // nil — места не лишался
}

type seat struct {
	clientID     string
	name         string
	score        int
	tried        bool
	blockedUntil time.Time
	stake        int
	stakeSet     bool
	answer       string
	answerSet    bool
	verdict      int
}

type current struct {
	theme, q      int
	question      *entity.Question
	themeName     string
	kind          string
	price         int
	answerer      int
	fixed         int // игрок, который отвечает без кнопки (-1 — розыгрыш кнопкой)
	noRisk        bool
	reading       bool
	buttonsOpen   bool
	spoken        string
	content       []Content
	answerContent []Content
}

type auction struct {
	bids   map[int]int // место → ставка, -1 — пас
	order  []int       // порядок ставок для истории
	leader int
	amount int
	turn   int
	allIn  bool
}

type secret struct {
	candidates []int
	options    []int
	recipient  int
}

type final struct {
	participants []int
	removed      map[int]bool
	turn         int
	theme        int
}

type written struct {
	participants []int
	final        bool
}

// Room — одна игровая комната. Все методы потокобезопасны.
type Room struct {
	ID       string
	Name     string
	password string
	// mediaKey guards /media: it is only in the views sent to members, so
	// knowing the room ID is not enough to download the pack. Never changes.
	mediaKey string
	cfg      entity.Config
	pack     *Pack

	mu        sync.Mutex
	clients   map[string]*Client
	byToken   map[string]*Client
	hostID    string
	showmanID string
	formerID  string       // чьё место ведущего освободилось и ещё никем не занято
	vote      *showmanVote // nil — ведущий в сети или его место свободно
	seats     []seat
	phase     entity.Phase
	roundIdx  int
	played    map[[2]int]bool
	chooser   int
	cur       *current
	auc       *auction
	sec       *secret
	fin       *final
	wr        *written
	records   []*record // итоги последней начатой игры, по одному на игрока
	feed      []entity.FeedEntry
	timer     *countdown // nil — игру двигают только действия
	timerID   int
	gen       int // меняется, когда таймер останавливают: сработавший раньше не считается
	paused    bool
	pausedAt  time.Time
	// lastActive — когда за столом последний раз кто-то был в сети, lastMove —
	// когда там последний раз что-то сделали. Зрители не считаются: иначе
	// посторонний с открытой страницей держал бы комнату вечно.
	lastActive time.Time
	lastMove   time.Time
	revision   int  // растёт с каждым изменением, которое стоит сохранить (save.go)
	suspended  bool // сервер останавливается: игру больше никто не двигает
	closed     bool // комнату убрали: новые таймеры не заводятся
}

// NewRoom создаёт комнату в лобби. Число мест приводится к допустимому.
func NewRoom(name, password string, pack *Pack, maxPlayers int, cfg entity.Config) *Room {
	maxPlayers = min(max(maxPlayers, 1), maxRoomPlayers)
	name = clip(strings.TrimSpace(name), maxRoomNameLen)
	if name == "" {
		name = "Своя игра"
	}
	if cfg.OfflineTimeout <= 0 {
		cfg.OfflineTimeout = entity.DefaultConfig().OfflineTimeout
	}
	return &Room{
		ID:         randhex.String(secretBytes),
		Name:       name,
		mediaKey:   randhex.String(secretBytes),
		password:   password,
		cfg:        cfg,
		pack:       pack,
		clients:    map[string]*Client{},
		byToken:    map[string]*Client{},
		seats:      make([]seat, maxPlayers),
		phase:      entity.PhaseLobby,
		roundIdx:   -1,
		chooser:    -1,
		lastActive: time.Now(),
		lastMove:   time.Now(),
	}
}

// Join добавляет участника. Если желаемая роль занята, участник становится зрителем.
func (r *Room) Join(name string, role entity.Role, password string) (*Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.passwordOK(password) {
		return nil, ErrPassword
	}
	name = clip(strings.Join(strings.Fields(name), " "), maxUserNameLen)
	if name == "" {
		return nil, ErrName
	}
	name = r.uniqueName(name)
	c := &Client{
		ID:    randhex.String(clientIDBytes),
		Token: randhex.String(secretBytes),
		Name:  name,
		subs:  map[chan struct{}]struct{}{},
	}
	r.clients[c.ID] = c
	r.byToken[c.Token] = c
	if r.hostID == "" {
		r.hostID = c.ID
	}
	switch role {
	case entity.RoleShowman:
		if r.showmanID == "" {
			r.takeShowman(c)
		}
	case entity.RolePlayer:
		if i := r.emptySeat(); i >= 0 {
			r.takeSeat(c, i)
		}
	case entity.RoleViewer: // неизвестная роль — тоже зритель
	}
	r.setAway(c) // до первого подключения; не подключится — место тоже освободится
	r.watchShowman()
	r.systemf("%s входит в комнату как %s", c.Name, r.roleLabel(c))
	r.moved(c)
	r.notify()
	return c, nil
}

// ClientByToken возвращает участника с этим токеном или nil.
func (r *Room) ClientByToken(token string) *Client {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byToken[token]
}

// Subscribe подписывает соединение клиента на изменения состояния. Когда комнату
// закрывают, updates закрывается.
func (r *Room) Subscribe(c *Client) (updates <-chan struct{}, unsubscribe func()) {
	ch := make(chan struct{}, 1)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		close(ch)
		return ch, func() {}
	}
	c.subs[ch] = struct{}{}
	c.conns++
	c.setBack()
	r.returnShowman(c)
	r.freeOverdue() // права создателя могли ждать, пока кто-нибудь появится
	r.checkLoaded()
	r.present(c)
	r.notify()
	return ch, func() {
		r.mu.Lock()
		delete(c.subs, ch)
		c.conns--
		r.present(c)
		if c.conns == 0 {
			r.setAway(c)
			r.lost(c)
			r.freeOverdue() // ушёл ведущий или тот, чьего голоса не хватало
		}
		r.notify()
		r.mu.Unlock()
	}
}

// Pack returns the room's pack. It never changes.
func (r *Room) Pack() *Pack { return r.pack }

// Idle сообщает, что комната больше не нужна: за столом никого нет в сети дольше
// empty или кто-то есть, но дольше quiet никто ничего не делает.
func (r *Room) Idle(empty, quiet time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.clients {
		if c.conns > 0 && r.roleOf(c) != entity.RoleViewer {
			return time.Since(r.lastMove) > quiet
		}
	}
	return time.Since(r.lastActive) > empty
}

// Close останавливает таймеры комнаты насовсем: запрос, который ещё держит
// комнату, новых уже не заведёт.
func (r *Room) Close() {
	r.mu.Lock()
	r.closed = true
	r.stopTimer()
	for _, c := range r.clients {
		c.setBack()
		for ch := range c.subs {
			close(ch) // поток состояния закончится, иначе он держал бы закрытую комнату
		}
		clear(c.subs)
	}
	r.watchShowman()
	r.mu.Unlock()
}

// HasPassword сообщает, закрыта ли комната паролем.
func (r *Room) HasPassword() bool { return r.password != "" }

// Info возвращает сведения для списка комнат.
func (r *Room) Info() RoomInfo {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.infoLocked()
}

// MediaKeyOK reports whether k is the room's media key.
func (r *Room) MediaKeyOK(k string) bool {
	return subtle.ConstantTimeCompare([]byte(k), []byte(r.mediaKey)) == 1
}

// Media открывает медиафайл пакета по логическому пути (например, "Images/a.png").
// Файл читается из архива по мере надобности, целиком в память он не попадает.
// Закрыть его должен вызывающий; когда ctx отменён, долгая перемотка прерывается.
// Перемотка сжатого файла идёт частями, на каждую берётся очередь turn (nil — без очереди).
func (r *Room) Media(ctx context.Context, p string, turn siq.Turn) (io.ReadSeekCloser, error) {
	f, err := r.pack.Archive.MediaReader(ctx, p, turn)
	var missing siq.MediaNotFoundError
	if errors.As(err, &missing) {
		return nil, mediaNotFoundError(p)
	}
	if err != nil {
		return nil, fmt.Errorf("файл %q: %w", p, err)
	}
	return f, nil
}

// present отмечает, что участник за столом был в сети.
func (r *Room) present(c *Client) {
	if r.roleOf(c) != entity.RoleViewer {
		r.lastActive = time.Now()
	}
}

// moved отмечает, что участник за столом что-то сделал.
func (r *Room) moved(c *Client) {
	if r.roleOf(c) != entity.RoleViewer {
		r.lastActive = time.Now()
		r.lastMove = r.lastActive
	}
}

// ---- вспомогательное ----

// passwordOK compares hashes, not the passwords: ConstantTimeCompare returns
// early on different lengths, which would give away the length.
func (r *Room) passwordOK(p string) bool {
	if !r.HasPassword() {
		return true
	}
	got, want := sha256.Sum256([]byte(p)), sha256.Sum256([]byte(r.password))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

func (r *Room) infoLocked() RoomInfo {
	online := 0
	for _, c := range r.clients {
		if c.conns > 0 {
			online++
		}
	}
	return RoomInfo{
		ID:          r.ID,
		Name:        r.Name,
		HasPassword: r.HasPassword(),
		PackName:    r.pack.Name(),
		Players:     len(r.activeSeats()),
		MaxPlayers:  len(r.seats),
		HasShowman:  r.showmanID != "",
		Phase:       r.phase,
		Online:      online,
	}
}

// notify tells everyone that the state has changed.
func (r *Room) notify() {
	r.revision++
	for _, c := range r.clients {
		for ch := range c.subs {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
}

func (r *Room) systemf(format string, args ...any) {
	r.pushFeed(entity.FeedEntry{Kind: "system", Text: fmt.Sprintf(format, args...)})
}

func (r *Room) pushFeed(e entity.FeedEntry) {
	e.Time = time.Now().UnixMilli()
	r.feed = append(r.feed, e)
	if len(r.feed) > maxFeedLen {
		r.feed = r.feed[len(r.feed)-maxFeedLen:]
	}
}

// timerFunc wraps fn to run in a timer goroutine, unless the timer turns out
// to be cancelled by the time it gets the lock.
func (r *Room) timerFunc(current func() bool, fn func()) func() {
	return func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		defer func() {
			if v := recover(); v != nil {
				r.timerPanicked(v)
			}
		}()
		if !current() {
			return
		}
		fn()
		r.freeOverdue()
		r.checkLoaded()
		r.notify()
	}
}

// timerPanicked handles a panic recovered in a timer goroutine, which would
// otherwise kill the whole server: the error is logged with a stack, the room
// is ended and players are notified. It must be called while r.mu is held,
// from the deferred function, so that the stack still shows the panic.
func (r *Room) timerPanicked(v any) {
	log.Printf("комната %s: паника в таймере: %v\n%s", r.ID, v, debug.Stack())
	defer func() {
		if v := recover(); v != nil {
			log.Printf("комната %s: паника при остановке игры: %v", r.ID, v)
		}
	}()
	r.systemf("Внутренняя ошибка сервера — игра остановлена")
	r.gameOver()
	r.notify()
}

func (r *Room) uniqueName(name string) string {
	taken := func(n string) bool {
		for _, c := range r.clients {
			if strings.EqualFold(c.Name, n) {
				return true
			}
		}
		return false
	}
	if !taken(name) {
		return name
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s %d", name, i)
		if !taken(n) {
			return n
		}
	}
}

func (r *Room) emptySeat() int {
	for i, s := range r.seats {
		if s.clientID == "" {
			return i
		}
	}
	return -1
}

func (r *Room) activeSeats() []int {
	var out []int
	for i, s := range r.seats {
		if s.clientID != "" {
			out = append(out, i)
		}
	}
	return out
}

func (r *Room) seatOf(c *Client) int {
	for i, s := range r.seats {
		if s.clientID == c.ID {
			return i
		}
	}
	return -1
}

func (r *Room) roleOf(c *Client) entity.Role {
	if c.ID == r.showmanID {
		return entity.RoleShowman
	}
	if r.seatOf(c) >= 0 {
		return entity.RolePlayer
	}
	return entity.RoleViewer
}

func (r *Room) roleLabel(c *Client) string {
	switch r.roleOf(c) {
	case entity.RoleShowman:
		return "ведущий"
	case entity.RolePlayer:
		return "игрок"
	case entity.RoleViewer:
	}
	return "зритель"
}

func (r *Room) online(id string) bool {
	c := r.clients[id]
	return c != nil && c.conns > 0
}

func (r *Room) seatName(i int) string {
	if i < 0 || i >= len(r.seats) {
		return "—"
	}
	return r.seats[i].name
}

func (r *Room) mediaURL(p string) string {
	return "/api/rooms/" + r.ID + "/media?p=" + url.QueryEscape(p) + "&k=" + r.mediaKey
}

func (r *Room) buildContent(items []entity.Item) []Content {
	out := make([]Content, 0, len(items))
	for _, it := range items {
		c := Content{Kind: it.Kind(), Placement: it.Placement}
		v := strings.TrimSpace(it.Value)
		switch {
		case c.Kind == entity.ItemText:
			if v == "" {
				continue
			}
			c.Text = v
		case it.IsRef:
			// No URL — the file is not in the pack, there is nothing to wait for.
			if _, ok := r.pack.Archive.Media(it.MediaPath()); ok {
				c.URL = r.mediaURL(it.MediaPath())
			}
		default:
			c.URL = v
		}
		out = append(out, c)
	}
	return out
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
