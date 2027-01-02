package game

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"svoyak/internal/entity"
)

// Тексты ошибок показываются игроку как есть.
var (
	errNotShowman    = errors.New("Это может сделать только ведущий")
	errNotYourTurn   = errors.New("Сейчас не ваш ход")
	errWrongPhase    = errors.New("Сейчас это действие недоступно")
	errUnknownAction = errors.New("Неизвестное действие")

	errStartRights   = errors.New("Начать игру может создатель комнаты или ведущий")
	errNeedShowman   = errors.New("Нужен ведущий — займите место ведущего")
	errNeedPlayer    = errors.New("Нужен хотя бы один игрок")
	errNoSuchPlayer  = errors.New("Нет такого игрока")
	errPlayerGone    = errors.New("Этого игрока на месте уже нет")
	errPlayerBack    = errors.New("Игрок уже вернулся")
	errSeatInGame    = errors.New("Во время игры можно только занять свободное место из зрителей")
	errShowmanTaken  = errors.New("Место ведущего занято")
	errSeatTaken     = errors.New("Место занято")
	errUnknownRole   = errors.New("Неизвестная роль")
	errNoSuchCell    = errors.New("Нет такого вопроса")
	errPlayed        = errors.New("Этот вопрос уже сыгран")
	errTransfer      = errors.New("Этому игроку передать нельзя")
	errPriceOption   = errors.New("Выберите одну из предложенных цен")
	errFirstBidPass  = errors.New("Первую ставку пропустить нельзя")
	errAllInTooSmall = errors.New("Недостаточно очков для ва-банка")
	errBelowNominal  = errors.New("Очков меньше номинала — ставьте номинал")
	errRaiseAllIn    = errors.New("После ва-банка можно только пойти ва-банк или спасовать")
	errBidTooLow     = errors.New("Ставка должна быть не меньше")
	errBidTooHigh    = errors.New("Ставка больше вашего счёта")
	errUnknownBid    = errors.New("Неизвестная ставка")
	errAlreadyTried  = errors.New("Вы уже отвечали на этот вопрос")
	errAnswerEmpty   = errors.New("Напишите ответ")
	errAnswerLate    = errors.New("Ответ не принят: сейчас отвечаете не вы")
	errFalseStart    = errors.New("Фальстарт! Кнопка заблокирована на секунду")
	errRemoveTheme   = errors.New("Эту тему убрать нельзя")
	errStakeRange    = errors.New("Ставка должна быть от 1 до вашего счёта")
)

// ErrAnswerSent refuses a second answer of the same player. To someone who was
// only repeating a request it means that the first one has arrived.
var ErrAnswerSent = errors.New("Ответ уже отправлен, изменить его нельзя")

const (
	maxChatLen   = 500 // символов в сообщении чата
	maxAnswerLen = 200 // символов в ответе игрока
	minBidStep   = 100 // на сколько минимум повышают ставку в аукционе

	minReading = 3 * time.Second // границы времени на чтение вопроса
	maxReading = 90 * time.Second
)

// actor — кто выполняет действие.
type actor struct {
	client  *Client
	seat    int // -1 — не игрок
	showman bool
}

type actionHandler func(by actor, a entity.Action) error

// Do выполняет действие клиента.
func (r *Room) Do(c *Client, a entity.Action) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	handle, ok := r.actionHandlers()[a.Type]
	if !ok {
		return errUnknownAction
	}
	if r.suspended && (a.Type == entity.ActionResume || a.Type == entity.ActionVoteShowman || !worksOnPause(a.Type)) {
		return errStopping
	}
	if r.paused && !worksOnPause(a.Type) {
		return errPaused
	}
	by := actor{client: c, seat: r.seatOf(c), showman: c.ID == r.showmanID}
	r.present(c) // может встать из-за стола
	if err := handle(by, a); err != nil {
		return err
	}
	r.moved(c)
	r.freeOverdue()
	r.checkLoaded()
	r.notify()
	return nil
}

func (r *Room) actionHandlers() map[entity.ActionType]actionHandler {
	return map[entity.ActionType]actionHandler{
		entity.ActionChat:         r.onChat,
		entity.ActionSeat:         r.onSeat,
		entity.ActionStart:        r.onStart,
		entity.ActionRestart:      r.onRestart,
		entity.ActionPick:         r.onPick,
		entity.ActionTransfer:     r.onTransfer,
		entity.ActionSecretPrice:  r.onSecretPrice,
		entity.ActionBid:          r.onBid,
		entity.ActionBuzz:         r.onBuzz,
		entity.ActionSay:          r.onSay,
		entity.ActionWriteAnswer:  r.onWriteAnswer,
		entity.ActionRemoveTheme:  r.onRemoveTheme,
		entity.ActionStake:        r.onStake,
		entity.ActionReady:        r.onReady,
		entity.ActionVoteShowman:  r.onVoteShowman,
		entity.ActionSetScore:     showmanOnly(r.onSetScore),
		entity.ActionFreeSeat:     showmanOnly(r.onFreeSeat),
		entity.ActionNext:         showmanOnly(func(entity.Action) error { return r.next() }),
		entity.ActionSkip:         showmanOnly(r.onSkip),
		entity.ActionPause:        showmanOnly(r.onPause),
		entity.ActionResume:       showmanOnly(r.onResume),
		entity.ActionAddTime:      showmanOnly(r.onAddTime),
		entity.ActionNextRound:    showmanOnly(r.onNextRound),
		entity.ActionBegin:        showmanOnly(r.onBegin),
		entity.ActionOpenButtons:  showmanOnly(r.onOpenButtons),
		entity.ActionJudge:        showmanOnly(r.onJudge),
		entity.ActionJudgeWritten: showmanOnly(r.onJudgeWritten),
	}
}

