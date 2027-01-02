package game

import (
	"slices"
	"strings"
	"time"

	"svoyak/internal/entity"
)

// viewer — для кого строится View.
type viewer struct {
	client  *Client
	seat    int // -1 — не игрок
	showman bool
}

// nonNil заменяет nil пустым срезом. Клиент ждёт массив в каждом поле без
// omitempty, а nil в JSON — это null, и отрисовка на нём падает.
func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// View строит персональное представление состояния для клиента:
// правильный ответ видит только ведущий, чужие ставки и письменные ответы
// скрыты до проверки.
func (r *Room) View(c *Client) View {
	r.mu.Lock()
	defer r.mu.Unlock()

	who := viewer{client: c, seat: r.seatOf(c), showman: c.ID == r.showmanID}
	v := View{
		ServerNow: time.Now().UnixMilli(),
		Room:      r.infoLocked(),
		Me:        r.meView(who),
		Phase:     r.phase,
		HostID:    r.hostID,
		Showman:   r.showmanView(),
		Seats:     r.seatViews(who),
		Viewers:   r.viewerViews(),
		Pack:      r.packView(),
		Round:     r.roundView(),
		Chooser:   r.chooser,
		Question:  r.questionView(who),
		Auction:   r.auctionView(),
		Secret:    r.secretView(),
		Written:   r.writtenView(),
		Final:     r.finalView(),
		Loading:   r.loadingView(who),
		Results:   r.resultViews(who),

		ShowmanVote: r.showmanVoteView(who),
		Feed:        append([]entity.FeedEntry{}, r.feed...),
	}
	r.timerView(&v)
	return v
}

func (r *Room) inPhase(phases ...entity.Phase) bool { return slices.Contains(phases, r.phase) }

func (r *Room) meView(who viewer) MeView {
	c := who.client
	v := MeView{ID: c.ID, Name: c.Name, Role: r.roleOf(c), Seat: who.seat, IsHost: c.ID == r.hostID}
	if l := c.left; l != nil {
		v.Left = &LeftView{Role: l.role, ByShowman: l.byShowman, Score: l.score}
	}
	return v
}

func (r *Room) showmanView() *Person {
	c := r.clients[r.showmanID]
	if c == nil {
		return nil
	}
	return &Person{ID: c.ID, Name: c.Name, Online: c.conns > 0, FreesAt: c.freesAt()}
}

func (r *Room) seatViews(who viewer) []SeatView {
	out := make([]SeatView, 0, len(r.seats))
	for i := range r.seats {
		out = append(out, r.seatView(i, who))
	}
	return out
}

func (r *Room) seatView(i int, who viewer) SeatView {
	s := r.seats[i]
	if s.clientID == "" {
		return SeatView{Index: i, Empty: true}
	}
	sv := SeatView{
		Index:       i,
		Name:        s.name,
		Score:       s.score,
		Online:      r.online(s.clientID),
		FreesAt:     r.clients[s.clientID].freesAt(),
		IsMe:        i == who.seat,
		Tried:       s.tried,
		Participant: slices.Contains(r.participants(), i),
		StakeSet:    s.stakeSet,
		AnswerSet:   s.answerSet,
		Verdict:     s.verdict,
	}
	if !sv.Participant {
		return sv
	}
	visible := who.showman || sv.IsMe || r.inPhase(entity.PhaseWrittenJudge, entity.PhaseAnswer, entity.PhaseGameOver)
	// Ставка в «вопросе для всех» — цена вопроса, её не скрывают.
	if visible || (r.wr != nil && !r.wr.final) {
		sv.Stake = &s.stake
	}
	if visible && s.answerSet {
		sv.Answer = &s.answer
	}
	return sv
}

// participants — места, которые пишут ответы или играют в финале.
func (r *Room) participants() []int {
	switch {
	case r.wr != nil:
		return r.wr.participants
	case r.fin != nil:
		return r.fin.participants
	default:
		return nil
	}
}

func (r *Room) viewerViews() []Person {
	var out []Person
	for _, c := range r.clients {
		if c.ID != r.showmanID && r.seatOf(c) < 0 {
			out = append(out, Person{ID: c.ID, Name: c.Name, Online: c.conns > 0})
		}
	}
	slices.SortFunc(out, func(a, b Person) int { return strings.Compare(a.Name, b.Name) })
	return nonNil(out)
}

