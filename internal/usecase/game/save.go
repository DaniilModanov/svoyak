package game

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"svoyak/internal/entity"
)

// This file turns a room into data that outlives the process, and back.
//
// Moments in time are saved as what is left of them, so the time the server
// was down does not count. What the pack says (texts, media, right answers) is
// not saved: only which question it is.

// Errors in saved data. None of them quotes it: it holds tokens and passwords.
var (
	errSaveBroken  = errors.New("сохранение повреждено")
	errSaveMembers = fmt.Errorf("%w: участники комнаты", errSaveBroken)
	errSaveSeats   = fmt.Errorf("%w: места", errSaveBroken)
	errSaveCell    = fmt.Errorf("%w: такого вопроса нет в пакете", errSaveBroken)
	errSavePhase   = fmt.Errorf("%w: фаза игры не сходится с остальным", errSaveBroken)
)

// Saved is a room as it is written to disk. It shares nothing that changes
// with the room, so it may be encoded without holding the game.
type Saved struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Password string          `json:"password,omitempty"`
	MediaKey string          `json:"mediaKey"`
	Config   entity.Config   `json:"config"`
	Host     string          `json:"host"`
	Showman  string          `json:"showman,omitempty"`
	Former   string          `json:"former,omitempty"` // whose showman's place is free; saves of older versions lack it
	Clients  []savedClient   `json:"clients"`
	Seats    []savedSeat     `json:"seats"`
	Phase    entity.Phase    `json:"phase"`
	Round    int             `json:"round"`
	Played   [][2]int        `json:"played,omitempty"`
	Chooser  int             `json:"chooser"`
	Question *savedQuestion  `json:"question,omitempty"`
	Auction  *savedAuction   `json:"auction,omitempty"`
	Secret   *savedSecret    `json:"secret,omitempty"`
	Final    *savedFinal     `json:"final,omitempty"`
	Written  *savedWritten   `json:"written,omitempty"`
	Records  []savedRecord   `json:"records,omitempty"`
	Feed     []FeedEntry     `json:"feed,omitempty"`
	Timer    *savedCountdown `json:"timer,omitempty"`
	TimerID  int             `json:"timerId"`
}

type savedClient struct {
	ID    string     `json:"id"`
	Token string     `json:"token"`
	Name  string     `json:"name"`
	Left  *savedLeft `json:"left,omitempty"`
}

type savedLeft struct {
	Role      entity.Role `json:"role"`
	ByShowman bool        `json:"byShowman,omitempty"`
	Score     int         `json:"score"`
	Host      bool        `json:"host,omitempty"`  // the creator's rights went with the place
	Tried     bool        `json:"tried,omitempty"` // has already answered the current question
}

type savedSeat struct {
	Client    string        `json:"client,omitempty"` // empty — a free seat
	Score     int           `json:"score,omitempty"`
	Tried     bool          `json:"tried,omitempty"`
	Blocked   time.Duration `json:"blocked,omitempty"` // left of the false start penalty
	Stake     int           `json:"stake,omitempty"`
	StakeSet  bool          `json:"stakeSet,omitempty"`
	Answer    string        `json:"answer,omitempty"`
	AnswerSet bool          `json:"answerSet,omitempty"`
	Verdict   int           `json:"verdict,omitempty"`
}

type savedQuestion struct {
	Theme       int    `json:"theme"`
	Index       int    `json:"index"`
	Price       int    `json:"price"`
	Answerer    int    `json:"answerer"`
	Fixed       int    `json:"fixed"`
	NoRisk      bool   `json:"noRisk,omitempty"`
	Reading     bool   `json:"reading,omitempty"`
	ButtonsOpen bool   `json:"buttonsOpen,omitempty"`
	Spoken      string `json:"spoken,omitempty"`
	Shown       bool   `json:"shown,omitempty"` // the question itself was shown, not only its price
}

type savedAuction struct {
	Bids   map[int]int `json:"bids"`
	Order  []int       `json:"order,omitempty"`
	Leader int         `json:"leader"`
	Amount int         `json:"amount"`
	Turn   int         `json:"turn"`
	AllIn  bool        `json:"allIn,omitempty"`
}

type savedSecret struct {
	Candidates []int `json:"candidates"`
	Options    []int `json:"options,omitempty"`
	Recipient  int   `json:"recipient"`
}

