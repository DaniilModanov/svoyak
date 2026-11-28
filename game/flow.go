package game

import (
	"errors"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"svoyak/siq"
)

var (
	errNotShowman  = errors.New("Это может сделать только ведущий")
	errNotYourTurn = errors.New("Сейчас не ваш ход")
	errWrongPhase  = errors.New("Сейчас это действие недоступно")
)

// Do выполняет действие клиента.
func (r *Room) Do(c *Client, a Action) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastActive = time.Now()
	if err := r.do(c, a); err != nil {
		return err
	}
	r.notify()
	return nil
}

func (r *Room) do(c *Client, a Action) error {
	showman := c.ID == r.showmanID
	me := r.seatOf(c)

	switch a.Type {
	case "chat":
		text := clip(strings.TrimSpace(a.Text), 500)
		if text == "" {
			return nil
		}
		r.pushFeed(FeedEntry{Kind: "chat", Author: c.Name, Text: text})
		return nil

	case "seat":
		return r.changeSeat(c, a.Role, a.Seat)

	case "start":
		if r.phase != PhaseLobby {
			return errWrongPhase
		}
		if c.ID != r.hostID && !showman {
			return errors.New("Начать игру может создатель комнаты или ведущий")
		}
		if r.showmanID == "" {
			return errors.New("Нужен ведущий — займите место ведущего")
		}
		if len(r.activeSeats()) == 0 {
			return errors.New("Нужен хотя бы один игрок")
		}
		r.startGame()
		return nil

	case "restart":
		if r.phase != PhaseGameOver {
			return errWrongPhase
		}
		if c.ID != r.hostID && !showman {
			return errNotShowman
		}
		r.stopTimer()
		r.phase = PhaseLobby
		r.cur, r.auc, r.sec, r.fin, r.wr = nil, nil, nil, nil, nil
		r.roundIdx = -1
		r.chooser = -1
		for i := range r.seats {
			r.seats[i].score = 0
		}
		r.system("Новая игра — ждём старта")
		return nil

	case "setScore":
		if !showman {
			return errNotShowman
		}
		if !r.validSeat(a.Seat) {
			return errors.New("Нет такого игрока")
		}
		r.seats[a.Seat].score = a.Amount
		r.system("Ведущий установил счёт игрока %s: %d", r.seats[a.Seat].name, a.Amount)
		return nil

	case "next":
		if !showman {
			return errNotShowman
		}
		return r.next()

	case "skip":
		if !showman {
			return errNotShowman
		}
		if r.phase != PhaseQuestion {
			return errWrongPhase
		}
		r.system("Ведущий показывает ответ")
		r.toAnswer()
		return nil

	case "nextRound":
		if !showman {
			return errNotShowman
		}
		if r.phase == PhaseLobby || r.phase == PhaseGameOver {
			return errWrongPhase
		}
		r.system("Ведущий переходит к следующему раунду")
		r.startRound(r.roundIdx + 1)
		return nil

	case "pick":
		if r.phase != PhaseChoose {
			return errWrongPhase
		}
		if !showman && (me < 0 || me != r.chooser) {
			return errNotYourTurn
		}
		return r.pick(a.Theme, a.Question)

	case "transfer":
		if r.phase != PhaseSecretTransfer {
			return errWrongPhase
		}
		if !showman && me != r.chooser {
			return errNotYourTurn
		}
		return r.transfer(a.Seat)

	case "secretPrice":
		if r.phase != PhaseSecretPrice {
			return errWrongPhase
		}
		if !showman && me != r.sec.recipient {
			return errNotYourTurn
		}
		return r.setSecretPrice(a.Amount)

	case "bid":
		if r.phase != PhaseAuction {
			return errWrongPhase
		}
		if !showman && me != r.auc.turn {
			return errNotYourTurn
		}
		return r.bid(r.auc.turn, a.Kind, a.Amount)

	case "openButtons":
		if !showman {
			return errNotShowman
		}
		if r.phase != PhaseQuestion || !r.cur.reading {
			return errWrongPhase
		}
		r.readingDone()
		return nil

	case "buzz":
		if me < 0 || r.phase != PhaseQuestion {
			return nil
		}
		return r.buzz(me)

	case "say":
		if r.phase != PhaseQuestion || me < 0 || r.cur.answerer != me {
			return errWrongPhase
		}
		r.cur.spoken = clip(strings.TrimSpace(a.Text), 200)
		return nil

	case "judge":
		if !showman {
			return errNotShowman
		}
		if r.phase != PhaseQuestion || r.cur.answerer < 0 {
			return errWrongPhase
		}
		r.applyVerdict(a.Correct)
		return nil

	case "writeAnswer":
		if r.phase != PhaseWritten || !r.isWrittenParticipant(me) {
			return errWrongPhase
		}
		s := &r.seats[me]
		s.answer = clip(strings.TrimSpace(a.Text), 200)
		s.answerSet = true
		if r.allWrittenAnswered() {
			r.endWritten()
		}
		return nil

	case "judgeWritten":
		if !showman {
			return errNotShowman
		}
		if r.phase != PhaseWrittenJudge || !r.isWrittenParticipant(a.Seat) {
			return errWrongPhase
		}
		r.judgeWritten(a.Seat, a.Correct)
		return nil

	case "removeTheme":
		if r.phase != PhaseFinalRemove {
			return errWrongPhase
		}
		if !showman && me != r.fin.turn {
			return errNotYourTurn
		}
		return r.removeTheme(a.Theme)

	case "stake":
		if r.phase != PhaseFinalStake || !contains(r.fin.participants, me) {
			return errWrongPhase
		}
		s := &r.seats[me]
		if a.Amount < 1 || a.Amount > s.score {
			return errors.New("Ставка должна быть от 1 до вашего счёта")
		}
		s.stake = a.Amount
		s.stakeSet = true
		if r.allStakesSet() {
			r.startFinalQuestion()
		}
		return nil
	}
	return errors.New("Неизвестное действие")
}