func showmanOnly(handle func(a entity.Action) error) actionHandler {
	return func(by actor, a entity.Action) error {
		if !by.showman {
			return errNotShowman
		}
		return handle(a)
	}
}

// ---- действия участников ----

func (r *Room) onChat(by actor, a entity.Action) error {
	if text := clip(strings.TrimSpace(a.Text), maxChatLen); text != "" {
		r.pushFeed(entity.FeedEntry{Kind: "chat", Author: by.client.Name, Text: text})
	}
	return nil
}

func (r *Room) onSeat(by actor, a entity.Action) error {
	return r.changeSeat(by.client, a.Role, a.Seat)
}

func (r *Room) onStart(by actor, _ entity.Action) error {
	switch {
	case r.phase != entity.PhaseLobby:
		return errWrongPhase
	case by.client.ID != r.hostID && !by.showman:
		return errStartRights
	case r.showmanID == "":
		return errNeedShowman
	case len(r.activeSeats()) == 0:
		return errNeedPlayer
	default:
		r.startGame()
		return nil
	}
}

func (r *Room) onRestart(by actor, _ entity.Action) error {
	if r.phase != entity.PhaseGameOver {
		return errWrongPhase
	}
	if by.client.ID != r.hostID && !by.showman {
		return errNotShowman
	}
	r.stopTimer()
	r.phase = entity.PhaseLobby
	r.cur, r.auc, r.sec, r.fin, r.wr = nil, nil, nil, nil, nil
	r.roundIdx = -1
	r.chooser = -1
	r.resetScores()
	r.systemf("Новая игра — ждём старта")
	return nil
}

func (r *Room) onPick(by actor, a entity.Action) error {
	if r.phase != entity.PhaseChoose {
		return errWrongPhase
	}
	if !by.showman && (by.seat < 0 || by.seat != r.chooser) {
		return errNotYourTurn
	}
	return r.pick(a.Theme, a.Question)
}

func (r *Room) onTransfer(by actor, a entity.Action) error {
	if r.phase != entity.PhaseSecretTransfer {
		return errWrongPhase
	}
	if !by.showman && by.seat != r.chooser {
		return errNotYourTurn
	}
	return r.transfer(a.Seat)
}

func (r *Room) onSecretPrice(by actor, a entity.Action) error {
	if r.phase != entity.PhaseSecretPrice {
		return errWrongPhase
	}
	if !by.showman && by.seat != r.sec.recipient {
		return errNotYourTurn
	}
	return r.setSecretPrice(a.Amount)
}

func (r *Room) onBid(by actor, a entity.Action) error {
	if r.phase != entity.PhaseAuction {
		return errWrongPhase
	}
	if !by.showman && by.seat != r.auc.turn {
		return errNotYourTurn
	}
	return r.bid(r.auc.turn, a.Kind, a.Amount)
}

// onBuzz ignores the button while the question is loading: whoever has the
// picture first must not get ahead, and nobody has seen anything to be early for.
func (r *Room) onBuzz(by actor, _ entity.Action) error {
	if by.seat < 0 || r.phase != entity.PhaseQuestion || r.loading() != nil {
		return nil
	}
	return r.buzz(by.seat)
}

// onSay takes the answer of the player who has the floor, once. From then on
// the game waits for the showman's verdict: the timer is gone, and if it has
// fired but is still waiting for the lock, it does nothing.
func (r *Room) onSay(by actor, a entity.Action) error {
	text := clip(strings.TrimSpace(a.Text), maxAnswerLen)
	switch {
	case r.phase != entity.PhaseQuestion || by.seat < 0 || r.cur.answerer != by.seat:
		return errAnswerLate
	case r.answerWaits():
		return ErrAnswerSent
	case a.Timer != 0 && r.timer != nil && a.Timer != r.timer.id:
		return errAnswerLate // it was on its way since an earlier question
	case text == "":
		return errAnswerEmpty
	}
	r.stopTimer()
	r.cur.spoken = text
	return nil
}

// answerWaits: an answer has been sent, and only the showman can move the game
// on: by a verdict, by showing the right answer or by freeing the seat. If they
// leave for good, whoever takes their place sees the answer and decides.
func (r *Room) answerWaits() bool {
	return r.phase == entity.PhaseQuestion && r.cur != nil && r.cur.answerer >= 0 && r.cur.spoken != ""
}

func (r *Room) onWriteAnswer(by actor, a entity.Action) error {
	if r.phase != entity.PhaseWritten || !r.isWrittenParticipant(by.seat) {
		return errWrongPhase
	}
	if r.loading() != nil {
		return errLoading
	}
	s := &r.seats[by.seat]
	s.answer = clip(strings.TrimSpace(a.Text), maxAnswerLen)
	s.answerSet = true
	if r.allWrittenAnswered() {
		r.endWritten()
	}
	return nil
}

func (r *Room) onRemoveTheme(by actor, a entity.Action) error {
	if r.phase != entity.PhaseFinalRemove {
		return errWrongPhase
	}
	if !by.showman && by.seat != r.fin.turn {
		return errNotYourTurn
	}
	return r.removeTheme(a.Theme)
}