type savedFinal struct {
	Participants []int `json:"participants"`
	Removed      []int `json:"removed,omitempty"`
	Turn         int   `json:"turn"`
	Theme        int   `json:"theme"`
}

type savedWritten struct {
	Participants []int `json:"participants"`
	Final        bool  `json:"final,omitempty"`
}

type savedRecord struct {
	Client string      `json:"client"`
	Score  int         `json:"score"`
	Rounds map[int]int `json:"rounds,omitempty"`
	Edits  int         `json:"edits,omitempty"`
	Right  int         `json:"right,omitempty"`
	Wrong  int         `json:"wrong,omitempty"`
	Best   *savedTaken `json:"best,omitempty"`
	Gone   bool        `json:"gone,omitempty"`
}

type savedTaken struct {
	Theme string `json:"theme"`
	Price int    `json:"price"`
}

type savedCountdown struct {
	Full  time.Duration `json:"full"`
	Added time.Duration `json:"added,omitempty"`
	Rest  time.Duration `json:"rest"`
	// Loading: it was the wait for media. Saves of versions without it do not
	// have the field, and their timers go on as what they are.
	Loading bool `json:"loading,omitempty"`
}

// ---- saving ----

// Save returns the state of the room and its revision, or nil if the revision
// is still the given one. It only copies; encoding and writing are up to the
// caller, who does not hold up the game with them.
func (r *Room) Save(since int) (s *Saved, revision int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revision == since {
		return nil, since
	}
	s = &Saved{
		ID: r.ID, Name: r.Name, Password: r.password, MediaKey: r.mediaKey, Config: r.cfg,
		Host: r.hostID, Showman: r.showmanID, Former: r.formerID, Clients: r.saveClients(), Seats: r.saveSeats(),
		Phase: r.phase, Round: r.roundIdx, Chooser: r.chooser,
		Question: r.cur.save(), Auction: r.auc.save(), Secret: r.sec.save(), Final: r.fin.save(), Written: r.wr.save(),
		Records: r.saveRecords(), Feed: slices.Clone(r.feed), Timer: r.timer.save(), TimerID: r.timerID,
	}
	for cell := range r.played {
		s.Played = append(s.Played, cell)
	}
	slices.SortFunc(s.Played, func(a, b [2]int) int { return slices.Compare(a[:], b[:]) })
	return s, r.revision
}

// Suspend stops the clock of a game in progress before the server shuts down:
// players are losing their connections and must not lose their turns with them.
// Nobody can resume it any more; the rest is as after Restore.
func (r *Room) Suspend() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hold()
	r.suspended = true
	r.revision++
}

func (r *Room) saveClients() []savedClient {
	out := make([]savedClient, 0, len(r.clients))
	for _, id := range slices.Sorted(maps.Keys(r.clients)) {
		c := r.clients[id]
		sc := savedClient{ID: c.ID, Token: c.Token, Name: c.Name}
		if l := c.left; l != nil {
			sc.Left = &savedLeft{
				Role: l.role, ByShowman: l.byShowman, Host: l.host, Score: l.score, Tried: l.tried != nil && l.tried == r.cur,
			}
		}
		out = append(out, sc)
	}
	return out
}

func (r *Room) saveSeats() []savedSeat {
	now := time.Now()
	if r.paused {
		now = r.pausedAt
	}
	out := make([]savedSeat, 0, len(r.seats))
	for i := range r.seats {
		s := &r.seats[i]
		ss := savedSeat{
			Client: s.clientID, Score: s.score, Tried: s.tried, Stake: s.stake, StakeSet: s.stakeSet,
			Answer: s.answer, AnswerSet: s.answerSet, Verdict: s.verdict,
		}
		if !s.blockedUntil.IsZero() {
			ss.Blocked = max(0, s.blockedUntil.Sub(now))
		}
		out = append(out, ss)
	}
	return out
}

func (r *Room) saveRecords() []savedRecord {
	out := make([]savedRecord, 0, len(r.records))
	for _, rec := range r.records {
		sr := savedRecord{
			Client: rec.client.ID, Score: rec.score, Rounds: maps.Clone(rec.rounds), Edits: rec.edits,
			Right: rec.right, Wrong: rec.wrong, Gone: rec.gone,
		}
		if rec.best != nil {
			sr.Best = &savedTaken{Theme: rec.best.theme, Price: rec.best.price}
		}
		out = append(out, sr)
	}
	return out
}