// ---- места ----

func (r *Room) changeSeat(c *Client, role Role, idx int) error {
	cur := r.roleOf(c)
	if r.phase != PhaseLobby && cur != RoleViewer {
		return errors.New("Во время игры можно только занять свободное место из зрителей")
	}
	switch role {
	case RoleShowman:
		if r.showmanID != "" && r.showmanID != c.ID {
			return errors.New("Место ведущего занято")
		}
	case RolePlayer:
		if idx < 0 || idx >= len(r.seats) || (r.seats[idx].clientID != "" && r.seats[idx].clientID != c.ID) {
			return errors.New("Место занято")
		}
	case RoleViewer:
	default:
		return errors.New("Неизвестная роль")
	}
	// освобождаем прежнее место
	if r.showmanID == c.ID {
		r.showmanID = ""
	}
	if i := r.seatOf(c); i >= 0 {
		r.seats[i] = seat{}
	}
	switch role {
	case RoleShowman:
		r.showmanID = c.ID
	case RolePlayer:
		r.seats[idx] = seat{clientID: c.ID, name: c.Name}
	}
	r.system("%s теперь %s", c.Name, r.roleLabel(c))
	return nil
}

// ---- раунды ----

func (r *Room) rounds() []siq.Round { return r.pack.Archive.Package.Rounds }

func (r *Room) round() *siq.Round {
	if r.roundIdx < 0 || r.roundIdx >= len(r.rounds()) {
		return nil
	}
	return &r.rounds()[r.roundIdx]
}

func roundHasQuestions(rd *siq.Round) bool {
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
	for i := range r.seats {
		r.seats[i].score = 0
	}
	r.chooser = -1
	r.system("Игра началась! Пакет «%s»", r.pack.Name())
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
	r.phase = PhaseRoundIntro
	r.system("Раунд «%s»", rd.Name)
	r.setTimer(r.cfg.IntroTime, r.afterIntro)
}

