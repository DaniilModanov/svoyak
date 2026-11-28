// Package game реализует правила «Своей игры»: комнаты, роли (ведущий,
// игроки, зрители), раунды с табло, особые вопросы из формата SIGame
// (кот в мешке, аукцион, без риска, для всех, для себя) и финальный раунд.
//
// Вся логика выполняется на сервере. Клиент получает персональное
// представление состояния (View) и отправляет действия (Action).
package game

import (
	"time"

	"svoyak/siq"
)

// Config задаёт тайминги игры.
type Config struct {
	IntroTime      time.Duration // заставка раунда
	ButtonTime     time.Duration // окно для нажатия кнопки после чтения
	AnswerTime     time.Duration // время на устный ответ
	AnswerShowTime time.Duration // показ правильного ответа
	WrittenTime    time.Duration // письменный ответ на «вопрос для всех»
	FinalStakeTime time.Duration // ставки в финале
	FinalTime      time.Duration // письменный ответ в финале
	FalseStart     time.Duration // блокировка кнопки за фальстарт
}

func DefaultConfig() Config {
	return Config{
		IntroTime:      4 * time.Second,
		ButtonTime:     5 * time.Second,
		AnswerTime:     20 * time.Second,
		AnswerShowTime: 5 * time.Second,
		WrittenTime:    30 * time.Second,
		FinalStakeTime: 30 * time.Second,
		FinalTime:      45 * time.Second,
		FalseStart:     time.Second,
	}
}

// Pack — загруженный пакет вопросов.
type Pack struct {
	ID      string
	Archive *siq.Archive
}

func (p *Pack) Name() string { return p.Archive.Package.Name }

type Role string

const (
	RoleShowman Role = "showman"
	RolePlayer  Role = "player"
	RoleViewer  Role = "viewer"
)

type Phase string

const (
	PhaseLobby          Phase = "lobby"
	PhaseRoundIntro     Phase = "roundIntro"
	PhaseChoose         Phase = "choose"
	PhaseSecretTransfer Phase = "secretTransfer"
	PhaseSecretPrice    Phase = "secretPrice"
	PhaseAuction        Phase = "auction"
	PhaseQuestion       Phase = "question"
	PhaseWritten        Phase = "written"
	PhaseWrittenJudge   Phase = "writtenJudge"
	PhaseAnswer         Phase = "answer"
	PhaseFinalRemove    Phase = "finalRemove"
	PhaseFinalStake     Phase = "finalStake"
	PhaseGameOver       Phase = "gameOver"
)

// Action — команда клиента. Набор полей зависит от Type.
type Action struct {
	Type     string `json:"type"`
	Role     Role   `json:"role,omitempty"`
	Seat     int    `json:"seat,omitempty"`
	Theme    int    `json:"theme,omitempty"`
	Question int    `json:"question,omitempty"`
	Amount   int    `json:"amount,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Text     string `json:"text,omitempty"`
	Correct  bool   `json:"correct,omitempty"`
}

// ---- Представление для клиента ----

type View struct {
	ServerNow   int64         `json:"serverNow"`
	Room        RoomInfo      `json:"room"`
	Me          MeView        `json:"me"`
	Phase       Phase         `json:"phase"`
	HostID      string        `json:"hostId"`
	Showman     *Person       `json:"showman"`
	Seats       []SeatView    `json:"seats"`
	Viewers     []Person      `json:"viewers"`
	Pack        PackView      `json:"pack"`
	Round       *RoundView    `json:"round,omitempty"`
	Chooser     int           `json:"chooser"`
	Question    *QuestionView `json:"question,omitempty"`
	Auction     *AuctionView  `json:"auction,omitempty"`
	Secret      *SecretView   `json:"secret,omitempty"`
	Written     *WrittenView  `json:"written,omitempty"`
	Final       *FinalView    `json:"final,omitempty"`
	Deadline    int64         `json:"deadline"`    // unix ms, 0 — таймера нет
	DeadlineDur int64         `json:"deadlineDur"` // полная длительность, ms
	Feed        []FeedEntry   `json:"feed"`
}

type RoomInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	HasPassword bool   `json:"hasPassword"`
	PackName    string `json:"packName"`
	Players     int    `json:"players"`
	MaxPlayers  int    `json:"maxPlayers"`
	HasShowman  bool   `json:"hasShowman"`
	Phase       Phase  `json:"phase"`
	Online      int    `json:"online"`
}

type MeView struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Role   Role   `json:"role"`
	Seat   int    `json:"seat"`
	IsHost bool   `json:"isHost"`
}

type Person struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Online bool   `json:"online"`
}

type SeatView struct {
	Index       int     `json:"index"`
	Empty       bool    `json:"empty"`
	Name        string  `json:"name,omitempty"`
	Score       int     `json:"score"`
	Online      bool    `json:"online"`
	IsMe        bool    `json:"isMe"`
	Tried       bool    `json:"tried"`
	Participant bool    `json:"participant"`
	Stake       *int    `json:"stake,omitempty"`
	StakeSet    bool    `json:"stakeSet"`
	Answer      *string `json:"answer,omitempty"`
	AnswerSet   bool    `json:"answerSet"`
	Verdict     int     `json:"verdict"` // 1 верно, -1 неверно, 0 не проверен
}

type PackView struct {
	Name    string   `json:"name"`
	Logo    string   `json:"logo,omitempty"`
	Authors []string `json:"authors,omitempty"`
	Rounds  []string `json:"rounds"`
}

type RoundView struct {
	Index  int         `json:"index"`
	Name   string      `json:"name"`
	Final  bool        `json:"final"`
	Themes []ThemeView `json:"themes"`
}

type ThemeView struct {
	Name      string     `json:"name"`
	Removed   bool       `json:"removed,omitempty"`
	Questions []CellView `json:"questions"`
}

type CellView struct {
	Price  int  `json:"price"`
	Played bool `json:"played"`
}

type Content struct {
	Kind      string `json:"kind"` // text | image | audio | video | html
	Text      string `json:"text,omitempty"`
	URL       string `json:"url,omitempty"`
	Placement string `json:"placement,omitempty"`
}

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

type AuctionView struct {
	Amount int       `json:"amount"`
	Leader int       `json:"leader"`
	Turn   int       `json:"turn"`
	AllIn  bool      `json:"allIn"`
	Bids   []BidView `json:"bids"`
}

type BidView struct {
	Seat   int  `json:"seat"`
	Amount int  `json:"amount"`
	Pass   bool `json:"pass"`
}

type SecretView struct {
	Candidates []int `json:"candidates"`
	Options    []int `json:"options,omitempty"`
	Recipient  int   `json:"recipient"`
}

type WrittenView struct {
	Final        bool  `json:"final"`
	Participants []int `json:"participants"`
}

type FinalView struct {
	Participants []int `json:"participants"`
	Turn         int   `json:"turn"`
	Theme        int   `json:"theme"`
}

type FeedEntry struct {
	Kind   string `json:"kind"` // system | chat
	Author string `json:"author,omitempty"`
	Text   string `json:"text"`
	Time   int64  `json:"time"`
}
