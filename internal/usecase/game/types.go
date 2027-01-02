// Package game реализует правила «Своей игры»: комнаты, роли (ведущий,
// игроки, зрители), раунды с табло, особые вопросы из формата SIGame
// (кот в мешке, аукцион, без риска, для всех, для себя) и финальный раунд.
//
// Вся логика выполняется на сервере. Клиент получает персональное
// представление состояния (View) и отправляет действия (Action).
package game

import (
	"svoyak/internal/entity"
	"svoyak/internal/siq"
)

// Pack — загруженный пакет вопросов.
type Pack struct {
	ID      string
	Archive *siq.Archive
}

// Name — название пакета.
func (p *Pack) Name() string { return p.Archive.Package.Name }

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
	Type     ActionType  `json:"type"`
	Role     entity.Role `json:"role,omitempty"`
	Seat     int         `json:"seat,omitempty"`
	Theme    int         `json:"theme,omitempty"`
	Question int         `json:"question,omitempty"`
	Amount   int         `json:"amount,omitempty"`
	Kind     BidKind     `json:"kind,omitempty"`
	Text     string      `json:"text,omitempty"`
	Correct  bool        `json:"correct,omitempty"`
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

// ---- Представление для клиента ----

// View — состояние комнаты глазами одного участника.
type View struct {
	ServerNow int64         `json:"serverNow"`
	Room      RoomInfo      `json:"room"`
	Me        MeView        `json:"me"`
	Phase     entity.Phase  `json:"phase"`
	HostID    string        `json:"hostId"`
	Showman   *Person       `json:"showman"`
	Seats     []SeatView    `json:"seats"`
	Viewers   []Person      `json:"viewers"`
	Pack      PackView      `json:"pack"`
	Round     *RoundView    `json:"round,omitempty"`
	Chooser   int           `json:"chooser"`
	Question  *QuestionView `json:"question,omitempty"`
	Auction   *AuctionView  `json:"auction,omitempty"`
	Secret    *SecretView   `json:"secret,omitempty"`
	Written   *WrittenView  `json:"written,omitempty"`
	Final     *FinalView    `json:"final,omitempty"`
	Loading   *LoadingView  `json:"loading,omitempty"` // отсчёт ждёт, пока загрузятся медиа
	// ShowmanVote есть, пока ведущего нет в сети и его можно сменить голосованием.
	ShowmanVote *ShowmanVoteView `json:"showmanVote,omitempty"`
	Results     []ResultView     `json:"results,omitempty"` // только после конца игры
	Paused      bool             `json:"paused"`
	Deadline    int64            `json:"deadline"`    // unix ms, 0 — таймера нет или он стоит
	DeadlineDur int64            `json:"deadlineDur"` // полная длительность, ms
	TimeLeft    int64            `json:"timeLeft"`    // сколько осталось, ms, пока таймер стоит на паузе
	TimerID     int              `json:"timerId"`     // какой это таймер, для addTime
	TimerManual bool             `json:"timerManual"` // время показывается, но решает ведущий
	CanAddTime  bool             `json:"canAddTime"`
	Feed        []FeedEntry      `json:"feed"`
}

// RoomInfo — сведения о комнате для списка на главной.
type RoomInfo struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	HasPassword bool         `json:"hasPassword"`
	PackName    string       `json:"packName"`
	Players     int          `json:"players"`
	MaxPlayers  int          `json:"maxPlayers"`
	HasShowman  bool         `json:"hasShowman"`
	Phase       entity.Phase `json:"phase"`
	Online      int          `json:"online"`
}

// MeView — кто такой сам клиент.
type MeView struct {
	ID     string      `json:"id"`
	Name   string      `json:"name"`
	Role   entity.Role `json:"role"`
	Seat   int         `json:"seat"`
	IsHost bool        `json:"isHost"`
	// Left is set while the client is without the place they lost.
	Left *LeftView `json:"left,omitempty"`
}

// LeftView — какого места лишился клиент, пока его не было.
type LeftView struct {
	Role      entity.Role `json:"role"`
	ByShowman bool        `json:"byShowman"` // место освободил ведущий, а не таймаут
	Score     int         `json:"score"`     // вернётся, если снова сесть за стол
}

// Person — ведущий или зритель.
type Person struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Online  bool   `json:"online"`
	FreesAt int64  `json:"freesAt,omitempty"` // unix ms, когда освободится место отключившегося ведущего
}

// SeatView — место игрока.
type SeatView struct {
	Index       int     `json:"index"`
	Empty       bool    `json:"empty"`
	Name        string  `json:"name,omitempty"`
	Score       int     `json:"score"`
	Online      bool    `json:"online"`
	FreesAt     int64   `json:"freesAt,omitempty"` // unix ms, когда освободится место отключившегося
	IsMe        bool    `json:"isMe"`
	Tried       bool    `json:"tried"`
	Participant bool    `json:"participant"`
	Stake       *int    `json:"stake,omitempty"`
	StakeSet    bool    `json:"stakeSet"`
	Answer      *string `json:"answer,omitempty"`
	AnswerSet   bool    `json:"answerSet"`
	Verdict     int     `json:"verdict"` // 1 верно, -1 неверно, 0 не проверен
}