func (c *current) save() *savedQuestion {
	if c == nil {
		return nil
	}
	return &savedQuestion{
		Theme: c.theme, Index: c.q, Price: c.price, Answerer: c.answerer, Fixed: c.fixed, NoRisk: c.noRisk,
		Reading: c.reading, ButtonsOpen: c.buttonsOpen, Spoken: c.spoken, Shown: c.content != nil,
	}
}

func (a *auction) save() *savedAuction {
	if a == nil {
		return nil
	}
	return &savedAuction{
		Bids: maps.Clone(a.bids), Order: slices.Clone(a.order),
		Leader: a.leader, Amount: a.amount, Turn: a.turn, AllIn: a.allIn,
	}
}

func (s *secret) save() *savedSecret {
	if s == nil {
		return nil
	}
	return &savedSecret{
		Candidates: slices.Clone(s.candidates), Options: slices.Clone(s.options), Recipient: s.recipient,
	}
}

func (f *final) save() *savedFinal {
	if f == nil {
		return nil
	}
	return &savedFinal{
		Participants: slices.Clone(f.participants), Removed: slices.Sorted(maps.Keys(f.removed)),
		Turn: f.turn, Theme: f.theme,
	}
}

func (w *written) save() *savedWritten {
	if w == nil {
		return nil
	}
	return &savedWritten{Participants: slices.Clone(w.participants), Final: w.final}
}

func (t *countdown) save() *savedCountdown {
	if t == nil {
		return nil
	}
	return &savedCountdown{Full: t.full, Added: t.added, Rest: t.left(), Loading: t.load != nil}
}

// ---- restoring ----

// Restore makes a room out of a saved one. Nobody is connected to it yet:
//
//   - a game in progress is on pause, every timer as it was, until the showman
//     resumes it; if they do not return, someone else can take their place;
//   - everybody has the whole OfflineTimeout anew to come back.
//
// The data may be damaged. Whatever is wrong with it is an error, not a panic.
func Restore(s *Saved, pack *Pack, offlineTimeout time.Duration) (room *Room, err error) {
	defer func() {
		if v := recover(); v != nil {
			room, err = nil, fmt.Errorf("%w: %v", errSaveBroken, v)
		}
	}()
	r := NewRoom(s.Name, s.Password, pack, len(s.Seats), s.Config)
	if s.ID == "" || s.MediaKey == "" {
		return nil, errSaveBroken
	}
	r.ID, r.mediaKey, r.cfg.OfflineTimeout = s.ID, s.MediaKey, offlineTimeout
	r.phase, r.roundIdx, r.chooser = s.Phase, s.Round, s.Chooser
	r.feed, r.timerID = s.Feed, s.TimerID
	r.played = map[[2]int]bool{}
	for _, cell := range s.Played {
		r.played[cell] = true
	}
	if err := r.restoreQuestion(s); err != nil {
		return nil, err
	}
	if err := r.restoreClients(s); err != nil {
		return nil, err
	}
	if err := r.restoreSeats(s.Seats); err != nil {
		return nil, err
	}
	if err := r.restoreRecords(s.Records); err != nil {
		return nil, err
	}
	r.restoreTimer(s.Timer)
	if !r.consistent() {
		return nil, errSavePhase
	}
	for _, c := range r.clients {
		r.View(c) // what cannot be shown must not be let in
	}
	r.reopen()
	return r, nil
}

// reopen starts the life of a restored room.
func (r *Room) reopen() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hold()
	if r.paused {
		r.systemf("Сервер перезапустили. Игра на паузе — ведущий продолжит её, когда все вернутся")
		r.revision++
	}
	for _, c := range r.clients {
		r.setAway(c)
	}
	r.watchShowman()
}

func (r *Room) restoreClients(s *Saved) error {
	for _, sc := range s.Clients {
		c := &Client{ID: sc.ID, Token: sc.Token, Name: sc.Name, subs: map[chan struct{}]struct{}{}}
		// An empty token would let in everybody who has none.
		if c.ID == "" || c.Token == "" || r.clients[c.ID] != nil || r.byToken[c.Token] != nil {
			return errSaveMembers
		}
		if l := sc.Left; l != nil {
			c.left = &left{role: l.Role, byShowman: l.ByShowman, host: l.Host, score: l.Score}
			if l.Tried {
				c.left.tried = r.cur
			}
		}
		r.clients[c.ID], r.byToken[c.Token] = c, c
	}
	if r.clients[s.Host] == nil || (s.Showman != "" && r.clients[s.Showman] == nil) {
		return errSaveMembers
	}
	if s.Former != "" && (r.clients[s.Former] == nil || s.Showman != "") {
		return errSaveMembers
	}
	r.hostID, r.showmanID, r.formerID = s.Host, s.Showman, s.Former
	return nil
}