func (r *Room) onStake(by actor, a entity.Action) error {
	if r.phase != entity.PhaseFinalStake || !slices.Contains(r.fin.participants, by.seat) {
		return errWrongPhase
	}
	s := &r.seats[by.seat]
	if a.Amount < 1 || a.Amount > s.score {
		return errStakeRange
	}
	s.stake = a.Amount
	s.stakeSet = true
	if r.allStakesSet() {
		r.startFinalQuestion()
	}
	return nil
}

// ---- действия ведущего ----

func (r *Room) onSetScore(a entity.Action) error {
	if !r.validSeat(a.Seat) {
		return errNoSuchPlayer
	}
	r.editScore(a.Seat, a.Amount)
	r.systemf("Ведущий установил счёт игрока %s: %d", r.seats[a.Seat].name, a.Amount)
	return nil
}

func (r *Room) onFreeSeat(a entity.Action) error {
	switch {
	case !r.validSeat(a.Seat):
		return errNoSuchPlayer
	case r.seats[a.Seat].name != a.Name:
		return errPlayerGone
	case !a.Online && r.online(r.seats[a.Seat].clientID):
		return errPlayerBack
	}
	r.systemf("Ведущий освобождает место игрока %s", a.Name)
	r.freeSeat(a.Seat).byShowman = true
	return nil
}

func (r *Room) onSkip(entity.Action) error {
	if r.phase != entity.PhaseQuestion {
		return errWrongPhase
	}
	r.systemf("Ведущий показывает ответ")
	r.toAnswer()
	return nil
}

func (r *Room) onNextRound(entity.Action) error {
	if r.phase == entity.PhaseLobby || r.phase == entity.PhaseGameOver {
		return errWrongPhase
	}
	r.systemf("Ведущий переходит к следующему раунду")
	r.startRound(r.roundIdx + 1)
	return nil
}

func (r *Room) onOpenButtons(entity.Action) error {
	if r.phase != entity.PhaseQuestion || !r.cur.reading {
		return errWrongPhase
	}
	if r.loading() != nil {
		return errLoading
	}
	r.readingDone()
	return nil
}

func (r *Room) onJudge(a entity.Action) error {
	if r.phase != entity.PhaseQuestion || r.cur.answerer < 0 {
		return errWrongPhase
	}
	if a.Correct {
		r.acceptAnswer()
	} else {
		r.rejectAnswer()
	}
	return nil
}

func (r *Room) onJudgeWritten(a entity.Action) error {
	if r.phase != entity.PhaseWrittenJudge || !r.isWrittenParticipant(a.Seat) {
		return errWrongPhase
	}
	v := verdictWrong
	if a.Correct {
		v = verdictRight
	}
	r.judgeWritten(a.Seat, v)
	return nil
}

// ---- места ----

func (r *Room) changeSeat(c *Client, role entity.Role, idx int) error {
	if !r.mayChangeSeat(c, role) {
		return errSeatInGame
	}
	if err := r.checkSeatFree(c, role, idx); err != nil {
		return err
	}
	// освобождаем прежнее место
	if r.showmanID == c.ID {
		r.showmanID = ""
	}
	from := r.seatOf(c)
	if role == entity.RoleShowman {
		r.takeShowman(c)
		r.strikeOff(c)
	} else if r.formerID == c.ID {
		r.formerID = "" // they have chosen another place
	}
	if from >= 0 {
		r.vacate(from)
	}
	if role == entity.RolePlayer {
		r.takeSeat(c, idx)
	}
	r.systemf("%s теперь %s", c.Name, r.roleLabel(c))
	return nil
}

// mayChangeSeat: once the game is on, only viewers take places. But if the
// showman has left for good, a player may take over: there may be no viewers,
// and nobody else can judge.
func (r *Room) mayChangeSeat(c *Client, role entity.Role) bool {
	if r.phase == entity.PhaseLobby || r.roleOf(c) == entity.RoleViewer {
		return true
	}
	return r.phase != entity.PhaseGameOver && role == entity.RoleShowman && r.showmanID == ""
}

// checkSeatFree проверяет, что клиент может занять место с этой ролью.
func (r *Room) checkSeatFree(c *Client, role entity.Role, idx int) error {
	switch role {
	case entity.RoleShowman:
		if r.showmanID != "" && r.showmanID != c.ID {
			return errShowmanTaken
		}
	case entity.RolePlayer:
		if idx < 0 || idx >= len(r.seats) || (r.seats[idx].clientID != "" && r.seats[idx].clientID != c.ID) {
			return errSeatTaken
		}
	case entity.RoleViewer:
	default:
		return errUnknownRole
	}
	return nil
}

// ---- игрок ушёл посреди игры ----

