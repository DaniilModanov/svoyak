package game

import (
	"cmp"
	"fmt"
	"slices"

	"svoyak/internal/entity"
)

// This file keeps the results of the current game. They are counted as the
// game goes: the feed forgets old entries, and a seat forgets its player.

// record is what one participant has done in this game. It outlives the seat:
// a player may lose it, come back to another one, or never return.
type record struct {
	client *Client
	// score is always the points of all rounds plus the showman's edits.
	score  int
	rounds map[int]int // points by round index
	edits  int         // what the showman's edits add up to
	right  int
	wrong  int
	best   *taken // the most expensive question answered right
	gone   bool   // had no seat when the game ended
}

type taken struct {
	theme string
	price int
}

// recordOf returns the record of a participant, or nil if they are not playing.
func (r *Room) recordOf(clientID string) *record {
	i := slices.IndexFunc(r.records, func(rec *record) bool { return rec.client.ID == clientID })
	if i < 0 {
		return nil
	}
	return r.records[i]
}

// enroll gives a participant who plays in this game a record, unless they
// have one from before they lost their seat.
func (r *Room) enroll(c *Client) {
	if r.recordOf(c.ID) == nil {
		r.records = append(r.records, &record{client: c, rounds: map[int]int{}})
	}
}

// strikeOff drops the record of a player who has become the showman: they are
// no longer a player, and their score is lost.
func (r *Room) strikeOff(c *Client) {
	if r.phase != entity.PhaseGameOver {
		r.records = slices.DeleteFunc(r.records, func(rec *record) bool { return rec.client == c })
	}
}

// award changes a player's score by the rules of the game.
func (r *Room) award(seat, points int) {
	s := &r.seats[seat]
	s.score += points
	if rec := r.recordOf(s.clientID); rec != nil {
		rec.score += points
		rec.rounds[r.roundIdx] += points
	}
}

// answered counts a judged answer to the current question. The price is what
// was at stake for this player.
func (r *Room) answered(seat, price, verdict int) {
	points := price
	switch {
	case verdict == verdictRight:
	case r.cur.noRisk:
		points = 0
	default:
		points = -price
	}
	r.award(seat, points)
	rec := r.recordOf(r.seats[seat].clientID)
	if rec == nil {
		return
	}
	if verdict != verdictRight {
		rec.wrong++
		return
	}
	rec.right++
	if rec.best == nil || price > rec.best.price {
		rec.best = &taken{theme: r.cur.themeName, price: price}
	}
}

// editScore sets a player's score by the showman's hand.
func (r *Room) editScore(seat, score int) {
	s := &r.seats[seat]
	if rec := r.recordOf(s.clientID); rec != nil {
		rec.edits += score - s.score
		rec.score = score
	}
	s.score = score
}

// closeRecords notes who stayed to the end. Whatever happens to the seats
// afterwards does not change the results.
func (r *Room) closeRecords() {
	for _, rec := range r.records {
		rec.gone = r.seatOf(rec.client) < 0
	}
}

// standings lists the records from the first place to the last, and then those
// who did not stay to the end: they have no place. Players with equal scores
// share a place, and the next one is skipped: 1, 1, 3.
func (r *Room) standings() (list []*record, places []int) {
	list = slices.Clone(r.records)
	slices.SortStableFunc(list, func(a, b *record) int {
		if a.gone != b.gone {
			if a.gone {
				return 1
			}
			return -1
		}
		return cmp.Compare(b.score, a.score)
	})
	places = make([]int, len(list))
	for i, rec := range list {
		switch {
		case rec.gone:
		case i > 0 && list[i-1].score == rec.score:
			places[i] = places[i-1]
		default:
			places[i] = i + 1
		}
	}
	return list, places
}

// bestRound is the round that brought the player the most points, the earliest
// of equal ones. A round without a gain is not a best one.
func (r *Room) bestRound(rec *record) *BestRoundView {
	best, points := -1, 0
	for i := range r.rounds() {
		if rec.rounds[i] > points {
			best, points = i, rec.rounds[i]
		}
	}
	if best < 0 {
		return nil
	}
	name := r.rounds()[best].Name
	if name == "" {
		name = fmt.Sprintf("Раунд %d", best+1)
	}
	return &BestRoundView{Name: name, Points: points}
}

func (r *Room) resultViews(who viewer) []ResultView {
	if r.phase != entity.PhaseGameOver {
		return nil
	}
	list, places := r.standings()
	out := make([]ResultView, 0, len(list))
	for i, rec := range list {
		v := ResultView{
			Place: places[i], Name: rec.client.Name, IsMe: rec.client == who.client, Score: rec.score,
			Right: rec.right, Wrong: rec.wrong, Edits: rec.edits, BestRound: r.bestRound(rec),
		}
		if rec.best != nil {
			v.BestQuestion = &BestQuestionView{Theme: rec.best.theme, Price: rec.best.price}
		}
		out = append(out, v)
	}
	return out
}
