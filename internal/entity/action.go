package entity

// ActionType — вид действия клиента.
type ActionType string

// Действия клиента.
const (
	ActionChat         ActionType = "chat"
	ActionSeat         ActionType = "seat"
	ActionStart        ActionType = "start"
	ActionRestart      ActionType = "restart"
	ActionPick         ActionType = "pick"
	ActionTransfer     ActionType = "transfer"
	ActionSecretPrice  ActionType = "secretPrice"
	ActionBid          ActionType = "bid"
	ActionOpenButtons  ActionType = "openButtons"
	ActionBuzz         ActionType = "buzz"
	ActionSay          ActionType = "say"
	ActionJudge        ActionType = "judge"
	ActionSkip         ActionType = "skip"
	ActionNext         ActionType = "next"
	ActionNextRound    ActionType = "nextRound"
	ActionWriteAnswer  ActionType = "writeAnswer"
	ActionJudgeWritten ActionType = "judgeWritten"
	ActionRemoveTheme  ActionType = "removeTheme"
	ActionStake        ActionType = "stake"
	ActionSetScore     ActionType = "setScore"
	ActionFreeSeat     ActionType = "freeSeat"
	ActionPause        ActionType = "pause"
	ActionResume       ActionType = "resume"
	ActionAddTime      ActionType = "addTime"
	ActionReady        ActionType = "ready"       // картинки, звук и видео загрузились
	ActionBegin        ActionType = "begin"       // начать, не дожидаясь загрузки у всех
	ActionVoteShowman  ActionType = "voteShowman" // сменить ведущего, которого нет в сети
)

// BidKind — вид ставки в аукционе.
type BidKind string

// Ставки в аукционе.
const (
	BidPass  BidKind = "pass"
	BidAllIn BidKind = "allin"
	BidRaise BidKind = "raise"
)

// Action — команда клиента. Набор полей зависит от Type.
type Action struct {
	Type     ActionType `json:"type"`
	Role     Role       `json:"role,omitempty"`
	Seat     int        `json:"seat,omitempty"`
	Theme    int        `json:"theme,omitempty"`
	Question int        `json:"question,omitempty"`
	Amount   int        `json:"amount,omitempty"`
	Kind     BidKind    `json:"kind,omitempty"`
	Text     string     `json:"text,omitempty"`
	Correct  bool       `json:"correct,omitempty"`
	// Name and Online are what the showman saw when freeing a seat. By the time
	// the action arrives, the player may be back or the seat may be someone else's.
	Name   string `json:"name,omitempty"`
	Online bool   `json:"online,omitempty"`
	// Timer is the timerId the showman saw when adding time, or the player when
	// sending an answer: one that was held up on the way is not for a later question.
	// The same goes for ready and begin, where it names the wait for media.
	Timer int `json:"timer,omitempty"`
	// Vote is the id of the vote the player saw: a late press is not for the next one.
	Vote string `json:"vote,omitempty"`
}
