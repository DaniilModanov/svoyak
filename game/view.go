package game

import (
	"sort"
	"time"

	"svoyak/siq"
)

var kindLabels = map[string]string{
	siq.QSecret:            "Кот в мешке",
	siq.QSecretPublicPrice: "Кот в мешке",
	siq.QSecretNoQuestion:  "Кот в мешке",
	siq.QStake:             "Аукцион",
	siq.QStakeAll:          "Ставка для всех",
	siq.QNoRisk:            "Без риска",
	siq.QForAll:            "Вопрос для всех",
	siq.QForYourself:       "Вопрос для себя",
}

// View строит персональное представление состояния для клиента:
// правильный ответ видит только ведущий, чужие ставки и письменные ответы
// скрыты до проверки.
func (r *Room) View(c *Client) View {
	r.mu.Lock()
	defer r.mu.Unlock()

	showman := c.ID == r.showmanID
	me := r.seatOf(c)
	reveal := r.phase == PhaseWrittenJudge || r.phase == PhaseAnswer || r.phase == PhaseGameOver

	v := View{
		ServerNow: time.Now().UnixMilli(),
		Room:      r.infoLocked(),
		Me:        MeView{ID: c.ID, Name: c.Name, Role: r.roleOf(c), Seat: me, IsHost: c.ID == r.hostID},
		Phase:     r.phase,
		HostID:    r.hostID,
		Chooser:   r.chooser,
		Feed:      append([]FeedEntry(nil), r.feed...),
	}
	if !r.deadline.IsZero() {
		v.Deadline = r.deadline.UnixMilli()
		v.DeadlineDur = r.deadlineDur.Milliseconds()
	}
	if sm := r.clients[r.showmanID]; sm != nil {
		v.Showman = &Person{ID: sm.ID, Name: sm.Name, Online: sm.conns > 0}
	}

	var participants []int
	if r.wr != nil {
		participants = r.wr.participants
	} else if r.fin != nil {
		participants = r.fin.participants
	}

	for i, s := range r.seats {
		sv := SeatView{Index: i, Empty: s.clientID == ""}
		if !sv.Empty {
			sv.Name = s.name
			sv.Score = s.score
			sv.Online = r.online(s.clientID)
			sv.IsMe = i == me
			sv.Tried = s.tried
			sv.Participant = contains(participants, i)
			sv.StakeSet = s.stakeSet
			sv.AnswerSet = s.answerSet
			sv.Verdict = s.verdict
			if sv.Participant && (showman || sv.IsMe || reveal || (r.wr != nil && !r.wr.final)) {
				st := s.stake
				sv.Stake = &st
			}
			if sv.Participant && s.answerSet && (showman || sv.IsMe || reveal) {
				ans := s.answer
				sv.Answer = &ans
			}
		}
		v.Seats = append(v.Seats, sv)
	}

	for _, cl := range r.clients {
		if cl.ID != r.showmanID && r.seatOf(cl) < 0 {
			v.Viewers = append(v.Viewers, Person{ID: cl.ID, Name: cl.Name, Online: cl.conns > 0})
		}
	}
	sort.Slice(v.Viewers, func(i, j int) bool { return v.Viewers[i].Name < v.Viewers[j].Name })

	pkg := r.pack.Archive.Package
	v.Pack = PackView{Name: pkg.Name, Authors: pkg.Info.Authors}
	if lp := pkg.LogoPath(); lp != "" {
		if _, ok := r.pack.Archive.Media(lp); ok {
			v.Pack.Logo = r.mediaURL(lp)
		}
	}
	for _, rd := range pkg.Rounds {
		v.Pack.Rounds = append(v.Pack.Rounds, rd.Name)
	}

	if rd := r.round(); rd != nil && r.phase != PhaseLobby && r.phase != PhaseGameOver {
		rv := &RoundView{Index: r.roundIdx, Name: rd.Name, Final: rd.IsFinal()}
		for ti, t := range rd.Themes {
			tv := ThemeView{Name: t.Name}
			if r.fin != nil {
				tv.Removed = r.fin.removed[ti]
			}
			if !rd.IsFinal() {
				for qi, q := range t.Questions {
					tv.Questions = append(tv.Questions, CellView{Price: q.Price, Played: r.played[[2]int{ti, qi}]})
				}
			}
			rv.Themes = append(rv.Themes, tv)
		}
		v.Round = rv
	}

	if cq := r.cur; cq != nil {
		qv := &QuestionView{
			Theme: cq.themeName, Price: cq.price, Kind: cq.kind, KindLabel: kindLabels[cq.kind],
			Reading: cq.reading, ButtonsOpen: cq.buttonsOpen, Answerer: cq.answerer, Fixed: cq.fixed,
			NoRisk: cq.noRisk, Spoken: cq.spoken,
		}
		if r.phase == PhaseQuestion || r.phase == PhaseWritten || r.phase == PhaseWrittenJudge || r.phase == PhaseAnswer {
			qv.Content = cq.content
		}
		if showman || r.phase == PhaseAnswer || r.phase == PhaseWrittenJudge {
			qv.Right = cq.question.Right
			qv.Comment = cq.question.Info.Comments
			if showman {
				qv.Wrong = cq.question.Wrong
			}
		}
		if r.phase == PhaseAnswer {
			qv.AnswerContent = cq.answerContent
		}
		v.Question = qv
	}

	if a := r.auc; a != nil && r.phase == PhaseAuction {
		av := &AuctionView{Amount: a.amount, Leader: a.leader, Turn: a.turn, AllIn: a.allIn}
		for _, i := range r.activeSeats() {
			if b, ok := a.bids[i]; ok {
				av.Bids = append(av.Bids, BidView{Seat: i, Amount: max(b, 0), Pass: b == -1})
			}
		}
		v.Auction = av
	}
	if s := r.sec; s != nil && (r.phase == PhaseSecretTransfer || r.phase == PhaseSecretPrice) {
		v.Secret = &SecretView{Candidates: s.candidates, Options: s.options, Recipient: s.recipient}
	}
	if r.wr != nil {
		v.Written = &WrittenView{Final: r.wr.final, Participants: r.wr.participants}
	}
	if f := r.fin; f != nil {
		v.Final = &FinalView{Participants: f.participants, Turn: f.turn, Theme: f.theme}
	}
	return v
}