// vacate empties a seat and moves the game on from whatever it was waiting for
// this player to do. Nothing may refer to the seat afterwards: the next one to
// sit there must not inherit a turn, a bid or a question.
//
// The player is not fined for leaving. Their turn goes to someone else; a
// question only they could answer is closed.
func (r *Room) vacate(i int) {
	r.seats[i] = seat{}
	if r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) {
		return
	}
	wasChooser := r.chooser == i
	if wasChooser {
		r.chooser = r.nextChooser()
	}
	// The old slice may be in a View being sent, so it is replaced, not edited.
	if r.wr != nil {
		r.wr.participants = without(r.wr.participants, i)
	}
	if r.fin != nil {
		r.leaveFinal(i)
	}
	switch r.phase {
	case entity.PhaseChoose:
		if wasChooser && r.chooser >= 0 {
			r.systemf("Вопрос выбирает %s", r.seatName(r.chooser))
		}
	case entity.PhaseSecretTransfer:
		r.offerSecret()
	case entity.PhaseSecretPrice:
		if r.sec.recipient == i {
			r.offerSecret()
		}
	case entity.PhaseAuction:
		r.leaveAuction(i, wasChooser)
	case entity.PhaseQuestion:
		r.leaveQuestion(i)
	case entity.PhaseWritten, entity.PhaseWrittenJudge:
		r.leaveWritten()
	case entity.PhaseLobby, entity.PhaseRoundIntro, entity.PhaseAnswer, entity.PhaseFinalRemove,
		entity.PhaseFinalStake, entity.PhaseGameOver:
	}
}

func without(list []int, i int) []int {
	return slices.DeleteFunc(slices.Clone(list), func(x int) bool { return x == i })
}

// nextChooser picks who chooses instead of a player who left: the lowest score,
// as at the start of a round, among those online if there are any.
func (r *Room) nextChooser() int {
	act := r.activeSeats()
	online := slices.DeleteFunc(slices.Clone(act), func(i int) bool { return !r.online(r.seats[i].clientID) })
	if len(online) > 0 {
		return r.lowestScore(online)
	}
	return r.lowestScore(act)
}

// leaveAuction: without its leader, or before the first bid, the auction starts
// over; a player whose turn it was passes.
func (r *Room) leaveAuction(i int, wasChooser bool) {
	a := r.auc
	delete(a.bids, i)
	switch {
	case r.chooser < 0:
		r.toAnswer() // nobody is left to bid
	case a.leader == i, a.leader < 0 && wasChooser:
		r.startAuction()
	case a.turn == i:
		r.advanceAuction(i)
	}
}

func (r *Room) leaveQuestion(i int) {
	c := r.cur
	switch i {
	case c.fixed:
		r.systemf("Отвечать некому — вопрос закрыт")
		r.toAnswer()
	case c.answerer:
		c.answerer = -1
		c.spoken = ""
		r.openButtons()
	}
}

func (r *Room) leaveWritten() {
	switch {
	case len(r.wr.participants) == 0:
		r.toAnswer()
	case r.phase == entity.PhaseWrittenJudge:
		r.settleWritten()
	case r.allWrittenAnswered():
		r.endWritten()
	}
}

func (r *Room) leaveFinal(i int) {
	f := r.fin
	k := slices.Index(f.participants, i)
	if k < 0 {
		return
	}
	f.participants = without(f.participants, i)
	if !r.inPhase(entity.PhaseFinalRemove, entity.PhaseFinalStake) {
		return
	}
	switch {
	case len(f.participants) == 0:
		r.systemf("В финале никого не осталось")
		r.gameOver()
	case r.phase == entity.PhaseFinalStake && r.allStakesSet():
		r.startFinalQuestion()
	case f.turn == i:
		f.turn = f.participants[k%len(f.participants)]
	}
}

// ---- раунды ----

func (r *Room) rounds() []entity.Round { return r.pack.Archive.Package.Rounds }

func (r *Room) round() *entity.Round {
	if r.roundIdx < 0 || r.roundIdx >= len(r.rounds()) {
		return nil
	}
	return &r.rounds()[r.roundIdx]
}

func roundHasQuestions(rd *entity.Round) bool {
	for _, t := range rd.Themes {
		for _, q := range t.Questions {
			if rd.IsFinal() || q.Price >= 0 {
				return true
			}
		}
	}
	return false
}

func (r *Room) startGame() {
	r.resetScores()
	r.records = nil
	for _, i := range r.activeSeats() {
		r.enroll(r.clients[r.seats[i].clientID])
	}
	r.chooser = -1
	r.systemf("Игра началась! Пакет «%s»", r.pack.Name())
	r.startRound(0)
}

func (r *Room) startRound(idx int) {
	r.stopTimer()
	rounds := r.rounds()
	for idx < len(rounds) && !roundHasQuestions(&rounds[idx]) {
		idx++
	}
	if idx >= len(rounds) {
		r.gameOver()
		return
	}
	first := r.roundIdx < 0
	r.roundIdx = idx
	r.played = map[[2]int]bool{}
	r.cur, r.auc, r.sec, r.fin, r.wr = nil, nil, nil, nil, nil
	rd := &rounds[idx]
	for ti, t := range rd.Themes {
		for qi, q := range t.Questions {
			if q.Price < 0 && !rd.IsFinal() {
				r.played[[2]int{ti, qi}] = true
			}
		}
	}
	if !rd.IsFinal() {
		if first {
			r.chooser = -1
			r.ensureChooser()
		} else {
			r.chooser = r.lowestScore(r.activeSeats())
		}
	}
	r.phase = entity.PhaseRoundIntro
	r.systemf("Раунд «%s»", rd.Name)
	r.setTimer(r.cfg.IntroTime, r.afterIntro)
}

func (r *Room) afterIntro() {
	if r.round().IsFinal() {
		r.startFinal()
		return
	}
	r.stopTimer()
	r.ensureChooser()
	r.phase = entity.PhaseChoose
	if r.chooser >= 0 {
		r.systemf("Вопрос выбирает %s", r.seatName(r.chooser))
	}
}

