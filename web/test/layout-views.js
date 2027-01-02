// Состояния игры для проверок вёрстки: что показать и кому.

const LONG_TEXT =
  'Первая строка вопроса: её должно быть видно сразу. ' + 'Дальше идёт длинный рассказ ведущего. '.repeat(20);
const LONG_ANSWER = 'Длинный правильный ответ, в котором перечислено всё, что игроки должны были назвать по порядку';
const COMMENT = 'Комментарий автора: засчитывать и близкие по смыслу ответы.';

const text = (value) => ({ kind: 'text', text: value });
const image = (size) => ({ kind: 'image', url: `/picture/${size}` });

/** Чем бывает наполнен вопрос. */
export const CONTENT = {
  tall: [image('600x1600')],
  wide: [image('1800x500')],
  huge: [image('3000x2000')],
  small: [image('120x80')],
  video: [{ kind: 'video', url: 'VIDEO' }],
  html: [{ kind: 'html', url: '/insert' }],
  text: [text(LONG_TEXT)],
  'text+picture': [text('Что изображено на этой картинке?'), image('900x1200')],
  'long text+picture': [text(LONG_TEXT), image('900x1200')],
};

const ME = {
  host: { id: 'h', name: 'Ведущий', role: 'showman', seat: -1, isHost: true },
  player: { id: 'p0', name: 'Аня', role: 'player', seat: 0, isHost: false },
  viewer: { id: 'v', name: 'Зритель', role: 'viewer', seat: -1, isHost: false },
};

const seats = () =>
  ['Аня', 'Борис', 'Виктория'].map((name, index) => ({
    index,
    name,
    empty: false,
    score: [1200, -12_500, 300][index],
    online: true,
    isMe: false,
    tried: false,
    participant: true,
    stakeSet: true,
    answerSet: true,
    verdict: 0,
  }));

/** Сколько угодно игроков с длинными именами и крупными счетами; второй не в сети. */
export const crowd = (count) =>
  Array.from({ length: count }, (_, index) => ({
    ...seats()[0],
    index,
    name: ['Константин Константинопольский', 'Аня', 'Оченьдлинноеимябезпробелов'][index % 3],
    score: [-1_234_500, 9_999_900, 0][index % 3],
    online: index !== 1,
    ...(index === 1 && { freesAt: new Date(2030, 0, 1, 21, 5).getTime() }),
  }));

function view(role, phase, question, changes = {}) {
  const isHost = role === 'host';
  return {
    serverNow: Date.now(),
    room: { id: 'r1', name: 'Своя игра' },
    me: ME[role],
    phase,
    hostId: 'h',
    showman: { id: 'h', name: 'Ведущий', online: true },
    seats: seats(),
    viewers: [{ id: 'v', name: 'Зритель', online: true }],
    pack: { name: 'Пакет', rounds: ['1'] },
    round: { index: 0, name: '1', final: false, themes: [] },
    chooser: 0,
    paused: false,
    deadline: Date.now() + 15_000,
    deadlineDur: 20_000,
    timeLeft: 0,
    timerId: 1,
    timerManual: false,
    canAddTime: true,
    feed: [],
    ...changes,
    question: {
      theme: 'Нейросетевой обзор игр',
      price: 400,
      kind: 'simple',
      content: [],
      reading: false,
      buttonsOpen: false,
      answerer: -1,
      fixed: -1,
      noRisk: false,
      ...(isHost && { right: ['Атомное сердце'], wrong: ['Биошок'], comment: COMMENT }),
      ...question,
    },
  };
}

const SPOKEN = 'Мне кажется, это атомное сердце, хотя могу и ошибаться';