func (r *Room) packView() PackView {
	pkg := r.pack.Archive.Package
	v := PackView{Name: pkg.Name, Authors: pkg.Info.Authors}
	if lp := pkg.LogoPath(); lp != "" {
		if _, ok := r.pack.Archive.Media(lp); ok {
			v.Logo = r.mediaURL(lp)
		}
	}
	for i := range pkg.Rounds {
		v.Rounds = append(v.Rounds, pkg.Rounds[i].Name)
	}
	v.Rounds = nonNil(v.Rounds)
	return v
}

func (r *Room) roundView() *RoundView {
	rd := r.round()
	if rd == nil || r.inPhase(entity.PhaseLobby, entity.PhaseGameOver) {
		return nil
	}
	v := &RoundView{Index: r.roundIdx, Name: rd.Name, Final: rd.IsFinal()}
	for ti, t := range rd.Themes {
		tv := ThemeView{Name: t.Name, Removed: r.fin != nil && r.fin.removed[ti]}
		if !v.Final {
			for qi, q := range t.Questions {
				tv.Questions = append(tv.Questions, CellView{Price: q.Price, Played: r.played[[2]int{ti, qi}]})
			}
		}
		tv.Questions = nonNil(tv.Questions)
		v.Themes = append(v.Themes, tv)
	}
	v.Themes = nonNil(v.Themes)
	return v
}

func (r *Room) questionView(who viewer) *QuestionView {
	cq := r.cur
	if cq == nil {
		return nil
	}
	v := &QuestionView{
		Theme: cq.themeName, Price: cq.price, Kind: cq.kind, KindLabel: kindLabel(cq.kind),
		Reading: cq.reading, ButtonsOpen: cq.buttonsOpen, Answerer: cq.answerer, Fixed: cq.fixed,
		NoRisk: cq.noRisk, Spoken: cq.spoken,
	}
	if r.inPhase(entity.PhaseQuestion, entity.PhaseWritten, entity.PhaseWrittenJudge, entity.PhaseAnswer) {
		v.Content = cq.content
	}
	if r.loading() != nil && r.phase != entity.PhaseAnswer {
		// Only what has to be loaded: the text is for everybody at the same moment.
		v.Content = slices.DeleteFunc(slices.Clone(cq.content), func(c Content) bool { return !isMedia(c) })
	}
	v.Content = nonNil(v.Content)
	if who.showman || r.inPhase(entity.PhaseWrittenJudge, entity.PhaseAnswer) {
		v.Right = cq.question.Right
		v.Comment = cq.question.Info.Comments
	}
	if who.showman {
		v.Wrong = cq.question.Wrong
	}
	if r.phase == entity.PhaseAnswer {
		v.AnswerContent = cq.answerContent
	}
	return v
}

func (r *Room) auctionView() *AuctionView {
	a := r.auc
	if a == nil || r.phase != entity.PhaseAuction {
		return nil
	}
	v := &AuctionView{Amount: a.amount, Leader: a.leader, Turn: a.turn, AllIn: a.allIn}
	for _, i := range r.activeSeats() {
		if b, ok := a.bids[i]; ok {
			v.Bids = append(v.Bids, BidView{Seat: i, Amount: max(b, 0), Pass: b == -1})
		}
	}
	v.Bids = nonNil(v.Bids)
	return v
}

func (r *Room) secretView() *SecretView {
	if r.sec == nil || !r.inPhase(entity.PhaseSecretTransfer, entity.PhaseSecretPrice) {
		return nil
	}
	return &SecretView{Candidates: nonNil(r.sec.candidates), Options: r.sec.options, Recipient: r.sec.recipient}
}

func (r *Room) writtenView() *WrittenView {
	if r.wr == nil {
		return nil
	}
	return &WrittenView{Final: r.wr.final, Participants: nonNil(r.wr.participants)}
}

func (r *Room) finalView() *FinalView {
	if r.fin == nil {
		return nil
	}
	return &FinalView{Participants: nonNil(r.fin.participants), Turn: r.fin.turn, Theme: r.fin.theme}
}

func kindLabel(kind string) string {
	switch kind {
	case entity.QSecret, entity.QSecretPublicPrice, entity.QSecretNoQuestion:
		return "Кот в мешке"
	case entity.QStake:
		return "Аукцион"
	case entity.QStakeAll:
		return "Ставка для всех"
	case entity.QNoRisk:
		return "Без риска"
	case entity.QForAll:
		return "Вопрос для всех"
	case entity.QForYourself:
		return "Вопрос для себя"
	default:
		return ""
	}
}