func (r *Room) ensureChooser() {
	if r.validSeat(r.chooser) {
		return
	}
	act := r.activeSeats()
	if len(act) == 0 {
		r.chooser = -1
		return
	}
	r.chooser = act[rand.IntN(len(act))] //nolint:gosec // G404: жребий первого хода — не секрет, стойкость не нужна
}

func (r *Room) lowestScore(list []int) int {
	best := -1
	for _, i := range list {
		if best < 0 || r.seats[i].score < r.seats[best].score {
			best = i
		}
	}
	return best
}

func (r *Room) roundComplete() bool {
	rd := r.round()
	for ti, t := range rd.Themes {
		for qi := range t.Questions {
			if !r.played[[2]int{ti, qi}] {
				return false
			}
		}
	}
	return true
}

func (r *Room) next() error {
	if r.loading() != nil && r.phase != entity.PhaseAnswer {
		return errLoading // the question has not been seen, and a late press must not end it
	}
	switch r.phase {
	case entity.PhaseRoundIntro:
		r.afterIntro()
	case entity.PhaseQuestion:
		if !r.cur.reading {
			return errWrongPhase
		}
		r.readingDone()
	case entity.PhaseWritten:
		r.endWritten()
	case entity.PhaseAnswer:
		r.afterAnswer()
	case entity.PhaseFinalStake:
		r.stakesTimeUp()
	case entity.PhaseLobby, entity.PhaseChoose, entity.PhaseSecretTransfer, entity.PhaseSecretPrice, entity.PhaseAuction,
		entity.PhaseWrittenJudge, entity.PhaseFinalRemove, entity.PhaseGameOver:
		return errWrongPhase
	}
	return nil
}

// ---- выбор вопроса ----

func (r *Room) checkPick(ti, qi int) error {
	themes := r.round().Themes
	switch {
	case ti < 0 || ti >= len(themes) || qi < 0 || qi >= len(themes[ti].Questions):
		return errNoSuchCell
	case r.played[[2]int{ti, qi}]:
		return errPlayed
	case r.showmanID == "": // left; without one a question would be wasted
		return errNeedShowman
	case len(r.activeSeats()) == 0:
		return errNeedPlayer
	}
	return nil
}

func (r *Room) pick(ti, qi int) error {
	if err := r.checkPick(ti, qi); err != nil {
		return err
	}
	rd := r.round()
	r.played[[2]int{ti, qi}] = true
	q := &rd.Themes[ti].Questions[qi]
	r.cur = &current{
		theme: ti, q: qi, question: q, themeName: rd.Themes[ti].Name,
		kind: q.Kind(), price: q.Price, answerer: -1, fixed: -1,
	}
	r.auc, r.sec, r.wr = nil, nil, nil
	for i := range r.seats {
		r.seats[i].tried = false
		r.seats[i].blockedUntil = time.Time{}
	}
	r.systemf("%s: «%s» за %d", r.seatName(r.chooser), r.cur.themeName, q.Price)

	switch r.cur.kind {
	case entity.QSecret, entity.QSecretPublicPrice, entity.QSecretNoQuestion:
		r.systemf("Кот в мешке!")
		r.offerSecret()
	case entity.QStake, entity.QStakeAll:
		r.startAuction()
	case entity.QNoRisk:
		r.cur.price *= 2
		r.cur.noRisk = true
		r.cur.fixed = r.chooser
		r.systemf("Вопрос без риска: цена удвоена, за ошибку очки не снимаются")
		r.startQuestion()
	case entity.QForAll:
		r.systemf("Вопрос для всех — отвечают все игроки письменно")
		r.startWrittenForAll()
	case entity.QForYourself:
		r.cur.fixed = r.chooser
		r.systemf("Вопрос для себя — отвечает только %s", r.seatName(r.chooser))
		r.startQuestion()
	default:
		r.startQuestion()
	}
	return nil
}

// ---- кот в мешке ----

// offerSecret lets the chooser give the question away. If there is only one
// player to give it to, they get it at once.
func (r *Room) offerSecret() {
	r.phase = entity.PhaseSecretTransfer
	r.cur.fixed = -1
	r.sec = &secret{candidates: r.secretCandidates(), recipient: -1}
	switch len(r.sec.candidates) {
	case 0:
		r.toAnswer()
	case 1:
		r.giveSecret(r.sec.candidates[0])
	default:
		r.systemf("%s передаёт вопрос другому игроку", r.seatName(r.chooser))
	}
}

func (r *Room) secretCandidates() []int {
	mode := ""
	if p := r.cur.question.Param("selectionMode"); p != nil {
		mode = strings.TrimSpace(p.Value)
	}
	act := r.activeSeats()
	var out []int
	for _, i := range act {
		if i == r.chooser && mode != "any" && len(act) > 1 {
			continue
		}
		out = append(out, i)
	}
	return out
}

func (r *Room) transfer(to int) error {
	if !slices.Contains(r.sec.candidates, to) {
		return errTransfer
	}
	r.giveSecret(to)
	return nil
}

func (r *Room) giveSecret(to int) {
	r.sec.recipient = to
	r.cur.fixed = to
	r.systemf("Кот достаётся игроку %s", r.seatName(to))

	price := r.cur.price
	if p := r.cur.question.Param("price"); p != nil && p.NumberSet != nil {
		ns := p.NumberSet
		switch {
		case ns.Minimum == 0 && ns.Maximum == 0:
		case ns.Minimum == ns.Maximum:
			price = ns.Minimum
		default:
			r.sec.options = numberOptions(ns.Minimum, ns.Maximum, ns.Step)
			r.phase = entity.PhaseSecretPrice
			return
		}
	}
	r.playSecret(price)
}