func (r *Room) restoreSeats(seats []savedSeat) error {
	if len(seats) != len(r.seats) {
		return errSaveSeats
	}
	now := time.Now()
	for i := range seats {
		ss := &seats[i]
		if ss.Client == "" {
			continue
		}
		c := r.clients[ss.Client]
		if c == nil || r.roleOf(c) != entity.RoleViewer || c.ID == r.formerID { // unknown, or already has a place
			return errSaveSeats
		}
		r.seats[i] = seat{
			clientID: c.ID, name: c.Name, score: ss.Score, tried: ss.Tried, stake: ss.Stake, stakeSet: ss.StakeSet,
			answer: ss.Answer, answerSet: ss.AnswerSet, verdict: ss.Verdict,
		}
		if ss.Blocked > 0 {
			r.seats[i].blockedUntil = now.Add(ss.Blocked)
		}
	}
	return nil
}

func (r *Room) restoreRecords(records []savedRecord) error {
	for _, sr := range records {
		rec := &record{
			client: r.clients[sr.Client], score: sr.Score, rounds: sr.Rounds, edits: sr.Edits,
			right: sr.Right, wrong: sr.Wrong, gone: sr.Gone,
		}
		if rec.client == nil || r.recordOf(sr.Client) != nil {
			return errSaveMembers
		}
		if rec.rounds == nil {
			rec.rounds = map[int]int{}
		}
		if sr.Best != nil {
			rec.best = &taken{theme: sr.Best.Theme, price: sr.Best.Price}
		}
		r.records = append(r.records, rec)
	}
	return nil
}

// restoreQuestion restores the question on the table and what is going on
// around it: bids, the secret, written answers, the final.
func (r *Room) restoreQuestion(s *Saved) error {
	if a := s.Auction; a != nil {
		r.auc = &auction{bids: a.Bids, order: a.Order, leader: a.Leader, amount: a.Amount, turn: a.Turn, allIn: a.AllIn}
		if r.auc.bids == nil {
			r.auc.bids = map[int]int{}
		}
	}
	if x := s.Secret; x != nil {
		r.sec = &secret{candidates: x.Candidates, options: x.Options, recipient: x.Recipient}
	}
	if w := s.Written; w != nil {
		r.wr = &written{participants: w.Participants, final: w.Final}
	}
	if f := s.Final; f != nil {
		r.fin = &final{participants: f.Participants, removed: map[int]bool{}, turn: f.Turn, theme: f.Theme}
		for _, ti := range f.Removed {
			r.fin.removed[ti] = true
		}
	}
	sq := s.Question
	if sq == nil {
		return nil
	}
	q, theme := r.cell(sq.Theme, sq.Index)
	if q == nil {
		return errSaveCell
	}
	r.cur = &current{
		theme: sq.Theme, q: sq.Index, question: q, themeName: theme, kind: q.Kind(), price: sq.Price,
		answerer: sq.Answerer, fixed: sq.Fixed, noRisk: sq.NoRisk,
		reading: sq.Reading, buttonsOpen: sq.ButtonsOpen, spoken: sq.Spoken,
	}
	if sq.Shown {
		r.cur.content = r.buildContent(q.Body())
	}
	if r.phase == entity.PhaseAnswer {
		r.cur.answerContent = r.buildContent(q.AnswerContent())
	}
	return nil
}

// cell finds a question of the current round; nil if there is no such one.
func (r *Room) cell(ti, qi int) (q *entity.Question, theme string) {
	rd := r.round()
	if rd == nil || ti < 0 || ti >= len(rd.Themes) || qi < 0 || qi >= len(rd.Themes[ti].Questions) {
		return nil, ""
	}
	return &rd.Themes[ti].Questions[qi], rd.Themes[ti].Name
}