func (r *Room) afterIntro() {
	if r.round().IsFinal() {
		r.startFinal()
		return
	}
	r.stopTimer()
	r.ensureChooser()
	r.phase = PhaseChoose
	if r.chooser >= 0 {
		r.system("Вопрос выбирает %s", r.seatName(r.chooser))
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
	r.chooser = act[rand.IntN(len(act))]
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
	switch r.phase {
	case PhaseRoundIntro:
		r.afterIntro()
	case PhaseQuestion:
		if r.cur.reading {
			r.readingDone()
		} else {
			return errWrongPhase
		}
	case PhaseWritten:
		r.endWritten()
	case PhaseAnswer:
		r.afterAnswer()
	case PhaseFinalStake:
		r.fillMissingStakes()
		r.startFinalQuestion()
	default:
		return errWrongPhase
	}
	return nil
}

// ---- выбор вопроса ----

func (r *Room) pick(ti, qi int) error {
	rd := r.round()
	if ti < 0 || ti >= len(rd.Themes) || qi < 0 || qi >= len(rd.Themes[ti].Questions) {
		return errors.New("Нет такого вопроса")
	}
	key := [2]int{ti, qi}
	if r.played[key] {
		return errors.New("Этот вопрос уже сыгран")
	}
	r.played[key] = true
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
	r.system("%s: «%s» за %d", r.seatName(r.chooser), r.cur.themeName, q.Price)

	switch r.cur.kind {
	case siq.QSecret, siq.QSecretPublicPrice, siq.QSecretNoQuestion:
		r.sec = &secret{candidates: r.secretCandidates(), recipient: -1}
		r.phase = PhaseSecretTransfer
		r.system("Кот в мешке! %s передаёт вопрос другому игроку", r.seatName(r.chooser))
		if len(r.sec.candidates) == 1 {
			return r.transfer(r.sec.candidates[0])
		}
	case siq.QStake, siq.QStakeAll:
		r.startAuction()
	case siq.QNoRisk:
		r.cur.price *= 2
		r.cur.noRisk = true
		r.cur.fixed = r.chooser
		r.system("Вопрос без риска: цена удвоена, за ошибку очки не снимаются")
		r.startQuestion()
	case siq.QForAll:
		r.system("Вопрос для всех — отвечают все игроки письменно")
		r.startWritten(false, r.activeSeats())
	case siq.QForYourself:
		r.cur.fixed = r.chooser
		r.system("Вопрос для себя — отвечает только %s", r.seatName(r.chooser))
		r.startQuestion()
	default:
		r.startQuestion()
	}
	return nil
}

// ---- кот в мешке ----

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
	if !contains(r.sec.candidates, to) {
		return errors.New("Этому игроку передать нельзя")
	}
	r.sec.recipient = to
	r.cur.fixed = to
	r.system("Кот достаётся игроку %s", r.seatName(to))

	price := r.cur.price
	if p := r.cur.question.Param("price"); p != nil && p.NumberSet != nil {
		ns := p.NumberSet
		switch {
		case ns.Minimum == 0 && ns.Maximum == 0:
		case ns.Minimum == ns.Maximum:
			price = ns.Minimum
		default:
			r.sec.options = numberOptions(ns.Minimum, ns.Maximum, ns.Step)
			r.phase = PhaseSecretPrice
			return nil
		}
	}
	return r.setSecretPrice(price)
}

// maxNumberOptions caps how many prices a secret-question recipient is offered.
const maxNumberOptions = 50

// numberOptions lists the prices a secret-question recipient may choose from:
// min, then every step below max, then max, at most maxNumberOptions in all.
// It never returns an empty slice, even for a malformed numberSet from an
// uploaded package (min > max, step <= 0).
func numberOptions(min, max, step int) []int {
	if min > max {
		min, max = max, min
	}
	if min == max {
		return []int{min}
	}
	if step <= 0 {
		return []int{min, max}
	}
	out := []int{min}
	for v := min + step; v < max && v > min && len(out) < maxNumberOptions-1; v += step {
		out = append(out, v)
	}
	return append(out, max)
}

func (r *Room) setSecretPrice(price int) error {
	if r.phase == PhaseSecretPrice && !contains(r.sec.options, price) {
		return errors.New("Выберите одну из предложенных цен")
	}
	r.cur.price = price
	if r.cur.kind == siq.QSecretNoQuestion {
		r.seats[r.sec.recipient].score += price
		r.system("%s получает %d без вопроса", r.seatName(r.sec.recipient), price)
		r.toAnswer()
		return nil
	}
	r.system("Цена вопроса — %d", price)
	r.startQuestion()
	return nil
}

// ---- аукцион ----