// maxNumberOptions caps how many prices a secret-question recipient is offered.
const maxNumberOptions = 50

// numberOptions lists the prices a secret-question recipient may choose from:
// lo, then every step below hi, then hi, at most maxNumberOptions in all.
// It never returns an empty slice, even for a malformed numberSet from an
// uploaded package (lo > hi, step <= 0).
func numberOptions(lo, hi, step int) []int {
	if lo > hi {
		lo, hi = hi, lo
	}
	if lo == hi {
		return []int{lo}
	}
	if step <= 0 {
		return []int{lo, hi}
	}
	out := []int{lo}
	for v := lo + step; v < hi && v > lo && len(out) < maxNumberOptions-1; v += step {
		out = append(out, v)
	}
	return append(out, hi)
}

func (r *Room) setSecretPrice(price int) error {
	if !slices.Contains(r.sec.options, price) {
		return errPriceOption
	}
	r.playSecret(price)
	return nil
}

func (r *Room) playSecret(price int) {
	r.cur.price = price
	if r.cur.kind == entity.QSecretNoQuestion {
		r.award(r.sec.recipient, price)
		r.systemf("%s получает %d без вопроса", r.seatName(r.sec.recipient), price)
		r.toAnswer()
		return
	}
	r.systemf("Цена вопроса — %d", price)
	r.startQuestion()
}

// ---- аукцион ----

func (r *Room) startAuction() {
	r.phase = entity.PhaseAuction
	r.auc = &auction{bids: map[int]int{}, leader: -1, amount: r.cur.price, turn: r.chooser}
	r.systemf("Аукцион! Первую ставку делает %s", r.seatName(r.chooser))
	if r.chooser < 0 {
		r.finishAuction()
	}
}

func (r *Room) bid(seat int, kind entity.BidKind, amount int) error {
	var err error
	switch kind {
	case entity.BidPass:
		err = r.bidPass(seat)
	case entity.BidAllIn:
		err = r.bidAllIn(seat)
	case entity.BidRaise:
		err = r.bidRaise(seat, amount)
	default:
		err = errUnknownBid
	}
	if err != nil {
		return err
	}
	r.advanceAuction(seat)
	return nil
}

func (r *Room) bidPass(seat int) error {
	if r.auc.leader < 0 && seat == r.chooser {
		return errFirstBidPass
	}
	r.auc.bids[seat] = -1
	r.systemf("%s: пас", r.seats[seat].name)
	return nil
}

func (r *Room) bidAllIn(seat int) error {
	a, s := r.auc, &r.seats[seat]
	if a.leader >= 0 && s.score <= a.amount {
		return errAllInTooSmall
	}
	if a.leader < 0 && s.score < a.amount {
		return errBelowNominal
	}
	a.amount, a.leader, a.allIn = s.score, seat, true
	a.bids[seat] = s.score
	a.order = append(a.order, seat)
	r.systemf("%s идёт ва-банк: %d", s.name, s.score)
	return nil
}

func (r *Room) bidRaise(seat, amount int) error {
	a, s := r.auc, &r.seats[seat]
	if a.allIn {
		return errRaiseAllIn
	}
	nominal := a.leader < 0 && amount == a.amount
	if !nominal {
		lowest := a.amount
		if a.leader >= 0 {
			lowest += minBidStep
		}
		if amount < lowest {
			return fmt.Errorf("%w %d", errBidTooLow, lowest)
		}
		if amount > s.score {
			return errBidTooHigh
		}
	}
	a.amount, a.leader = amount, seat
	a.allIn = !nominal && amount == s.score
	a.bids[seat] = amount
	a.order = append(a.order, seat)
	r.systemf("%s ставит %d", s.name, amount)
	return nil
}

func (r *Room) advanceAuction(from int) {
	a := r.auc
	n := len(r.seats)
	for k := 1; k <= n; k++ {
		i := (from + k) % n
		if r.seats[i].clientID == "" || i == a.leader {
			continue
		}
		if v, ok := a.bids[i]; ok && v == -1 {
			continue
		}
		if a.leader >= 0 && r.seats[i].score <= a.amount {
			a.bids[i] = -1 // перебить не может
			continue
		}
		a.turn = i
		return
	}
	r.finishAuction()
}

func (r *Room) finishAuction() {
	a := r.auc
	winner := a.leader
	if winner < 0 {
		winner = r.chooser
	}
	r.cur.price = a.amount
	r.cur.fixed = winner
	r.systemf("Аукцион выиграл %s со ставкой %d", r.seatName(winner), a.amount)
	r.startQuestion()
}

// ---- вопрос с кнопкой ----

func readingTime(items []entity.Item) time.Duration {
	var d time.Duration
	for _, it := range items {
		switch it.Kind() {
		case entity.ItemText:
			d += time.Duration(utf8.RuneCountInString(it.Value)) * 65 * time.Millisecond
		case entity.ItemImage:
			if x := it.Dur(); x > 0 {
				d += x
			} else {
				d += 4 * time.Second
			}
		case entity.ItemAudio, entity.ItemVideo:
			if x := it.Dur(); x > 0 {
				d += x
			} else {
				d += 15 * time.Second
			}
		default:
			d += 5 * time.Second
		}
	}
	return max(minReading, min(d, maxReading))
}

