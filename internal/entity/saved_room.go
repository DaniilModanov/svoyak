package entity

import "time"

// SavedRoom is a room as it is written to disk. It shares nothing that changes
// with the room, so it may be encoded without holding the game.
type SavedRoom struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Password string          `json:"password,omitempty"`
	MediaKey string          `json:"mediaKey"`
	Config   Config          `json:"config"`
	Host     string          `json:"host"`
	Showman  string          `json:"showman,omitempty"`
	Former   string          `json:"former,omitempty"` // whose showman's place is free; saves of older versions lack it
	Clients  []SavedClient   `json:"clients"`
	Seats    []SavedSeat     `json:"seats"`
	Phase    Phase           `json:"phase"`
	Round    int             `json:"round"`
	Played   [][2]int        `json:"played,omitempty"`
	Chooser  int             `json:"chooser"`
	Question *SavedQuestion  `json:"question,omitempty"`
	Auction  *SavedAuction   `json:"auction,omitempty"`
	Secret   *SavedSecret    `json:"secret,omitempty"`
	Final    *SavedFinal     `json:"final,omitempty"`
	Written  *SavedWritten   `json:"written,omitempty"`
	Records  []SavedRecord   `json:"records,omitempty"`
	Feed     []FeedEntry     `json:"feed,omitempty"`
	Timer    *SavedCountdown `json:"timer,omitempty"`
	TimerID  int             `json:"timerId"`
}

// SavedClient is a member of the room, present or not.
type SavedClient struct {
	ID    string     `json:"id"`
	Token string     `json:"token"`
	Name  string     `json:"name"`
	Left  *SavedLeft `json:"left,omitempty"`
}

// SavedLeft is the place a member lost while they were away.
type SavedLeft struct {
	Role      Role `json:"role"`
	ByShowman bool `json:"byShowman,omitempty"`
	Score     int  `json:"score"`
	Host      bool `json:"host,omitempty"`  // the creator's rights went with the place
	Tried     bool `json:"tried,omitempty"` // has already answered the current question
}

// SavedSeat is a place at the table.
type SavedSeat struct {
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

// SavedQuestion is the question being played: which one it is and how far it has gone.
type SavedQuestion struct {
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

// SavedAuction is the bidding for a question.
type SavedAuction struct {
	Bids   map[int]int `json:"bids"`
	Order  []int       `json:"order,omitempty"`
	Leader int         `json:"leader"`
	Amount int         `json:"amount"`
	Turn   int         `json:"turn"`
	AllIn  bool        `json:"allIn,omitempty"`
}

// SavedSecret is a question being given to somebody else.
type SavedSecret struct {
	Candidates []int `json:"candidates"`
	Options    []int `json:"options,omitempty"`
	Recipient  int   `json:"recipient"`
}

// SavedFinal is the choice of a theme and the stakes of the final round.
type SavedFinal struct {
	Participants []int `json:"participants"`
	Removed      []int `json:"removed,omitempty"`
	Turn         int   `json:"turn"`
	Theme        int   `json:"theme"`
}

// SavedWritten says who gives a written answer.
type SavedWritten struct {
	Participants []int `json:"participants"`
	Final        bool  `json:"final,omitempty"`
}

// SavedRecord is what a player has done in this game, for the results.
type SavedRecord struct {
	Client string      `json:"client"`
	Score  int         `json:"score"`
	Rounds map[int]int `json:"rounds,omitempty"`
	Edits  int         `json:"edits,omitempty"`
	Right  int         `json:"right,omitempty"`
	Wrong  int         `json:"wrong,omitempty"`
	Best   *SavedTaken `json:"best,omitempty"`
	Gone   bool        `json:"gone,omitempty"`
}

// SavedTaken is the most expensive question a player answered right.
type SavedTaken struct {
	Theme string `json:"theme"`
	Price int    `json:"price"`
}

// SavedCountdown is the timer of the phase.
type SavedCountdown struct {
	Full  time.Duration `json:"full"`
	Added time.Duration `json:"added,omitempty"`
	Rest  time.Duration `json:"rest"`
	// Loading: it was the wait for media. Saves of versions without it do not
	// have the field, and their timers go on as what they are.
	Loading bool `json:"loading,omitempty"`
}