func (r *Room) startAuction() {
	r.phase = PhaseAuction
	r.auc = &auction{bids: map[int]int{}, leader: -1, amount: r.cur.price, turn: r.chooser}
	r.system("Аукцион! Первую ставку делает %s", r.seatName(r.chooser))
	if r.chooser < 0 {
		r.finishAuction()
	}
}

func (r *Room) bid(seat int, kind string, amount int) error {
	a := r.auc
	s := &r.seats[seat]
	switch kind {
	case "pass":
		if a.leader < 0 && seat == r.chooser {
			return errors.New("Первую ставку пропустить нельзя")
		}
		a.bids[seat] = -1
		r.system("%s: пас", s.name)
	case "allin":
		if a.leader >= 0 && s.score <= a.amount {
			return errors.New("Недостаточно очков для ва-банка")
		}
		if a.leader < 0 && s.score < a.amount {
			return errors.New("Очков меньше номинала — ставьте номинал")
		}
		a.amount, a.leader, a.allIn = s.score, seat, true
		a.bids[seat] = s.score
		a.order = append(a.order, seat)
		r.system("%s идёт ва-банк: %d", s.name, s.score)
	case "raise":
		if a.allIn {
			return errors.New("После ва-банка можно только пойти ва-банк или спасовать")
		}
		nominal := a.leader < 0 && amount == a.amount
		if !nominal {
			min := a.amount
			if a.leader >= 0 {
				min = a.amount + 100
			}
			if amount < min {
				return errors.New("Ставка должна быть не меньше " + strconv.Itoa(min))
			}
			if amount > s.score {
				return errors.New("Ставка больше вашего счёта")
			}
		}
		a.amount, a.leader = amount, seat
		a.allIn = !nominal && amount == s.score
		a.bids[seat] = amount
		a.order = append(a.order, seat)
		r.system("%s ставит %d", s.name, amount)
	default:
		return errors.New("Неизвестная ставка")
	}
	r.advanceAuction(seat)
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
	r.system("Аукцион выиграл %s со ставкой %d", r.seatName(winner), a.amount)
	r.startQuestion()
}

// ---- вопрос с кнопкой ----

func readingTime(items []siq.Item) time.Duration {
	var d time.Duration
	for _, it := range items {
		switch it.Kind() {
		case siq.ItemText:
			d += time.Duration(utf8.RuneCountInString(it.Value)) * 65 * time.Millisecond
		case siq.ItemImage:
			if x := it.Dur(); x > 0 {
				d += x
			} else {
				d += 4 * time.Second
			}
		case siq.ItemAudio, siq.ItemVideo:
			if x := it.Dur(); x > 0 {
				d += x
			} else {
				d += 15 * time.Second
			}
		default:
			d += 5 * time.Second
		}
	}
	return max(3*time.Second, min(d, 90*time.Second))
}

func (r *Room) startQuestion() {
	r.phase = PhaseQuestion
	c := r.cur
	body := c.question.Body()
	c.content = r.buildContent(body)
	c.reading = true
	c.buttonsOpen = false
	c.answerer = -1
	r.setTimer(readingTime(body), r.readingDone)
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
	r.setTimer(r.cfg.ButtonTime, func() {
		r.system("Никто не ответил")
		r.toAnswer()
	})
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
		return errors.New("Вы уже отвечали на этот вопрос")
	}
	now := time.Now()
	if now.Before(s.blockedUntil) {
		return nil
	}
	if !c.buttonsOpen {
		s.blockedUntil = now.Add(r.cfg.FalseStart)
		return errors.New("Фальстарт! Кнопка заблокирована на секунду")
	}
	r.beginAnswer(seat)
	return nil
}

func (r *Room) beginAnswer(seat int) {
	c := r.cur
	c.answerer = seat
	c.buttonsOpen = false
	c.spoken = ""
	r.system("Отвечает %s", r.seatName(seat))
	r.setTimer(r.cfg.AnswerTime, func() {
		r.system("%s не успевает ответить", r.seatName(seat))
		r.applyVerdict(false)
	})
}

