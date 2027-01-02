// Сгенерировано из структур Go: `make contract`. Не править вручную.

export type Role =
  | 'showman'
  | 'player'
  | 'viewer';

export type Phase =
  | 'lobby'
  | 'roundIntro'
  | 'choose'
  | 'secretTransfer'
  | 'secretPrice'
  | 'auction'
  | 'question'
  | 'written'
  | 'writtenJudge'
  | 'answer'
  | 'finalRemove'
  | 'finalStake'
  | 'gameOver';

export type ActionType =
  | 'chat'
  | 'seat'
  | 'start'
  | 'restart'
  | 'pick'
  | 'transfer'
  | 'secretPrice'
  | 'bid'
  | 'openButtons'
  | 'buzz'
  | 'say'
  | 'judge'
  | 'skip'
  | 'next'
  | 'nextRound'
  | 'writeAnswer'
  | 'judgeWritten'
  | 'removeTheme'
  | 'stake'
  | 'setScore'
  | 'freeSeat'
  | 'pause'
  | 'resume'
  | 'addTime'
  | 'ready'
  | 'begin'
  | 'voteShowman';

export type BidKind =
  | 'pass'
  | 'allin'
  | 'raise';

export type TimerPreset =
  | 'fast'
  | 'normal'
  | 'slow'
  | 'custom';

export interface CreateReq {
  userName: string;
  roomName: string;
  password: string;
  packId: string;
  maxPlayers: number;
  role: Role;
  timers?: TimerSettings;
}

export interface JoinReq {
  userName: string;
  password: string;
  role: Role;
}

export interface JoinResp {
  roomId: string;
  token: string;
}

export interface RoomResp {
  room: RoomInfo;
  clientId?: string;
}

export interface HostResp {
  keyRequired: boolean;
  instance?: string;
}

export interface ErrorResp {
  error: string;
  code?: string;
}

export interface PackInfo {
  id: string;
  name: string;
  file: string;
  rounds: number;
  questions: number;
  uploaded: boolean;
  error?: string;
}

export interface TimerSettings {
  preset: TimerPreset;
  custom?: TimerValues;
  manualAnswer: boolean;
}

export interface TimerValues {
  button: number;
  answer: number;
  answerShow: number;
  written: number;
  finalStake: number;
  final: number;
}

export interface TimerOptions {
  presets: TimerPresetView[];
  min: TimerValues;
  max: TimerValues;
}

export interface TimerPresetView {
  preset: TimerPreset;
  values: TimerValues;
}

export interface Action {
  type: ActionType;
  role?: Role;
  seat?: number;
  theme?: number;
  question?: number;
  amount?: number;
  kind?: BidKind;
  text?: string;
  correct?: boolean;
  name?: string;
  online?: boolean;
  timer?: number;
  vote?: string;
}

export interface View {
  serverNow: number;
  room: RoomInfo;
  me: MeView;
  phase: Phase;
  hostId: string;
  showman: Person | null;
  seats: SeatView[];
  viewers: Person[];
  pack: PackView;
  round?: RoundView;
  chooser: number;
  question?: QuestionView;
  auction?: AuctionView;
  secret?: SecretView;
  written?: WrittenView;
  final?: FinalView;
  loading?: LoadingView;
  showmanVote?: ShowmanVoteView;
  results?: ResultView[];
  paused: boolean;
  deadline: number;
  deadlineDur: number;
  timeLeft: number;
  timerId: number;
  timerManual: boolean;
  canAddTime: boolean;
  feed: FeedEntry[];
}

export interface RoomInfo {
  id: string;
  name: string;
  hasPassword: boolean;
  packName: string;
  players: number;
  maxPlayers: number;
  hasShowman: boolean;
  phase: Phase;
  online: number;
}

export interface MeView {
  id: string;
  name: string;
  role: Role;
  seat: number;
  isHost: boolean;
  left?: LeftView;
}

export interface LeftView {
  role: Role;
  byShowman: boolean;
  score: number;
}

export interface Person {
  id: string;
  name: string;
  online: boolean;
  freesAt?: number;
}

export interface SeatView {
  index: number;
  empty: boolean;
  name?: string;
  score: number;
  online: boolean;
  freesAt?: number;
  isMe: boolean;
  tried: boolean;
  participant: boolean;
  stake?: number;
  stakeSet: boolean;
  answer?: string;
  answerSet: boolean;
  verdict: number;
}

export interface PackView {
  name: string;
  logo?: string;
  authors?: string[];
  rounds: string[];
}

export interface RoundView {
  index: number;
  name: string;
  final: boolean;
  themes: ThemeView[];
}

export interface ThemeView {
  name: string;
  removed?: boolean;
  questions: CellView[];
}

export interface CellView {
  price: number;
  played: boolean;
}

export interface Content {
  kind: string;
  text?: string;
  url?: string;
  placement?: string;
}

export interface QuestionView {
  theme: string;
  price: number;
  kind: string;
  kindLabel?: string;
  content: Content[];
  reading: boolean;
  buttonsOpen: boolean;
  answerer: number;
  fixed: number;
  noRisk: boolean;
  spoken?: string;
  right?: string[];
  wrong?: string[];
  comment?: string;
  answerContent?: Content[];
}

export interface LoadingView {
  needed: boolean;
  waiting: string[];
}

export interface ShowmanVoteView {
  id: string;
  votes: number;
  needed: number;
  canVote: boolean;
  voted: boolean;
}

export interface AuctionView {
  amount: number;
  leader: number;
  turn: number;
  allIn: boolean;
  bids: BidView[];
}

export interface BidView {
  seat: number;
  amount: number;
  pass: boolean;
}

export interface SecretView {
  candidates: number[];
  options?: number[];
  recipient: number;
}

export interface WrittenView {
  final: boolean;
  participants: number[];
}

export interface FinalView {
  participants: number[];
  turn: number;
  theme: number;
}

export interface ResultView {
  place: number;
  name: string;
  isMe: boolean;
  score: number;
  right: number;
  wrong: number;
  edits: number;
  bestRound?: BestRoundView;
  bestQuestion?: BestQuestionView;
}

export interface BestRoundView {
  name: string;
  points: number;
}

export interface BestQuestionView {
  theme: string;
  price: number;
}

export interface FeedEntry {
  kind: string;
  author?: string;
  text: string;
  time: number;
}