/** Экраны, на которых есть окно вопроса. */
export const SCREENS = {
  question: (role, content) => view(role, 'question', { content, buttonsOpen: true }),
  answering: (role, content) => view(role, 'question', { content, answerer: 0 }),
  judging: (role, content) => view(role, 'question', { content, answerer: 0, spoken: SPOKEN }),
  answer: (role, content) => view(role, 'answer', { right: ['Pac-Man'], comment: '', answerContent: content }),
  'long answer': (role, content) =>
    view(role, 'answer', { right: [LONG_ANSWER], comment: COMMENT, answerContent: content }),
  'loading answer': (role, content) =>
    view(
      role,
      'answer',
      { right: ['Pac-Man'], comment: '', answerContent: content },
      { loading: { needed: true, waiting: ['Аня'] } },
    ),
  final: (role, content) =>
    view(role, 'written', { content, theme: 'Наука', price: 0 }, { written: { final: true, participants: [0, 1, 2] } }),
};

/** Имена в строке «Ждём»: самые длинные из возможных. */
const SLOW = Array.from({ length: 12 }, (_, index) => `Константин Константинопольский${index}`);

/** Файл ещё загружается или не загрузился: до начала отсчёта и после. */
export const LOADING_SCREENS = {
  'ожидание вопроса': (role, content) =>
    view(role, 'question', { content, reading: true }, { loading: { needed: false, waiting: SLOW } }),
  'ожидание письменного': (role, content) =>
    view(
      role,
      'written',
      { content },
      { loading: { needed: false, waiting: SLOW }, written: { final: false, participants: [0, 1, 2] } },
    ),
  вопрос: (role, content) => SCREENS.question(role, [text('Что на картинке?'), ...content]),
  судейство: (role, content) => SCREENS.judging(role, content),
};

/** Ведущего нет в сети: игроки голосуют за его смену, числа — самые длинные из возможных. */
export function voting(shown, vote = {}) {
  const canVote = shown.me.role === 'player';
  return {
    ...shown,
    showman: { ...shown.showman, online: false, freesAt: new Date(2030, 0, 1, 21, 5).getTime() },
    showmanVote: { id: 'v', votes: 10, needed: 12, canVote, voted: false, ...vote },
  };
}

/** Ведущий проверяет ответы финала: verdicts — что он уже решил. */
export function finalJudge(role, verdicts = []) {
  const shown = view(
    role,
    'writtenJudge',
    { theme: 'Наука', price: 0, right: [LONG_ANSWER] },
    { written: { final: true, participants: [0, 1, 2] } },
  );
  for (const seat of shown.seats) {
    Object.assign(seat, { stake: 100, answer: SPOKEN.repeat(3), verdict: verdicts[seat.index] ?? 0 });
  }
  return shown;
}

/** Названия тем: от самых коротких до таких, что в колонку не помещаются. */
const THEMES = [
  'Кино',
  'Нейросетевой обзор игр',
  'Достопримечательности Санкт-Петербурга и Ленинградской области',
  'Превысокомногорассмотрительствующий',
  'Наука',
  'Музыка восьмидесятых',
  'Что? Где? Когда?',
];

/**
 * Темы раунда. questions — сколько в каждой вопросов, finished — какие темы сыграны до конца.
 * Цены — до пяти цифр.
 */
export const themesOf = (count, { questions = [8], finished = [], price = 12_400 } = {}) =>
  Array.from({ length: count }, (_, theme) => ({
    name: THEMES[theme % THEMES.length],
    questions: Array.from({ length: questions[theme % questions.length] }, (__, index) => ({
      price: price * (index + 1),
      played: finished.includes(theme),
    })),
  }));

/** Табло раунда: по умолчанию выбирает Аня, то есть игрок из ME. */
export const board = (role, themes, changes = {}) => ({
  ...view(role, 'choose', {}, changes),
  question: undefined,
  round: { index: 0, name: 'Раунд 1', final: false, themes },
});

/** Финал: игроки по очереди убирают темы. */
export const finalThemes = (role, count, changes = {}) => ({
  ...board(
    role,
    themesOf(count, { questions: [1] }).map((theme, index) => ({ ...theme, removed: index === 1 })),
    changes,
  ),
  phase: 'finalRemove',
  final: { turn: 0, theme: -1 },
});
