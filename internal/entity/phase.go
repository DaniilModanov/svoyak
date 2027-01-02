package entity

// Phase — фаза игры, состояние автомата из flow.go.
type Phase string

// Фазы игры.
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