func (r *Room) startQuestion() {
	r.phase = entity.PhaseQuestion
	c := r.cur
	c.content = r.buildContent(c.question.Body())
	c.reading = true
	c.buttonsOpen = false
	c.answerer = -1
	r.startWhenLoaded(c.content)
}

func (r *Room) readingDone() {
	c := r.cur
	if !c.reading {
		return
	}
	c.reading = false
	if c.fixed >= 0 {
		r.beginAnswer(c.fixed)
		return
	}
	r.openButtons()
}

func (r *Room) openButtons() {
	if len(r.buzzCandidates()) == 0 {
		r.toAnswer()
		return
	}
	r.cur.buttonsOpen = true
	r.setTimer(r.cfg.ButtonTime, r.nobodyAnswered)
}

func (r *Room) nobodyAnswered() {
	r.systemf("Никто не ответил")
	r.toAnswer()
}

func (r *Room) buzzCandidates() []int {
	var out []int
	for _, i := range r.activeSeats() {
		if !r.seats[i].tried {
			out = append(out, i)
		}
	}
	return out
}

func (r *Room) buzz(seat int) error {
	c := r.cur
	s := &r.seats[seat]
	if c.fixed >= 0 || c.answerer >= 0 {
		return nil
	}
	if s.tried {
		return errAlreadyTried
	}
	now := time.Now()
	if now.Before(s.blockedUntil) {
		return nil
	}
	if !c.buttonsOpen {
		s.blockedUntil = now.Add(r.cfg.FalseStart)
		return errFalseStart
	}
	r.beginAnswer(seat)
	return nil
}

func (r *Room) beginAnswer(seat int) {
	c := r.cur
	c.answerer = seat
	c.buttonsOpen = false
	c.spoken = ""
	r.systemf("Отвечает %s", r.seatName(seat))
	if r.cfg.ManualAnswer {
		r.setTimer(r.cfg.AnswerTime, nil)
		return
	}
	r.setTimer(r.cfg.AnswerTime, r.answerTimeUp)
}

// answerTimeUp: the player has sent nothing, or the timer would have been stopped.
func (r *Room) answerTimeUp() {
	if !r.online(r.showmanID) {
		// The answer may well have been given aloud; there was nobody to judge it.
		r.systemf("Ведущего нет — ответ не проверен, счёт не меняется")
		r.toAnswer()
		return
	}
	r.systemf("%s не успевает ответить", r.seatName(r.cur.answerer))
	r.rejectAnswer()
}

// acceptAnswer засчитывает устный ответ: очки и право выбирать следующий вопрос.
func (r *Room) acceptAnswer() {
	c := r.cur
	r.answered(c.answerer, c.price, verdictRight)
	r.chooser = c.answerer
	r.systemf("%s отвечает верно: +%d", r.seatName(c.answerer), c.price)
	r.toAnswer()
}

// rejectAnswer снимает очки за неверный ответ и открывает кнопки остальным.
func (r *Room) rejectAnswer() {
	c := r.cur
	s := &r.seats[c.answerer]
	r.answered(c.answerer, c.price, verdictWrong)
	if c.noRisk {
		r.systemf("%s ошибается — вопрос без риска, очки не снимаются", s.name)
	} else {
		r.systemf("%s ошибается: −%d", s.name, c.price)
	}
	s.tried = true
	c.answerer = -1
	c.spoken = ""
	if c.fixed >= 0 {
		r.toAnswer()
		return
	}
	r.openButtons()
}

// ---- показ ответа ----

func (r *Room) toAnswer() {
	r.phase = entity.PhaseAnswer
	c := r.cur
	c.reading, c.buttonsOpen = false, false
	c.answerer = -1
	c.answerContent = r.buildContent(c.question.AnswerContent())
	r.startWhenLoaded(c.answerContent)
}

func (r *Room) afterAnswer() {
	r.stopTimer()
	if r.fin != nil {
		r.gameOver()
		return
	}
	r.cur, r.auc, r.sec, r.wr = nil, nil, nil, nil
	if r.roundComplete() {
		r.startRound(r.roundIdx + 1)
		return
	}
	r.ensureChooser()
	r.phase = entity.PhaseChoose
	if r.chooser >= 0 {
		r.systemf("Вопрос выбирает %s", r.seatName(r.chooser))
	}
}

// ---- письменные ответы (вопрос для всех и финал) ----

// startWrittenForAll — «вопрос для всех»: каждый игрок рискует ценой вопроса.
func (r *Room) startWrittenForAll() {
	participants := r.activeSeats()
	for _, i := range participants {
		r.seats[i].stake = r.cur.price
	}
	r.startWritten(&written{participants: participants})
}

func (r *Room) startWritten(w *written) {
	r.phase = entity.PhaseWritten
	r.wr = w
	for _, i := range w.participants {
		s := &r.seats[i]
		s.answer, s.answerSet, s.verdict = "", false, verdictNone
	}
	r.cur.content = r.buildContent(r.cur.question.Body())
	if len(w.participants) == 0 {
		r.toAnswer()
		return
	}
	r.startWhenLoaded(r.cur.content)
}

func (r *Room) isWrittenParticipant(i int) bool {
	return r.wr != nil && slices.Contains(r.wr.participants, i)
}