// PackView — сведения о пакете.
type PackView struct {
	Name    string   `json:"name"`
	Logo    string   `json:"logo,omitempty"`
	Authors []string `json:"authors,omitempty"`
	Rounds  []string `json:"rounds"`
}

// RoundView — табло текущего раунда.
type RoundView struct {
	Index  int         `json:"index"`
	Name   string      `json:"name"`
	Final  bool        `json:"final"`
	Themes []ThemeView `json:"themes"`
}

// ThemeView — строка табло.
type ThemeView struct {
	Name      string     `json:"name"`
	Removed   bool       `json:"removed,omitempty"`
	Questions []CellView `json:"questions"`
}

// CellView — клетка табло.
type CellView struct {
	Price  int  `json:"price"`
	Played bool `json:"played"`
}

// Content — часть вопроса или ответа: текст или медиа.
type Content struct {
	Kind      string `json:"kind"` // text | image | audio | video | html
	Text      string `json:"text,omitempty"`
	URL       string `json:"url,omitempty"` // у медиа пусто, если файла нет в пакете
	Placement string `json:"placement,omitempty"`
}

// QuestionView — разыгрываемый вопрос.
type QuestionView struct {
	Theme         string    `json:"theme"`
	Price         int       `json:"price"`
	Kind          string    `json:"kind"`
	KindLabel     string    `json:"kindLabel,omitempty"`
	Content       []Content `json:"content"`
	Reading       bool      `json:"reading"`
	ButtonsOpen   bool      `json:"buttonsOpen"`
	Answerer      int       `json:"answerer"`
	Fixed         int       `json:"fixed"`
	NoRisk        bool      `json:"noRisk"`
	Spoken        string    `json:"spoken,omitempty"`
	Right         []string  `json:"right,omitempty"`
	Wrong         []string  `json:"wrong,omitempty"`
	Comment       string    `json:"comment,omitempty"`
	AnswerContent []Content `json:"answerContent,omitempty"`
}

// LoadingView — ожидание картинок, звука и видео вопроса или ответа. Каким
// вопрос будет, до начала отсчёта видно только по медиа: текст придёт вместе с ним.
type LoadingView struct {
	Needed  bool     `json:"needed"`  // ждут и этого клиента: загрузив всё, он шлёт ready с timerId
	Waiting []string `json:"waiting"` // имена тех, у кого ещё не загрузилось
}

// ShowmanVoteView — голосование за смену ведущего. Считаются только игроки за столом, которые в сети.
type ShowmanVoteView struct {
	ID      string `json:"id"` // приложить к voteShowman
	Votes   int    `json:"votes"`
	Needed  int    `json:"needed"`  // сколько голосов нужно всего, 0 — голосовать некому
	CanVote bool   `json:"canVote"` // у этого клиента есть голос
	Voted   bool   `json:"voted"`   // и он уже отдан
}

// AuctionView — ход аукциона.
type AuctionView struct {
	Amount int       `json:"amount"`
	Leader int       `json:"leader"`
	Turn   int       `json:"turn"`
	AllIn  bool      `json:"allIn"`
	Bids   []BidView `json:"bids"`
}

// BidView — последняя ставка игрока в аукционе.
type BidView struct {
	Seat   int  `json:"seat"`
	Amount int  `json:"amount"`
	Pass   bool `json:"pass"`
}

// SecretView — передача «кота в мешке».
type SecretView struct {
	Candidates []int `json:"candidates"`
	Options    []int `json:"options,omitempty"`
	Recipient  int   `json:"recipient"`
}

// WrittenView — приём письменных ответов.
type WrittenView struct {
	Final        bool  `json:"final"`
	Participants []int `json:"participants"`
}

// FinalView — выбор темы и ставки в финале.
type FinalView struct {
	Participants []int `json:"participants"`
	Turn         int   `json:"turn"`
	Theme        int   `json:"theme"`
}

// ResultView — итог одного игрока. Счёт складывается из очков за раунды и правок ведущего.
type ResultView struct {
	Place        int               `json:"place"` // при равном счёте общее; 0 — к концу игры не был за столом
	Name         string            `json:"name"`
	IsMe         bool              `json:"isMe"`
	Score        int               `json:"score"`
	Right        int               `json:"right"`
	Wrong        int               `json:"wrong"`
	Edits        int               `json:"edits"` // сумма правок счёта ведущим, в другие числа не входит
	BestRound    *BestRoundView    `json:"bestRound,omitempty"`
	BestQuestion *BestQuestionView `json:"bestQuestion,omitempty"`
}

// BestRoundView — раунд, который принёс игроку больше всего очков.
type BestRoundView struct {
	Name   string `json:"name"`
	Points int    `json:"points"`
}

// BestQuestionView — самый дорогой вопрос, на который игрок ответил верно.
type BestQuestionView struct {
	Theme string `json:"theme"`
	Price int    `json:"price"` // сколько стоял ответ: цена, ставка в аукционе или в финале
}

// FeedEntry — запись в ленте комнаты.
type FeedEntry struct {
	Kind   string `json:"kind"` // system | chat
	Author string `json:"author,omitempty"`
	Text   string `json:"text"`
	Time   int64  `json:"time"`
}