func (r *Room) applyVerdict(correct bool) {
	c := r.cur
	seat := c.answerer
	s := &r.seats[seat]
	if correct {
		s.score += c.price
		r.chooser = seat
		r.system("%s отвечает верно: +%d", s.name, c.price)
		r.toAnswer()
		return
	}
	if c.noRisk {
		r.system("%s ошибается — вопрос без риска, очки не снимаются", s.name)
	} else {
		s.score -= c.price
		r.system("%s ошибается: −%d", s.name, c.price)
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
	r.phase = PhaseAnswer
	c := r.cur
	c.reading, c.buttonsOpen = false, false
	c.answerer = -1
	c.answerContent = r.buildContent(c.question.AnswerContent())
	d := r.cfg.AnswerShowTime
	if len(c.answerContent) > 0 {
		d += 3 * time.Second
	}
	r.setTimer(d, r.afterAnswer)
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
	r.phase = PhaseChoose
	if r.chooser >= 0 {
		r.system("Вопрос выбирает %s", r.seatName(r.chooser))
	}
}

// ---- письменные ответы (вопрос для всех и финал) ----

func (r *Room) startWritten(isFinal bool, participants []int) {
	r.phase = PhaseWritten
	r.wr = &written{participants: participants, final: isFinal}
	for _, i := range participants {
		s := &r.seats[i]
		s.answer, s.answerSet, s.verdict = "", false, 0
		if !isFinal {
			s.stake = r.cur.price
		}
	}
	body := r.cur.question.Body()
	r.cur.content = r.buildContent(body)
	d := r.cfg.WrittenTime
	if isFinal {
		d = r.cfg.FinalTime
	}
	r.setTimer(readingTime(body)+d, r.endWritten)
	if len(participants) == 0 {
		r.toAnswer()
	}
}

func (r *Room) isWrittenParticipant(i int) bool {
	return r.wr != nil && contains(r.wr.participants, i)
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
	r.phase = PhaseWrittenJudge
	r.system("Приём ответов окончен — ведущий проверяет")
}

func (r *Room) judgeWritten(seat int, correct bool) {
	v := -1
	if correct {
		v = 1
	}
	r.seats[seat].verdict = v
	for _, i := range r.wr.participants {
		if r.seats[i].verdict == 0 {
			return
		}
	}
	for _, i := range r.wr.participants {
		s := &r.seats[i]
		if s.verdict == 1 {
			s.score += s.stake
			r.system("%s: верно, +%d", s.name, s.stake)
		} else {
			s.score -= s.stake
			r.system("%s: неверно, −%d", s.name, s.stake)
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
		r.system("Ни у кого нет положительного счёта — финал не разыгрывается")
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
	r.phase = PhaseFinalRemove
	r.system("Финал! Игроки по очереди убирают темы. Начинает %s", r.seatName(r.fin.turn))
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
		return errors.New("Эту тему убрать нельзя")
	}
	r.fin.removed[ti] = true
	r.system("%s убирает тему «%s»", r.seatName(r.fin.turn), themes[ti].Name)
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
	r.phase = PhaseFinalStake
	r.system("Финальная тема — «%s». Делайте ставки", r.round().Themes[r.fin.theme].Name)
	r.setTimer(r.cfg.FinalStakeTime, func() {
		r.fillMissingStakes()
		r.startFinalQuestion()
	})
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
		r.system("В финальной теме нет вопроса — финал не разыгрывается")
		r.gameOver()
		return
	}
	t := themes[r.fin.theme]
	q := &t.Questions[0]
	r.cur = &current{
		theme: r.fin.theme, q: 0, question: q, themeName: t.Name,
		kind: q.Kind(), price: 0, answerer: -1, fixed: -1,
	}
	r.system("Финальный вопрос. Пишите ответы")
	r.startWritten(true, r.fin.participants)
}

func (r *Room) gameOver() {
	r.stopTimer()
	r.phase = PhaseGameOver
	r.cur, r.auc, r.sec, r.wr = nil, nil, nil, nil
	best := -1
	for _, i := range r.activeSeats() {
		if best < 0 || r.seats[i].score > r.seats[best].score {
			best = i
		}
	}
	if best >= 0 {
		r.system("Игра окончена! Победитель — %s (%d)", r.seats[best].name, r.seats[best].score)
	} else {
		r.system("Игра окончена")
	}
}

// ---- утилиты ----

func (r *Room) validSeat(i int) bool {
	return i >= 0 && i < len(r.seats) && r.seats[i].clientID != ""
}

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