func (r *Room) allWrittenAnswered() bool {
	for _, i := range r.wr.participants {
		if !r.seats[i].answerSet {
			return false
		}
	}
	return true
}

func (r *Room) endWritten() {
	r.stopTimer()
	r.phase = entity.PhaseWrittenJudge
	r.systemf("Приём ответов окончен — ведущий проверяет")
}

func (r *Room) judgeWritten(seat, v int) {
	r.seats[seat].verdict = v
	r.settleWritten()
}

// settleWritten counts the answers once all of them are judged.
func (r *Room) settleWritten() {
	for _, i := range r.wr.participants {
		if r.seats[i].verdict == verdictNone {
			return
		}
	}
	for _, i := range r.wr.participants {
		s := &r.seats[i]
		r.answered(i, s.stake, s.verdict)
		if s.verdict == verdictRight {
			r.systemf("%s: верно, +%d", s.name, s.stake)
		} else {
			r.systemf("%s: неверно, −%d", s.name, s.stake)
		}
	}
	r.toAnswer()
}

// ---- финал ----

func (r *Room) startFinal() {
	r.stopTimer()
	var parts []int
	for _, i := range r.activeSeats() {
		if r.seats[i].score > 0 {
			parts = append(parts, i)
		}
	}
	if len(parts) == 0 {
		r.systemf("Ни у кого нет положительного счёта — финал не разыгрывается")
		r.gameOver()
		return
	}
	r.fin = &final{participants: parts, removed: map[int]bool{}, theme: -1}
	for ti, t := range r.round().Themes {
		if len(t.Questions) == 0 {
			r.fin.removed[ti] = true
		}
	}
	r.fin.turn = r.lowestScore(parts)
	if r.remainingThemes() <= 1 {
		r.toFinalStake()
		return
	}
	r.phase = entity.PhaseFinalRemove
	r.systemf("Финал! Игроки по очереди убирают темы. Начинает %s", r.seatName(r.fin.turn))
}

func (r *Room) remainingThemes() int {
	n := 0
	for ti := range r.round().Themes {
		if !r.fin.removed[ti] {
			n++
		}
	}
	return n
}

func (r *Room) removeTheme(ti int) error {
	themes := r.round().Themes
	if ti < 0 || ti >= len(themes) || r.fin.removed[ti] {
		return errRemoveTheme
	}
	r.fin.removed[ti] = true
	r.systemf("%s убирает тему «%s»", r.seatName(r.fin.turn), themes[ti].Name)
	if r.remainingThemes() <= 1 {
		r.toFinalStake()
		return nil
	}
	parts := r.fin.participants
	for k, i := range parts {
		if i == r.fin.turn {
			r.fin.turn = parts[(k+1)%len(parts)]
			break
		}
	}
	return nil
}

func (r *Room) toFinalStake() {
	for ti := range r.round().Themes {
		if !r.fin.removed[ti] {
			r.fin.theme = ti
			break
		}
	}
	for _, i := range r.fin.participants {
		r.seats[i].stake, r.seats[i].stakeSet = 0, false
	}
	r.phase = entity.PhaseFinalStake
	r.systemf("Финальная тема — «%s». Делайте ставки", r.round().Themes[r.fin.theme].Name)
	r.setTimer(r.cfg.FinalStakeTime, r.stakesTimeUp)
}

func (r *Room) stakesTimeUp() {
	r.fillMissingStakes()
	r.startFinalQuestion()
}

func (r *Room) fillMissingStakes() {
	for _, i := range r.fin.participants {
		if s := &r.seats[i]; !s.stakeSet {
			s.stake, s.stakeSet = 1, true
		}
	}
}

func (r *Room) allStakesSet() bool {
	for _, i := range r.fin.participants {
		if !r.seats[i].stakeSet {
			return false
		}
	}
	return true
}

func (r *Room) startFinalQuestion() {
	themes := r.round().Themes
	if r.fin.theme < 0 || r.fin.theme >= len(themes) || len(themes[r.fin.theme].Questions) == 0 {
		r.systemf("В финальной теме нет вопроса — финал не разыгрывается")
		r.gameOver()
		return
	}
	t := themes[r.fin.theme]
	q := &t.Questions[0]
	r.cur = &current{
		theme: r.fin.theme, q: 0, question: q, themeName: t.Name,
		kind: q.Kind(), price: 0, answerer: -1, fixed: -1,
	}
	r.systemf("Финальный вопрос. Пишите ответы")
	r.startWritten(&written{participants: r.fin.participants, final: true})
}

func (r *Room) gameOver() {
	r.stopTimer()
	r.paused = false
	r.phase = entity.PhaseGameOver
	r.cur, r.auc, r.sec, r.wr = nil, nil, nil, nil
	r.closeRecords()
	list, places := r.standings()
	var winners []string
	for i, rec := range list {
		if places[i] == 1 {
			winners = append(winners, rec.client.Name)
		}
	}
	switch len(winners) {
	case 0:
		r.systemf("Игра окончена")
	case 1:
		r.systemf("Игра окончена! Победитель — %s (%d)", winners[0], list[0].score)
	default:
		r.systemf("Игра окончена! Победители — %s (%d)", strings.Join(winners, ", "), list[0].score)
	}
}

// ---- утилиты ----

func (r *Room) validSeat(i int) bool {
	return i >= 0 && i < len(r.seats) && r.seats[i].clientID != ""
}
