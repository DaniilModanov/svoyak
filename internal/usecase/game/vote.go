package game

import (
	"errors"
	"time"

	"svoyak/internal/entity"
	"svoyak/internal/randhex"
)

// This file lets the players replace a showman who is offline without waiting
// for the whole OfflineTimeout. A vote that passes does exactly what the
// timeout does, only earlier: see freeOverdue in away.go.

var (
	errVoteOver    = errors.New("Это голосование уже закончилось")
	errVotePlayers = errors.New("Голосовать могут только игроки за столом, которые в сети")
	errVoted       = errors.New("Вы уже проголосовали")
)

const (
	// voteDelay keeps a page reload or a short network drop from starting a vote.
	voteDelay   = 15 * time.Second
	voteIDBytes = 8
)

// showmanVote goes with one absence of the showman. It is not saved: after a
// restart everybody has been away since then, and the absence is a new one.
type showmanVote struct {
	// id tells this absence from any other, also from one before a restart:
	// a press that was held up on the way must not count in a later vote.
	id      string
	showman *Client
	timer   *time.Timer
	open    bool            // voteDelay has passed
	votes   map[string]bool // client IDs; kept while the voter is offline or not seated
}

// watchShowman starts a vote when the showman goes offline and drops it when
// they are back or are not the showman any more.
func (r *Room) watchShowman() {
	c := r.clients[r.showmanID]
	isAway := !r.closed && c != nil && c.away != nil
	if v := r.vote; v != nil {
		if isAway && v.showman == c {
			return
		}
		v.timer.Stop()
		r.vote = nil
		if len(v.votes) > 0 && v.showman == c {
			r.systemf("%s снова в сети — голосование отменено", c.Name)
		}
	}
	if !isAway {
		return
	}
	v := &showmanVote{id: randhex.String(voteIDBytes), showman: c, votes: map[string]bool{}}
	v.timer = time.AfterFunc(voteDelay, r.timerFunc(
		func() bool { return r.vote == v },
		func() { v.open = true },
	))
	r.vote = v
}

// countVotes counts only the players who are at the table and online now, so
// the result may change when one of them leaves, returns or changes seat.
// needed is more than half of them, or 0 if there is nobody to vote.
func (r *Room) countVotes() (votes, needed int) {
	voters := 0
	for _, id := range r.seatedIDs() {
		if !r.online(id) {
			continue
		}
		voters++
		if r.vote.votes[id] {
			votes++
		}
	}
	if voters == 0 {
		return 0, 0
	}
	return votes, voters/2 + 1
}

// votePassed: with nobody left to vote nothing passes, and the timeout decides.
// While the server stops, players go offline one by one, and the last of them
// is not a majority.
func (r *Room) votePassed() bool {
	if r.vote == nil || !r.vote.open || r.suspended {
		return false
	}
	votes, needed := r.countVotes()
	return needed > 0 && votes >= needed
}

func (r *Room) onVoteShowman(by actor, a entity.Action) error {
	v := r.vote
	switch {
	case v == nil || !v.open || v.id != a.Vote:
		return errVoteOver
	case by.seat < 0 || by.client.conns == 0:
		return errVotePlayers
	case v.votes[by.client.ID]:
		return errVoted
	}
	v.votes[by.client.ID] = true
	votes, needed := r.countVotes()
	r.systemf("%s голосует за смену ведущего: %d из %d", by.client.Name, votes, needed)
	return nil
}

func (r *Room) showmanVoteView(who viewer) *ShowmanVoteView {
	if r.vote == nil || !r.vote.open {
		return nil
	}
	votes, needed := r.countVotes()
	return &ShowmanVoteView{
		ID: r.vote.id, Votes: votes, Needed: needed,
		CanVote: who.seat >= 0 && who.client.conns > 0, Voted: r.vote.votes[who.client.ID],
	}
}