// restoreTimer: earlier versions let the timer go on after the answer had been
// sent. In their saves it is there, but must not go off.
func (r *Room) restoreTimer(t *savedCountdown) {
	if t == nil || r.answerWaits() {
		return
	}
	r.timer = &countdown{id: r.timerID, full: t.Full, added: t.Added, rest: max(0, t.Rest), fn: r.timeUp()}
	if t.Loading && r.inPhase(entity.PhaseQuestion, entity.PhaseWritten, entity.PhaseAnswer) {
		l := &loading{ready: map[string]bool{}}
		r.timer.load, r.timer.fn, r.timer.rest = l, r.loadTimeUp(l), min(r.timer.rest, maxLoading)
	}
}

// timeUp is what happens when the timer of the current phase runs out; nil —
// nothing, the showman decides. It must match what setTimer was given.
func (r *Room) timeUp() func() {
	switch r.phase {
	case entity.PhaseRoundIntro:
		return r.afterIntro
	case entity.PhaseQuestion:
		switch {
		case r.cur == nil:
		case r.cur.reading:
			return r.readingDone
		case r.cur.answerer < 0:
			return r.nobodyAnswered
		case !r.cfg.ManualAnswer:
			return r.answerTimeUp
		}
	case entity.PhaseWritten:
		return r.endWritten
	case entity.PhaseAnswer:
		return r.afterAnswer
	case entity.PhaseFinalStake:
		return r.stakesTimeUp
	case entity.PhaseLobby, entity.PhaseChoose, entity.PhaseSecretTransfer, entity.PhaseSecretPrice,
		entity.PhaseAuction, entity.PhaseWrittenJudge, entity.PhaseFinalRemove, entity.PhaseGameOver:
	}
	return nil
}

// consistent reports that the phase has everything it needs to go on, and that
// nothing refers to a place that does not exist.
func (r *Room) consistent() bool {
	if r.roundIdx < -1 || r.roundIdx >= len(r.rounds()) || r.chooser < -1 || r.chooser >= len(r.seats) {
		return false
	}
	if r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) {
		return true
	}
	timed := r.inPhase(entity.PhaseRoundIntro, entity.PhaseQuestion, entity.PhaseWritten, entity.PhaseAnswer,
		entity.PhaseFinalStake) && !r.answerWaits()
	return r.round() != nil && (!timed || r.timer != nil) && r.phaseConsistent()
}

func (r *Room) phaseConsistent() bool {
	switch r.phase { //nolint:exhaustive // лобби и итоги проверяет consistent
	case entity.PhaseRoundIntro:
		return true
	case entity.PhaseChoose:
		return !r.round().IsFinal()
	case entity.PhaseFinalRemove:
		return r.fin != nil && r.playing(r.fin.participants) && slices.Contains(r.fin.participants, r.fin.turn)
	case entity.PhaseFinalStake:
		return r.fin != nil && r.playing(r.fin.participants) && r.hasCell(r.fin.theme, 0)
	default:
		return r.cur != nil && r.questionConsistent()
	}
}

// questionConsistent is consistent for the phases with a question on.
func (r *Room) questionConsistent() bool {
	switch r.phase { //nolint:exhaustive // остальные фазы проверяет phaseConsistent
	case entity.PhaseSecretTransfer:
		return r.sec != nil && r.playing(r.sec.candidates)
	case entity.PhaseSecretPrice:
		return r.sec != nil && len(r.sec.options) > 0 && r.validSeat(r.sec.recipient)
	case entity.PhaseAuction:
		return r.auc != nil && r.validSeat(r.auc.turn) && r.seatOrNone(r.auc.leader)
	case entity.PhaseQuestion:
		return r.seatOrNone(r.cur.fixed) && r.seatOrNone(r.cur.answerer)
	case entity.PhaseWritten, entity.PhaseWrittenJudge:
		return r.wr != nil && r.playing(r.wr.participants)
	default:
		return r.phase == entity.PhaseAnswer // or it is an unknown one
	}
}

func (r *Room) hasCell(ti, qi int) bool {
	q, _ := r.cell(ti, qi)
	return q != nil
}

// playing: the game waits for these seats, so there are some, and none is free.
func (r *Room) playing(seats []int) bool {
	return len(seats) > 0 && !slices.ContainsFunc(seats, func(i int) bool { return !r.validSeat(i) })
}

func (r *Room) seatOrNone(i int) bool { return i == -1 || r.validSeat(i) }
