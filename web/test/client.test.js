// Запускает настоящий app.js с заглушками браузера и смотрит, что уходит на сервер.

import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

const TOKEN = 'secret-token-of-anna';

/** Элемент страницы: ровно то, что трогает app.js. */
class FakeElement extends EventTarget {
  dataset = {};
  classList = { toggle() {} };
  innerHTML = '';
  textContent = '';
  value = '';
  children = [];
  style = { setProperty() {} };

  attributes = new Map();

  focus() {}

  setPointerCapture() {}

  select() {}

  getBoundingClientRect() {
    return { left: 0, right: 0, top: 0, bottom: 0, height: 0 };
  }

  hasAttribute(name) {
    return this.attributes.has(name);
  }

  removeAttribute(name) {
    this.attributes.delete(name);
  }

  append(child) {
    this.children = [...this.children, child];
  }

  closest() {}

  contains() {
    return false;
  }

  querySelector() {
    return undefined;
  }

  querySelectorAll() {
    return [];
  }

  remove() {}
}

class FakeForm extends FakeElement {
  closest() {
    return this;
  }
}

/** Кнопка внутри страницы: closest находит её по селектору вида [data-ui]. */
class FakeButton extends FakeElement {
  constructor(dataset) {
    super();
    this.dataset = dataset;
  }

  closest(selector) {
    if (selector === 'button[data-act="buzz"]') return this.dataset.act === 'buzz' ? this : undefined;
    return selector === (this.dataset.ui ? '[data-ui]' : 'button[data-act]') ? this : undefined;
  }
}

/** Проигрыватель: как в iOS, молчит, пока его не запустят или не загрузят внутри жеста. */
class FakePlayer extends FakeElement {
  static hasGesture = false;
  static HAVE_FUTURE_DATA = 3;
  static NETWORK_IDLE = 1;
  isAllowed = false;
  muted = false;
  paused = true;
  readyState = 0;
  networkState = 2;

  set src(url) {
    this.attributes.set('src', url);
  }

  get src() {
    return this.attributes.get('src');
  }

  load() {
    this.isAllowed ||= FakePlayer.hasGesture;
    this.paused = true;
  }

  async play() {
    this.isAllowed ||= FakePlayer.hasGesture;
    // Видео без звука Chrome играет и до жеста, аудио — нет.
    if (!this.isAllowed && !(this.muted && this instanceof FakeVideo))
      throw new DOMException('Нужен жест', 'NotAllowedError');
    this.paused = false;
  }

  pause() {
    this.paused = true;
  }
}

class FakeVideo extends FakePlayer {}

class FakeImage extends FakeElement {
  /** Сколько раз запрашивали картинку. */
  requests = 0;

  set src(url) {
    this.requests += 1;
    this.attributes.set('src', url);
  }

  get src() {
    return this.attributes.get('src');
  }
}

class FakeEventSource extends EventTarget {
  static OPEN = 1;
  static CLOSED = 2;
  static opened = [];
  readyState = 1;

  constructor(url) {
    super();
    this.url = url;
    FakeEventSource.opened.push(this);
  }

  close() {
    this.readyState = FakeEventSource.CLOSED;
  }
}

/** Кадры таймера, которые app.js попросил нарисовать. */
const frames = [];
const drawFrame = () => frames.pop()();

const elements = {
  '#app': new FakeElement(),
  '#toasts': new FakeElement(),
  '#chatInput': new FakeElement(),
  '#r-top': new FakeElement(),
  '#r-stage': new FakeElement(),
  '#r-players': new FakeElement(),
  '#r-actions': new FakeElement(),
  '#r-vote': new FakeElement(),
  '#r-panel': new FakeElement(),
  '#r-side': new FakeElement(),
  '#r-feed': new FakeElement(),
  '#r-me': new FakeElement(),
  '#r-host': new FakeElement(),
  '#r-link': new FakeElement(),
  '#r-pause': new FakeElement(),
  '#q-files': new FakeElement(),
  '#soundBtn': new FakeElement(),
};
/** Переменные CSS, заданные на <html>. */
const rootStyle = new Map();
/** Элементы, созданные через document.createElement. */
const created = {};
const storage = new Map();
/** Хранилище вкладки: в нём живёт ключ хозяина. */
const tabStorage = new Map();
const fakeStorage = (map) => ({
  getItem: (key) => map.get(key) ?? null,
  setItem: (key, value) => map.set(key, value),
  removeItem: (key) => map.delete(key),
});
const listeners = {};
const server = {
  /** @type {{ method: string, url: string, headers: Record<string, string>, body?: string }[]} */
  requests: [],
  /** Ответы: «метод путь» → [код, тело]. */
  answers: {},
};

Object.assign(globalThis, {
  Element: FakeElement,
  HTMLElement: FakeElement,
  HTMLInputElement: FakeElement,
  HTMLSelectElement: FakeElement,
  HTMLFormElement: FakeForm,
  HTMLButtonElement: FakeButton,
  HTMLVideoElement: FakeVideo,
  HTMLMediaElement: FakePlayer,
  HTMLFieldSetElement: FakeElement,
  scrollTo() {},
  innerWidth: 360,
  innerHeight: 640,
  ResizeObserver: class {
    observe() {}

    disconnect() {}
  },
  CSS: { escape: (text) => text },
  visualViewport: new EventTarget(),
  EventSource: FakeEventSource,
  document: {
    title: '',
    querySelector: (selector) => elements[selector],
    querySelectorAll: () => [],
    visibilityState: 'visible',
    documentElement: { clientHeight: 640, style: { setProperty: (name, value) => rootStyle.set(name, value) } },
    body: new FakeElement(),
    createElement(tag) {
      const Type = { audio: FakePlayer, video: FakeVideo, img: FakeImage }[tag] ?? FakeElement;
      created[tag] = new Type();
      return created[tag];
    },
    addEventListener(name, listener) {
      listeners[name] = listener;
    },
  },
  localStorage: fakeStorage(storage),
  sessionStorage: fakeStorage(tabStorage),
  location: { hash: '#/room/r1', href: 'http://192.168.0.5:8080/#/room/r1' },
  addEventListener(name, listener) {
    listeners[name] = listener;
  },
  requestAnimationFrame(callback) {
    frames.push(callback);
  },
  async fetch(url, { method, headers, body: sent }) {
    server.requests.push({ method, url, headers, body: sent });
    const [status, body] = server.answers[`${method} ${url}`] ?? [404, {}];
    return Response.json(body, { status });
  },
});

const settle = () => new Promise((resolve) => setTimeout(resolve, 5));

/** Открывает комнату r1 заново, как при загрузке страницы. */
async function openRoom() {
  listeners.hashchange();
  await settle();
}

function submitChat() {
  elements['#chatInput'].value = 'привет';
  const form = new FakeForm();
  form.dataset.form = 'chat';
  listeners.submit({ target: form, preventDefault() {} });
}

async function sendChat() {
  submitChat();
  await settle();
}

const MEMBER = { room: { id: 'r1', name: 'Игра' }, clientId: 'anna' };

await import('../static/app.js');
await settle();

beforeEach(() => {
  server.requests = [];
  FakeEventSource.opened = [];
  elements['#toasts'].children = [];
  storage.clear();
  storage.set('svoyak:room:r1', TOKEN);
  server.answers = { 'GET /api/rooms/r1': [200, MEMBER], 'POST /api/rooms/r1/action': [200, { ok: true }] };
});

test('токен идёт в заголовке и не попадает ни в один адрес', async () => {
  await openRoom();
  await sendChat();

  assert.deepEqual(
    server.requests.map((r) => [r.method, r.url, r.headers.Authorization]),
    [
      ['GET', '/api/rooms/r1', `Bearer ${TOKEN}`],
      ['POST', '/api/rooms/r1/action', `Bearer ${TOKEN}`],
    ],
  );
  assert.deepEqual(
    FakeEventSource.opened.map((s) => s.url),
    ['/api/rooms/r1/events?client=anna'],
  );
});

test('после закрытого потока вкладка возвращается за своего игрока', async () => {
  await openRoom();
  const [stream] = FakeEventSource.opened;
  stream.dispatchEvent(new Event('error')); // короткий обрыв: браузер переподключится сам
  await settle();
  assert.equal(server.requests.length, 1);

  storage.set('svoyak:room:r1', 'token-of-boris'); // в соседней вкладке вошёл другой игрок
  stream.readyState = FakeEventSource.CLOSED;
  stream.dispatchEvent(new Event('error'));
  await settle();
  assert.equal(server.requests.at(-1).headers.Authorization, `Bearer ${TOKEN}`);
  assert.equal(FakeEventSource.opened.length, 2);
});

test('ушедшая страница закрывает поток, а возвращённая кнопкой «Назад» подключается снова', async () => {
  await openRoom();
  const [stream] = FakeEventSource.opened;
  listeners.pageshow({ persisted: false }); // обычная загрузка: поток уже открыт
  listeners.pagehide();
  assert.equal(stream.readyState, FakeEventSource.CLOSED);

  storage.set('svoyak:room:r1', 'token-of-boris');
  elements['#app'].innerHTML = 'экран с введённым текстом';
  listeners.pageshow({ persisted: true });
  await settle();
  assert.equal(elements['#app'].innerHTML, 'экран с введённым текстом');
  assert.equal(server.requests.at(-1).headers.Authorization, `Bearer ${TOKEN}`);
  assert.equal(FakeEventSource.opened.length, 2);
});

test('страница пропавшей комнаты всегда объясняет, что случилось', async () => {
  server.answers = { 'GET /api/rooms/r1': [404, { error: 'Комната не найдена' }] };
  await openRoom();
  assert.match(elements['#app'].innerHTML, /<h2>Комната не найдена<\/h2>/);

  // Гость по ссылке, без токена.
  storage.clear();
  await openRoom();
  assert.match(elements['#app'].innerHTML, /<h2>Комната не найдена<\/h2>/);
});

/** Останавливает часы страницы; random — где внутри паузы окажется попытка. */
function stopClock(t, random = 1) {
  const realTimeout = setTimeout;
  t.mock.timers.enable({ apis: ['setTimeout'] });
  t.mock.method(Math, 'random', () => random);
  return async (ms = 0) => {
    t.mock.timers.tick(ms);
    await new Promise((resolve) => realTimeout(resolve, 5));
  };
}

const banner = () => elements['#r-link'].innerHTML;

function unplug(t) {
  t.mock.method(globalThis, 'fetch', async () => {
    server.requests.push({ method: 'GET' });
    throw new TypeError('Failed to fetch');
  });
}

test('об остановке сервера сказано сразу, а после запуска без комнаты — что её нет', async (t) => {
  await show(gameView({ phase: 'gameOver', results: [] }));
  const pass = stopClock(t);
  const [stream] = FakeEventSource.opened;
  const screen = elements['#app'].innerHTML;
  server.requests = [];

  stream.dispatchEvent(new Event('stop'));
  assert.equal(stream.readyState, FakeEventSource.CLOSED); // сам браузер больше не стучится
  assert.match(banner(), /Сервер остановлен/);
  assert.equal(elements['#app'].innerHTML, screen); // итоги ещё можно скопировать
  submitChat();
  await pass();
  assert.equal(server.requests.length, 0);
  assert.equal(elements['#toasts'].children.at(-1).textContent, 'Сервер остановлен');

  server.answers = {}; // туннель без сервера: 404 без объяснения — ещё не «комнаты нет»
  await pass(3000);
  assert.equal(server.requests.length, 1);
  assert.match(banner(), /Сервер остановлен/);

  server.answers = { 'GET /api/rooms/r1': [404, { error: 'Комната не найдена' }] };
  await pass(6000);
  assert.match(elements['#app'].innerHTML, /<h2>Комната не найдена<\/h2>[^]*Сервер перезапустили/);
  await pass(600_000);
  assert.equal(server.requests.length, 2);
});

test('пока сервера нет, страница пробует всё реже и не вместе с другими', async (t) => {
  await show(gameView());
  const [stream] = FakeEventSource.opened;
  const pass = stopClock(t, 0);
  unplug(t);
  server.requests = [];
  stream.dispatchEvent(new Event('stop'));

  const pauses = [];
  for (let attempt = 1, waited = 0; attempt <= 6; waited += 500) {
    await pass(500);
    if (server.requests.length < attempt) continue;
    pauses.push(waited + 500);
    waited = -500;
    attempt += 1;
  }
  assert.deepEqual(pauses, [1500, 3000, 6000, 12_000, 15_000, 15_000]); // половина от 3, 6, 12, 24, 30, 30 с
});

test('пропавшая связь видна, а вернувшаяся продолжает ту же игру', async (t) => {
  await show(gameView());
  const pass = stopClock(t);
  const [stream] = FakeEventSource.opened;
  stream.dispatchEvent(new Event('error')); // первый обрыв браузер чинит сам
  push(gameView());
  stream.dispatchEvent(new Event('error'));
  assert.equal(banner(), '');
  stream.dispatchEvent(new Event('error'));
  assert.match(banner(), /Нет связи с сервером/);
  assert.equal(stream.readyState, FakeEventSource.CLOSED);

  listeners.visibilitychange(); // проснувшийся телефон не пробует вне очереди
  assert.equal(FakeEventSource.opened.length, 1);
  elements['#app'].innerHTML = 'экран с введённым текстом';
  await pass(3000);
  assert.equal(FakeEventSource.opened.length, 2);
  assert.match(banner(), /Нет связи/); // пока не пришло состояние
  push(gameView());
  assert.equal(banner(), '');
  assert.equal(elements['#app'].innerHTML, 'экран с введённым текстом');
});

test('поток, которому сервер отказывает, не открывают по кругу без пауз', async (t) => {
  await show(gameView());
  const pass = stopClock(t);
  const refuse = async () => {
    const stream = FakeEventSource.opened.at(-1);
    stream.readyState = FakeEventSource.CLOSED;
    stream.dispatchEvent(new Event('error'));
    await pass();
  };
  await refuse();
  assert.equal(FakeEventSource.opened.length, 2); // один раз — сразу
  await refuse();
  assert.equal(FakeEventSource.opened.length, 2);
  await pass(6000);
  assert.equal(FakeEventSource.opened.length, 3);
});

test('без сервера комната по ссылке ждёт его, а уход со страницы отменяет ожидание', async (t) => {
  const { fetch } = globalThis;
  const pass = stopClock(t);
  unplug(t);
  storage.clear();
  listeners.hashchange();
  await pass();
  assert.match(elements['#app'].innerHTML, /<h2>Нет связи с сервером<\/h2>/);

  globalThis.fetch = fetch;
  server.answers['GET /api/rooms/r1'] = [200, { room: { ...MEMBER.room, players: 0, maxPlayers: 3 } }];
  await pass(3000);
  assert.match(elements['#app'].innerHTML, /Войти в комнату/);

  unplug(t);
  listeners.hashchange();
  await pass();
  server.requests = [];
  location.hash = '#/room/r2'; // ответ и новая попытка для r1 уже не нужны
  t.after(() => {
    location.hash = '#/room/r1';
  });
  globalThis.fetch = fetch;
  server.answers['GET /api/rooms/r2'] = [404, { error: 'Комната не найдена' }];
  listeners.hashchange();
  await pass(600_000);
  assert.deepEqual(
    server.requests.map((r) => r.url),
    ['/api/rooms/r2'],
  );
});

test('отказ 429 показан понятным текстом', async () => {
  await openRoom();
  for (const [body, want] of [
    [{ error: 'Слишком много попыток. Попробуйте через 9 с' }, 'Слишком много попыток. Попробуйте через 9 с'],
    [{}, 'Слишком много запросов. Попробуйте чуть позже'], // ответил не сервер, а туннель
  ]) {
    server.answers['POST /api/rooms/r1/action'] = [429, body];
    await sendChat();
    assert.equal(elements['#toasts'].children.at(-1).textContent, want);
  }
});

/** Состояние комнаты: идёт выбор вопроса, Аня не в сети, Боря за столом. */
const gameView = (changes = {}) => ({
  serverNow: Date.now(),
  room: { id: 'r1', name: 'Игра' },
  me: { id: 'host', name: 'Ведущий', role: 'showman', seat: -1, isHost: true },
  phase: 'choose',
  showman: { id: 'host', name: 'Ведущий', online: true },
  seats: [
    { index: 0, name: 'Аня', score: 300, online: false, freesAt: new Date(2030, 0, 1, 21, 5).getTime() },
    { index: 1, name: 'Боря', score: 0, online: true },
    { index: 2, empty: true, score: 0, online: false },
  ],
  viewers: [],
  pack: { name: 'Пакет', rounds: [] },
  round: { name: 'Первый', themes: [] },
  chooser: 0,
  feed: [],
  ...changes,
});

async function show(view) {
  await openRoom();
  push(view);
}

/** Аня играет: вопрос на табло, кнопки открыты или ещё нет. */
const questionView = (question = {}) =>
  gameView({
    phase: 'question',
    me: { id: 'a', name: 'Аня', role: 'player', seat: 0, isHost: false },
    question: {
      theme: 'Тема',
      price: 100,
      kind: 'simple',
      content: [],
      reading: false,
      buttonsOpen: true,
      answerer: -1,
      fixed: -1,
      ...question,
    },
  });

/** Подменяет свойства navigator на время теста: в Node он доступен только для чтения. */
function stubNavigator(context, properties) {
  for (const [name, value] of Object.entries(properties)) {
    Object.defineProperty(navigator, name, { configurable: true, value });
    context.after(() => delete navigator[name]);
  }
}

const pointerDown = (target, { button = 0, pointerId = 1, isPrimary = true, pointerType = 'touch' } = {}) =>
  listeners.pointerdown({ target, button, pointerId, isPrimary, pointerType });

/** Палец поднят или касание прервано: type — pointerup, pointercancel или lostpointercapture. */
const pointerEnd = (pointerId, type = 'pointerup') => listeners[type]({ target: elements['#app'], pointerId });

/** Click по элементу; возвращает событие, чтобы проверить, отменил ли его обработчик. */
function click(target, detail, pointerId) {
  const event = {
    target,
    detail,
    pointerId,
    defaultPrevented: false,
    preventDefault() {
      event.defaultPrevented = true;
    },
  };
  listeners.click(event);
  return event;
}

const sentActions = () => server.requests.filter((r) => r.method === 'POST').map((r) => JSON.parse(r.body).type);

/** Новое состояние в уже открытый поток. */
function push(view) {
  const message = new Event('message');
  message.data = JSON.stringify(view);
  FakeEventSource.opened.at(-1).dispatchEvent(message);
}

/** Место для файла в окне вопроса; поставленный в него элемент виден в replacement. */
function fakeSlot(t) {
  const slot = Object.assign(new FakeElement(), {
    dataset: { file: '0' },
    replaceWith(element) {
      slot.replacement = element;
    },
  });
  const stage = elements['#r-stage'];
  stage.querySelectorAll = (selector) => (selector === '[data-file]' ? [slot] : []);
  t.after(() => delete stage.querySelectorAll);
  return slot;
}

/** Что написано на переключателе звука. */
const soundText = () => elements['#soundBtn'].innerHTML.replace('&nbsp;', ' ');

/** Нажимает, как пользователь: на время нажатия браузер разрешает звук. По умолчанию — переключатель. */
async function clickSound(target = new FakeButton({ ui: 'sound' })) {
  FakePlayer.hasGesture = true;
  click(target, 1);
  FakePlayer.hasGesture = false;
  await settle();
}

// Первым из тех, где есть click: звук разрешает самый первый жест на странице.
test('один жест разрешает звук всем следующим вопросам', async (t) => {
  const slot = fakeSlot(t);
  const ask = async (url) => {
    await show(questionView({ content: [{ kind: 'video', url }] }));
    await settle();
    return slot.replacement;
  };

  const blocked = await ask('/one.mp4');
  assert.deepEqual([blocked.src, blocked.paused], ['/one.mp4', true]);

  assert.equal(soundText(), 'Звук ждёт нажатия');

  await clickSound();
  assert.equal(blocked.paused, false);
  assert.equal(soundText(), 'Звук включён');

  const next = await ask('/two.mp4');
  assert.deepEqual([next.src, next.paused], ['/two.mp4', false]);

  await show(gameView());
  assert.equal(next.hasAttribute('src'), false);
});

/**
 * Нажимает «Освободить место» и отвечает на вопрос браузера.
 * @param {string} seat
 * @param {boolean} isConfirmed
 */
async function clickFree(seat, isConfirmed) {
  server.requests = [];
  globalThis.confirm = () => isConfirmed;
  listeners.click({ target: new FakeButton({ ui: 'freeSeat', seat }), preventDefault() {} });
  await settle();
  return server.requests.map((r) => JSON.parse(r.body));
}

test('ведущий видит, кто не в сети, и освобождает место после подтверждения', async () => {
  await show(gameView());
  const html = elements['#r-players'].innerHTML;
  assert.match(html, /не в сети, место освободится в 21:05/);
  assert.equal(html.match(/не в сети/g).length, 1);
  assert.equal(html.match(/data-ui="freeSeat"/g).length, 2);

  assert.deepEqual(await clickFree('0', false), []);
  assert.deepEqual(await clickFree('0', true), [{ type: 'freeSeat', seat: 0, name: 'Аня', online: false }]);
  assert.deepEqual(await clickFree('1', true), [{ type: 'freeSeat', seat: 1, name: 'Боря', online: true }]);

  await show(gameView({ me: { id: 'b', name: 'Боря', role: 'player', seat: 1, isHost: false } }));
  assert.doesNotMatch(elements['#r-players'].innerHTML, /freeSeat/);
});

test('вернувшийся слишком поздно узнаёт о месте и счёте', async () => {
  const me = { id: 'a', name: 'Аня', role: 'viewer', seat: -1, isHost: false };
  await show(gameView({ me: { ...me, left: { role: 'player', byShowman: false, score: 300 } } }));
  const actions = elements['#r-actions'];
  assert.match(actions.innerHTML, /Вас долго не было, и ваше место освободилось\. Ваш счёт 300 сохранён/);
  assert.match(actions.innerHTML, /data-role="player" data-seat="2">Вернуться за стол/);

  await show(gameView({ me: { ...me, left: { role: 'player', byShowman: true, score: 0 } }, seats: [] }));
  assert.match(actions.innerHTML, /Ведущий освободил ваше место\.<[^]*Свободных мест сейчас нет/);

  await show(gameView({ me: { ...me, left: { role: 'showman', byShowman: false, score: 0 } } }));
  assert.match(actions.innerHTML, /место ведущего освободилось\. Теперь ведёт Ведущий\./);
  assert.doesNotMatch(actions.innerHTML, /Вернуться за стол/);
});

test('без ведущего игра предлагает его место любому', async () => {
  const me = { id: 'b', name: 'Боря', role: 'player', seat: 1, isHost: false };
  await show(gameView({ showman: undefined, me }));
  assert.match(elements['#r-actions'].innerHTML, /data-role="showman">Стать ведущим/);
  await show(gameView({ showman: undefined, me, phase: 'gameOver' }));
  assert.doesNotMatch(elements['#r-actions'].innerHTML, /Стать ведущим/);
});

test('пока ведущего нет, игроки голосуют за его смену, а зрители видят счёт', async () => {
  const showman = { id: 'host', name: 'Ведущий', online: false };
  const player = { id: 'b', name: 'Боря', role: 'player', seat: 1, isHost: false };
  const voting = (vote, changes) =>
    gameView({
      showman,
      me: player,
      showmanVote: { id: 'v1', votes: 1, needed: 2, canVote: true, ...vote },
      ...changes,
    });
  const area = elements['#r-vote'];

  await show(voting({}, { paused: true }));
  assert.match(area.innerHTML, /data-act="voteShowman" data-vote="v1" >Сменить ведущего \(1 из 2\)</);
  server.requests = [];
  click(new FakeButton({ act: 'voteShowman', vote: 'v1' }), 1);
  await settle();
  assert.deepEqual(JSON.parse(server.requests[0].body), { type: 'voteShowman', vote: 'v1' });

  push(voting({ voted: true }));
  assert.match(area.innerHTML, /disabled>Вы за смену ведущего \(1 из 2\)</);
  push(voting({ canVote: false }, { me: { ...player, role: 'viewer', seat: -1 } }));
  assert.match(area.innerHTML, /Игроки голосуют за смену ведущего: 1 из 2/);
  assert.doesNotMatch(area.innerHTML, /<button/);
  push(voting({ votes: 0, needed: 0, canVote: false }));
  assert.equal(area.innerHTML, '');
  push(gameView({ me: player }));
  assert.equal(area.innerHTML, '');
});

test('касание жмёт кнопку сразу и один раз, а клавиатура — по click', async () => {
  await show(questionView());
  const button = new FakeButton({ act: 'buzz' });

  pointerDown(button);
  assert.deepEqual(sentActions(), ['buzz']); // палец ещё на экране
  click(button, 1);
  assert.deepEqual(sentActions(), ['buzz']);

  // Под пальцем уже форма ответа: отпускание не должно её отправить.
  pointerDown(button);
  assert.equal(click(new FakeElement(), 1).defaultPrevented, true);
  assert.deepEqual(sentActions(), ['buzz', 'buzz']);

  // Enter и программа чтения с экрана присылают только click с detail 0.
  pointerDown(button); // за этим касанием click не пришёл
  click(button, 0);
  assert.equal(sentActions().length, 4);

  pointerDown(button, { button: 2 }); // правая кнопка мыши
  pointerDown(Object.assign(new FakeButton({ act: 'buzz' }), { disabled: true }));
  pointerDown(new FakeElement()); // прокрутка, начатая мимо кнопки
  assert.equal(sentActions().length, 4);
  await settle();
});

test('второй палец на кнопке не жмёт её ещё раз', async () => {
  await show(questionView());
  const button = new FakeButton({ act: 'buzz' });
  pointerDown(button, { pointerId: 5 });
  pointerDown(button, { pointerId: 6, isPrimary: false });
  click(button, 1, 5);
  assert.deepEqual(sentActions(), ['buzz']);
  await settle();
});

test('второй палец в стороне не пропускает click первого в форму ответа', async () => {
  await show(questionView());
  const button = new FakeButton({ act: 'buzz' });
  // Safari до недавних версий не сообщает в click, чьё это касание.
  for (const pointerId of [5, undefined]) {
    pointerDown(button, { pointerId: 5 });
    pointerDown(new FakeElement(), { pointerId: 6, isPrimary: false });
    assert.equal(click(new FakeElement(), 1, pointerId).defaultPrevented, true);
  }

  // Click другого указателя (мыши рядом с сенсорным экраном) — не от этого касания.
  pointerDown(button, { pointerId: 5 });
  assert.equal(click(new FakeElement(), 1, 7).defaultPrevented, false);
  assert.equal(click(new FakeElement(), 1, 5).defaultPrevented, true);
  await settle();
});

test('палец, лежащий на экране, не мешает нажать другим', async () => {
  await show(questionView());
  const button = new FakeButton({ act: 'buzz' });
  pointerDown(new FakeElement(), { pointerId: 5 });
  pointerDown(button, { pointerId: 6, isPrimary: false });
  assert.deepEqual(sentActions(), ['buzz']);

  // Пока кнопку держат, третий палец не жмёт, и его click тоже не попадёт в форму ответа.
  pointerDown(button, { pointerId: 7, isPrimary: false });
  assert.deepEqual(sentActions(), ['buzz']);
  pointerEnd(6);
  pointerEnd(7);
  for (const pointerId of [6, 7]) {
    assert.equal(click(new FakeElement(), 1, pointerId).defaultPrevented, true);
  }

  // Фальстарт позади: первый палец всё ещё лежит, новое нажатие проходит.
  pointerDown(button, { pointerId: 8, isPrimary: false });
  assert.deepEqual(sentActions(), ['buzz', 'buzz']);
  pointerEnd(8);
  await settle();
});

test('прерванное или потерянное касание не оставляет кнопку нажатой', async () => {
  await show(questionView());
  const button = new FakeButton({ act: 'buzz' });
  pointerDown(new FakeElement(), { pointerId: 5 });
  let pointerId = 6;
  for (const type of ['pointercancel', 'lostpointercapture']) {
    pointerDown(button, { pointerId, isPrimary: false });
    pointerEnd(pointerId, type);
    pointerId++;
  }
  assert.equal(sentActions().length, 2);

  // Об отпускании не сообщил никто: новое основное касание значит, что старых пальцев на экране нет.
  pointerDown(button, { pointerId: 8, isPrimary: false });
  pointerDown(button, { pointerId: 9 });
  assert.equal(sentActions().length, 4);

  // Потерянное касание не мешает и мыши.
  pointerDown(button, { pointerId: 1, pointerType: 'mouse' });
  assert.equal(sentActions().length, 5);
  pointerEnd(1);
  pointerEnd(9, 'pointercancel');
  await settle();
});

test('быстрый второй щелчок мыши отправлен один раз: его не путают с первым', async (t) => {
  await show(questionView());
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const button = new FakeButton({ act: 'buzz' });
  const mouse = { pointerId: 1, pointerType: 'mouse' };
  pointerDown(button, mouse);
  pointerEnd(1);
  click(button, 1, 1);
  t.mock.timers.tick(400);
  pointerDown(button, mouse);
  t.mock.timers.tick(400); // срок первого щелчка вышел, второй ещё держат
  pointerEnd(1);
  click(button, 2, 1);
  assert.deepEqual(sentActions(), ['buzz', 'buzz']);

  // Click без pointerId глушат, только пока он может относиться к нажатию.
  t.mock.timers.tick(1000);
  click(button, 1);
  assert.equal(sentActions().length, 3);
});

/** Ведущий выбирает вопрос, а запросы ждут: исход каждого решает тест. */
async function startPicking(t) {
  await show(gameView({ timerId: 7 }));
  const pass = stopClock(t);
  const calls = [];
  t.mock.method(
    globalThis,
    'fetch',
    (url, { body }) =>
      new Promise((resolve, reject) => {
        calls.push({ body: JSON.parse(body), resolve, reject });
      }),
  );
  const finish = async (index, outcome) => {
    if (outcome === 'lost') calls[index].reject(new TypeError('Failed to fetch'));
    else if (outcome === 'taken') calls[index].resolve(Response.json({ ok: true }));
    else calls[index].resolve(Response.json({ error: 'Сейчас это действие недоступно' }, { status: 409 }));
    await pass();
  };
  return { calls, pass, finish };
}
const pick = (question = 0) => click(new FakeButton({ act: 'pick', theme: '0', question: String(question) }), 1);
const toastTexts = () => elements['#toasts'].children.map((toast) => toast.textContent);
const openQuestion = () => push(gameView({ phase: 'question', timerId: 8, question: questionView().question }));

test('повторный щелчок по цене не отправляют, пока вопрос выбирается и открывается', async (t) => {
  const { calls, finish } = await startPicking(t);
  pick(1);
  pick(1);
  push(gameView({ timerId: 7, feed: [] })); // чужое событие: ход ещё тот же
  pick(2);
  await finish(0, 'taken');
  pick(1); // сервер принял, а вопрос на экране ещё не открыт
  openQuestion();
  assert.deepEqual(
    calls.map(({ body }) => body),
    [{ type: 'pick', theme: 0, question: 1 }],
  );
  assert.deepEqual(toastTexts(), []);

  push(gameView({ timerId: 9 })); // следующий выбор — сразу
  pick(3);
  assert.equal(calls.length, 2);
});

test('после отказа, обрыва и зависшего запроса цену можно выбрать снова', async (t) => {
  const { calls, pass, finish } = await startPicking(t);
  pick();
  await finish(0, 'refused');
  pick();
  await finish(1, 'lost');
  assert.deepEqual(toastTexts(), ['Сейчас это действие недоступно', 'Нет связи с сервером']);
  pick();
  await pass(3999);
  pick();
  assert.equal(calls.length, 3);
  await pass(1);
  pick();
  assert.equal(calls.length, 4);
  // Первый из двух всё-таки дошёл: отказ второму — не ошибка.
  await finish(2, 'taken');
  openQuestion();
  await finish(3, 'refused');
  assert.equal(toastTexts().length, 2);
});

test('принятый выбор, после которого вопрос так и не пришёл, не запирает табло', async (t) => {
  const { calls, pass, finish } = await startPicking(t);
  pick();
  await finish(0, 'taken');
  await pass(4000);
  pick();
  assert.equal(calls.length, 2);
});

test('пока вопрос выбирается, ошибки других действий видны', async (t) => {
  const { calls, finish } = await startPicking(t);
  pick();
  click(new FakeButton({ act: 'nextRound' }), 1);
  assert.equal(calls.length, 2);
  await finish(1, 'refused');
  assert.deepEqual(toastTexts(), ['Сейчас это действие недоступно']);
});

test('вибрация различает фальстарт и успех, чужой ответ её не вызывает', async (t) => {
  const patterns = [];
  stubNavigator(t, { vibrate: (pattern) => void patterns.push(pattern) });
  const button = new FakeButton({ act: 'buzz' });

  await show(questionView({ buttonsOpen: false }));
  server.answers['POST /api/rooms/r1/action'] = [409, { error: 'Фальстарт!' }];
  pointerDown(button);
  await settle();
  assert.deepEqual(patterns, [[60, 60, 60]]);

  server.answers['POST /api/rooms/r1/action'] = [200, { ok: true }];
  push(questionView());
  pointerDown(button);
  push(questionView({ buttonsOpen: false, answerer: 0 }));
  push(questionView({ buttonsOpen: false, answerer: 0, spoken: 'Кот' }));
  await settle();
  assert.deepEqual(patterns, [[60, 60, 60], 120]);

  push(questionView());
  pointerDown(button);
  push(questionView({ buttonsOpen: false, answerer: 1 })); // Боря успел раньше
  push(questionView({ buttonsOpen: false, answerer: 0 }));
  await settle();
  assert.equal(patterns.length, 2);
});

test('экран не гаснет во время игры, а блокировку берут снова после сна', async (t) => {
  const locks = [];
  const request = async () => {
    const lock = {
      released: false,
      async release() {
        lock.released = true;
      },
    };
    locks.push(lock);
    return lock;
  };
  stubNavigator(t, { wakeLock: { request } });
  t.after(() => {
    document.visibilityState = 'visible';
  });

  await show(gameView());
  await settle();
  assert.equal(locks.length, 1);

  document.visibilityState = 'hidden';
  listeners.visibilitychange();
  locks[0].released = true; // скрытую страницу браузер лишает блокировки сам
  document.visibilityState = 'visible';
  listeners.visibilitychange();
  await settle();
  assert.equal(locks.length, 2);

  await show(gameView({ phase: 'gameOver' }));
  await settle();
  assert.ok(locks.every((lock) => lock.released));
});

test('без Wake Lock, вибрации и с отказом браузера игра идёт', async (t) => {
  await show(questionView());
  pointerDown(new FakeButton({ act: 'buzz' }));
  await settle();
  assert.deepEqual(sentActions(), ['buzz']);

  stubNavigator(t, { wakeLock: { request: () => Promise.reject(new Error('режим энергосбережения')) } });
  await show(questionView());
  await settle();
  assert.equal(elements['#toasts'].children.length, 0);
});

test('перерисовка хранит правку игрока, даже пустую, а нетронутое поле обновляет', async (t) => {
  const actions = elements['#r-actions'];
  t.after(() => {
    delete actions.querySelectorAll;
    delete actions.querySelector;
  });
  const redraw = async (before) => {
    await show(questionView());
    const after = Object.assign(new FakeElement(), { id: 'bidAmount', value: '500', defaultValue: '500' });
    actions.querySelectorAll = () => [Object.assign(new FakeElement(), { id: 'bidAmount', ...before })];
    actions.querySelector = (selector) => (selector === '#bidAmount' ? after : undefined);
    push(questionView({ buttonsOpen: false }));
    return after.value;
  };
  assert.equal(await redraw({ value: '', defaultValue: '400' }), '');
  assert.equal(await redraw({ value: '900', defaultValue: '400' }), '900');
  assert.equal(await redraw({ value: '400', defaultValue: '400' }), '500');
});

test('отказ отпустить экран не всплывает ошибкой', async (t) => {
  const rejected = [];
  const note = (error) => void rejected.push(error);
  process.on('unhandledRejection', note);
  t.after(() => process.off('unhandledRejection', note));
  let releases = 0;
  const lock = {
    released: false,
    release() {
      releases++;
      return Promise.reject(new Error('уже отпущено'));
    },
  };
  stubNavigator(t, { wakeLock: { request: async () => lock } });
  await show(gameView());
  await settle();
  push(gameView({ phase: 'gameOver' }));
  await settle();
  assert.equal(releases, 1);
  assert.deepEqual(rejected, []);
});

/** Видимая область стала такой; возвращает, насколько поднят «пульт». */
function lift(viewport) {
  Object.assign(visualViewport, { scale: 1, offsetTop: 0, ...viewport });
  visualViewport.dispatchEvent(new Event('resize'));
  return rootStyle.get('--keyboard');
}

test('«пульт» поднимается над клавиатурой, если она не сжимает страницу', (t) => {
  t.after(() => {
    delete document.activeElement;
  });
  assert.equal(lift({ height: 300 }), '0px'); // ничего не вводят
  document.activeElement = new FakeElement();
  assert.equal(lift({ height: 300 }), '340px');
  assert.equal(lift({ height: 300, offsetTop: 340 }), '0px'); // браузер сам сдвинул экран
  assert.equal(lift({ height: 320, scale: 2 }), '0px'); // это масштаб, а не клавиатура
  assert.equal(lift({ height: 640 }), '0px');
});

test('после долгого сна поток открывается заново, а короткое отсутствие его не трогает', async (t) => {
  await show(gameView());
  const now = Date.now();
  let shift = 0;
  t.mock.method(Date, 'now', () => now + shift);
  t.after(() => {
    document.visibilityState = 'visible';
  });
  const sleep = (time) => {
    document.visibilityState = 'hidden';
    listeners.visibilitychange();
    shift += time;
    document.visibilityState = 'visible';
    listeners.visibilitychange();
  };

  sleep(3000);
  assert.equal(FakeEventSource.opened.length, 1);
  elements['#app'].innerHTML = 'экран с введённым текстом';
  sleep(60_000);
  assert.equal(FakeEventSource.opened.length, 2);
  assert.equal(FakeEventSource.opened[0].readyState, FakeEventSource.CLOSED);
  assert.equal(elements['#app'].innerHTML, 'экран с введённым текстом');
});

async function clickInvite() {
  const button = new FakeButton({ ui: 'invite' });
  pointerDown(button);
  click(button, 1);
  await settle();
}

test('«Пригласить» копирует ссылку и без Clipboard API, а если нельзя — показывает её', async (t) => {
  await openRoom();
  const shown = [];
  globalThis.prompt = (_, url) => void shown.push(url);

  document.execCommand = () => true;
  await clickInvite();
  assert.equal(created.textarea.value, location.href);
  assert.match(elements['#toasts'].children.at(-1).textContent, /скопирована/);
  assert.deepEqual(shown, []);

  document.execCommand = () => false;
  await clickInvite();
  assert.deepEqual(shown, [location.href]);

  const copied = [];
  stubNavigator(t, { clipboard: { writeText: async (text) => void copied.push(text) } });
  await clickInvite();
  assert.deepEqual(copied, [location.href]);
});

test('«Пригласить» предупреждает, что ссылка с localhost у друзей не откроется', async (t) => {
  await openRoom();
  document.execCommand = () => true;
  const lastToasts = () => elements['#toasts'].children.slice(-2).map((toast) => toast.textContent);
  const { href } = location;
  t.after(() => Object.assign(location, { href }));

  for (const host of ['localhost:8080', '127.0.0.1:8080', '[::1]:8080']) {
    Object.assign(location, { href: `http://${host}/#/room/r1` });
    await clickInvite();
    assert.match(lastToasts()[0], /только на вашем компьютере/, host);
    assert.match(lastToasts()[1], /скопирована/, host);
  }
  const before = elements['#toasts'].children.length;
  for (const origin of ['http://192.168.0.5:8080', 'https://mac.example.ts.net']) {
    Object.assign(location, { href: `${origin}/#/room/r1` });
    await clickInvite();
  }
  const shown = elements['#toasts'].children.slice(before).map((toast) => toast.textContent);
  assert.deepEqual(shown, ['Ссылка на комнату скопирована', 'Ссылка на комнату скопирована']);
});

test('на телефоне игрок видит свой счёт над кнопкой, зритель — нет', async () => {
  await show(questionView());
  assert.match(elements['#r-me'].innerHTML, /Ваш счёт: <b>300<\/b>/);
  await show(gameView());
  assert.equal(elements['#r-me'].innerHTML, '');
});

/** Игра на паузе: таймер стоит на 12 секундах. */
const paused = (view, changes = {}) => ({
  ...view,
  paused: true,
  deadline: 0,
  deadlineDur: 20_000,
  timeLeft: 12_000,
  timerId: 7,
  canAddTime: true,
  ...changes,
});

const sentBodies = () => server.requests.filter((r) => r.method === 'POST').map((r) => JSON.parse(r.body));

test('на паузе знак видят все, кнопки игры выключены, а поля ввода остаются', async () => {
  const question = { answerer: 0, buttonsOpen: false };
  await show(questionView(question));
  assert.equal(elements['#r-pause'].innerHTML, '');
  push(paused(questionView(question)));
  assert.match(elements['#r-pause'].innerHTML, /Пауза/);
  const { innerHTML } = elements['#r-actions'];
  assert.match(innerHTML, /<button disabled class="btn primary" type="submit">Отправить/);
  assert.doesNotMatch(innerHTML, /<input[^>]*disabled/);

  push(paused(questionView()));
  assert.match(elements['#r-actions'].innerHTML, /<button disabled class="buzz "[^>]*>Пауза</);
  pointerDown(new FakeButton({ act: 'buzz' })); // кнопку ещё не перерисовали
  pointerEnd(1, 'pointercancel');
  assert.deepEqual(sentActions(), []);

  push(paused(gameView()));
  assert.doesNotMatch(elements['#r-stage'].innerHTML, /<button class="cell"/);
});

test('пауза и «+10 секунд» есть только у ведущего и только во время игры', async () => {
  const host = elements['#r-host'];
  await show(gameView());
  assert.match(host.innerHTML, /data-act="pause">Пауза/);
  assert.match(host.innerHTML, /disabled>\+10 секунд/); // таймера нет
  push(paused(gameView()));
  assert.match(host.innerHTML, /data-act="resume">Продолжить/);
  assert.match(host.innerHTML, /data-act="addTime" data-timer="7" >\+10 секунд/);
  push(gameView({ phase: 'gameOver' }));
  assert.equal(host.innerHTML, '');
  push(paused(questionView()));
  assert.equal(host.innerHTML, '');
});

test('двойной щелчок по «Пауза» не продолжает игру, а «+10 секунд» называет таймер', async (t) => {
  let now = Date.now();
  t.mock.method(Date, 'now', () => now);
  await show(gameView({ paused: false }));
  const pause = new FakeButton({ act: 'pause' });
  const resume = new FakeButton({ act: 'resume' });
  click(pause, 1);
  now += 100;
  push(paused(gameView()));
  click(resume, 2);
  assert.deepEqual(sentActions(), ['pause']);
  now += 1000;
  click(new FakeButton({ act: 'addTime', timer: '7' }), 1);
  click(resume, 1);
  assert.deepEqual(sentBodies(), [{ type: 'pause' }, { type: 'addTime', timer: 7 }, { type: 'resume' }]);
  await settle();
});

test('на паузе таймер стоит, а после неё идёт с того же места', async (t) => {
  const seconds = Object.assign(new FakeElement(), {});
  const bar = Object.assign(new FakeElement(), { style: {} });
  elements['#r-left'] = seconds;
  const { querySelectorAll } = document;
  document.querySelectorAll = () => [bar];
  t.after(() => {
    delete elements['#r-left'];
    document.querySelectorAll = querySelectorAll;
  });
  const now = Date.now();
  let shift = 0;
  t.mock.method(Date, 'now', () => now + shift);
  await show(paused(gameView()));
  shift = 60_000;
  drawFrame();
  assert.deepEqual([seconds.textContent, bar.style.width], ['Пауза · 12 с', '60%']);

  push({ ...gameView({ serverNow: now + shift }), deadline: now + shift + 12_000, deadlineDur: 20_000 });
  shift += 2000;
  drawFrame();
  assert.deepEqual([seconds.textContent, bar.style.width], ['10 с', '50%']);

  push(paused(gameView(), { deadlineDur: 0, timeLeft: 0 })); // в этой фазе таймера нет
  drawFrame();
  assert.deepEqual([seconds.textContent, bar.style.width], ['Пауза', '0']);
});

test('медиа вопроса стоит вместе с игрой и продолжается само', async (t) => {
  const stage = elements['#r-stage'];
  t.after(() => {
    delete stage.querySelectorAll;
  });
  const playing = Object.assign(new FakePlayer(), { isAllowed: true, paused: false });
  const stopped = Object.assign(new FakePlayer(), { isAllowed: true }); // остановил сам игрок
  await show(questionView());
  stage.querySelectorAll = (selector) => (selector === 'audio, video' ? [playing, stopped] : []);
  push(paused(questionView()));
  assert.equal(playing.paused, true);

  playing.paused = false; // нажали кнопку самого проигрывателя
  listeners.play({ target: playing });
  assert.equal(playing.paused, true);

  push(questionView());
  await settle();
  assert.deepEqual([playing.paused, stopped.paused], [false, true]);
});

test('медиа, появившееся на паузе, ждёт продолжения игры', async (t) => {
  const slot = fakeSlot(t);
  const view = questionView({ content: [{ kind: 'audio', url: '/three.mp3' }] });
  await show(paused(view));
  await settle();
  const player = slot.replacement;
  assert.deepEqual([player.src, player.paused], ['/three.mp3', true]);
  player.isAllowed = true;
  push({ ...view, paused: false });
  await settle();
  assert.equal(player.paused, false);
});

/** Вопрос, который ещё загружается. */
const loadingView = (content, { needed = true, waiting = ['Аня', 'Боря'], ...changes } = {}) => ({
  ...questionView({ content, reading: true, buttonsOpen: false }),
  timerId: 7,
  loading: { needed, waiting },
  ...changes,
});
const PICTURE = { kind: 'image', url: '/cat.png' };
const note = () => elements['#q-files'].innerHTML;
const readyReports = () =>
  server.requests
    .filter(({ method }) => method === 'POST')
    .map(({ body }) => JSON.parse(body))
    .filter(({ type }) => type === 'ready');

test('о готовности сообщают один раз, когда загрузились все файлы', async () => {
  await show(loadingView([PICTURE, { kind: 'audio', url: '/cat.mp3' }]));
  assert.match(note(), /Загружаем вопрос[^]*Ждём: Аня, Боря/);
  assert.doesNotMatch(elements['#r-stage'].innerHTML, /cat/); // раньше других картинку не видно
  assert.match(elements['#r-actions'].innerHTML, /disabled>Загружаем вопрос…/);
  listeners.keydown({ code: 'Space', target: new FakeElement(), preventDefault() {} });

  created.img.dispatchEvent(new Event('load'));
  await settle();
  assert.deepEqual(sentActions(), []); // звук ещё не готов, а нажатие не считается
  created.audio.dispatchEvent(new Event('suspend')); // опоздало от прежнего файла
  await settle();
  assert.deepEqual(sentActions(), []);

  created.audio.readyState = 3;
  created.audio.dispatchEvent(new Event('canplay'));
  created.audio.dispatchEvent(new Event('suspend'));
  await settle();
  assert.deepEqual(readyReports(), [{ type: 'ready', timer: 7 }]);
  assert.equal(created.audio.paused, true); // звук начнётся вместе с отсчётом
  created.audio.readyState = 0;
});

test('браузер, который без жеста звук не грузит, никого не задерживает', async () => {
  await show(loadingView([{ kind: 'audio', url: '/blocked.mp3' }]));
  created.audio.networkState = 1;
  created.audio.dispatchEvent(new Event('suspend'));
  created.audio.networkState = 2;
  await settle();
  assert.equal(readyReports().length, 1);
});

test('зритель о готовности не сообщает, а обновлённая страница сообщает снова', async () => {
  await show(loadingView([PICTURE], { needed: false }));
  created.img.dispatchEvent(new Event('load'));
  await settle();
  assert.deepEqual(readyReports(), []);
  push(loadingView([PICTURE])); // сервер забыл: поток прерывался
  await settle();
  assert.equal(readyReports().length, 1);
});

test('не дошедшее сообщение о готовности повторяют, пока его ждут', async (t) => {
  await show(loadingView([PICTURE]));
  const pass = stopClock(t);
  server.answers['POST /api/rooms/r1/action'] = [502, {}];
  created.img.dispatchEvent(new Event('load'));
  await pass();
  await pass(1000);
  assert.equal(readyReports().length, 2);
  assert.equal(elements['#toasts'].children.length, 0);
  push(questionView({ content: [PICTURE] })); // отсчёт пошёл
  await pass(5000);
  assert.equal(readyReports().length, 2);
});

test('незагрузившийся файл пробуют снова сами, потом говорят об этом и дают повторить', async (t) => {
  await show(loadingView([PICTURE]));
  const pass = stopClock(t);
  const { img } = created;
  const fail = () => img.dispatchEvent(new Event('error'));
  for (const pause of [1000, 2000, 4000]) {
    fail();
    await pass(pause - 1);
    const before = img.requests;
    await pass(1);
    assert.equal(img.requests, before + 1);
  }
  assert.doesNotMatch(note(), /Повторить/);
  fail();
  await pass();
  assert.match(note(), /Картинка не загрузилась[^]*retryFiles[^]*Повторить/);
  assert.equal(readyReports().length, 1); // ждать больше нечего, остальные играют

  push(questionView({ content: [PICTURE] }));
  assert.match(note(), /Картинка не загрузилась[^]*Повторить/);
  assert.equal(img.hidden, true);
  click(new FakeButton({ ui: 'retryFiles' }), 1);
  assert.match(note(), /Картинка ещё загружается/);
  img.dispatchEvent(new Event('load'));
  assert.equal(note(), '');
  assert.equal(img.hidden, false);
});

test('о файле, которого нет в пакете, сказано сразу и без «Повторить»', async () => {
  await show(questionView({ content: [{ kind: 'image' }] }));
  assert.match(note(), /Файла этого вопроса нет в пакете/);
  assert.doesNotMatch(note(), /Повторить/);
});

test('ведущий может начать, не дожидаясь остальных', async () => {
  const me = { id: 'host', name: 'Ведущий', role: 'showman', seat: -1, isHost: true };
  await show(loadingView([PICTURE], { me, waiting: ['Аня', 'Боря', 'Вика', 'Гена', 'Дима'] }));
  assert.match(note(), /Ждём: Аня, Боря и ещё 3/);
  assert.match(elements['#r-actions'].innerHTML, /data-act="begin" data-timer="7"/);
  assert.doesNotMatch(elements['#r-actions'].innerHTML, /openButtons/);
});

test('письменный ответ нельзя набрать, пока вопрос загружается', async () => {
  const written = { final: false, participants: [0] };
  const view = loadingView([PICTURE], { phase: 'written', written });
  await show(view);
  assert.doesNotMatch(elements['#r-actions'].innerHTML, /writtenAnswer/);
  push({ ...view, loading: undefined });
  assert.match(elements['#r-actions'].innerHTML, /writtenAnswer/);
});

test('ведущий видит, что таймер ответа игру не двигает', async () => {
  const me = { id: 'host', name: 'Ведущий', role: 'showman', seat: -1, isHost: true };
  const view = { ...questionView({ answerer: 0, buttonsOpen: false }), me };
  await show(view);
  assert.doesNotMatch(elements['#r-actions'].innerHTML, /решаете вы/);
  push({ ...view, timerManual: true });
  assert.match(elements['#r-actions'].innerHTML, /решаете вы/);
});

/** Аня отвечает и набрала текст; возвращает поле. */
async function typeAnswer(t, text) {
  const input = Object.assign(new FakeElement(), { id: 'sayText', value: text, defaultValue: '' });
  elements['#sayText'] = input;
  t.after(() => delete elements['#sayText']);
  await show({ ...questionView({ answerer: 0, buttonsOpen: false }), timerId: 4 });
  return input;
}

const actionsHtml = () => elements['#r-actions'].innerHTML;
const SAY_LOCKED = /id="sayText"[^>]*readonly[^]*<button [^>]*disabled>Отправляем…/;

test('ответ уходит один раз, и пока он в пути, поле заперто', async (t) => {
  const input = await typeAnswer(t, ' ');
  await submitForm('say');
  assert.deepEqual(sentActions(), []);
  assert.equal(lastToast(), 'Напишите ответ');

  input.value = ' Каир ';
  const isSent = submitForm('say');
  assert.match(actionsHtml(), SAY_LOCKED);
  await Promise.all([isSent, submitForm('say')]); // второй Enter
  assert.deepEqual(sentBodies(), [{ type: 'say', text: 'Каир', timer: 4 }]);
});

test('ответ не дошёл или отклонён — поле снова открыто, а текст в нём', async (t) => {
  const input = await typeAnswer(t, 'Каир');
  server.answers['POST /api/rooms/r1/action'] = [409, { error: 'Игра на паузе' }];
  await submitForm('say');
  assert.equal(lastToast(), 'Игра на паузе');
  assert.doesNotMatch(actionsHtml(), /readonly|Отправляем/);
  assert.equal(input.value, 'Каир');

  t.mock.method(globalThis, 'fetch', () => Promise.reject(new TypeError('Failed to fetch')));
  await submitForm('say');
  assert.match(lastToast(), /Нет связи/);
  assert.doesNotMatch(actionsHtml(), /readonly|Отправляем/);
  assert.equal(input.value, 'Каир');
});

test('зависший запрос не держит поле запертым', async (t) => {
  await typeAnswer(t, 'Каир');
  const pass = stopClock(t);
  const requests = t.mock.method(globalThis, 'fetch', () => new Promise(() => {}));
  pressSubmit('say');
  await pass(3999);
  assert.match(actionsHtml(), SAY_LOCKED);
  await pass(1);
  assert.match(lastToast(), /ещё раз/);
  assert.doesNotMatch(actionsHtml(), /readonly/);
  pressSubmit('say');
  assert.equal(requests.mock.callCount(), 2);

  // Этот дошёл, пропало только подтверждение: жаловаться не на что.
  delete elements['#sayText'];
  push(questionView({ answerer: 0, buttonsOpen: false, spoken: 'Каир' }));
  const toasts = elements['#toasts'].children.length;
  await pass(4000);
  assert.equal(elements['#toasts'].children.length, toasts);
  assert.match(actionsHtml(), /Ответ отправлен/);
});

/**
 * Аня отправила «Каир», за 4 секунды ответа нет, и она отправляет «Каир!».
 * Возвращает, как закончить каждую из двух попыток, и сколько было сообщений об ошибке.
 */
async function retryAnswer(t) {
  const input = await typeAnswer(t, 'Каир');
  const pass = stopClock(t);
  const attempts = [];
  t.mock.method(globalThis, 'fetch', () => new Promise((resolve, reject) => void attempts.push({ resolve, reject })));
  pressSubmit('say');
  await pass(4000);
  input.value = 'Каир!';
  pressSubmit('say');
  assert.equal(attempts.length, 2);
  assert.match(actionsHtml(), SAY_LOCKED);
  const before = elements['#toasts'].children.length;
  const finish = (index, outcome) => {
    const { resolve, reject } = attempts[index];
    if (outcome === 'lost') reject(new TypeError('Failed to fetch'));
    else if (outcome === 'taken') resolve(Response.json({ ok: true }));
    else resolve(Response.json({ error: 'Ответ уже отправлен', code: 'answerSent' }, { status: 409 }));
    return pass();
  };
  return { finish, pass, toasts: () => elements['#toasts'].children.slice(before).map((toast) => toast.textContent) };
}

/** Сервер показал, какой ответ он принял. */
function pushAccepted(spoken) {
  delete elements['#sayText'];
  push(questionView({ answerer: 0, buttonsOpen: false, spoken }));
}

for (const first of ['taken', 'lost']) {
  test(`опоздавший первый запрос (${first}) не мешает повтору, который ещё в пути`, async (t) => {
    const { finish, toasts } = await retryAnswer(t);
    await finish(0, first);
    assert.match(actionsHtml(), SAY_LOCKED);
    assert.deepEqual(toasts(), []);

    await finish(1, first === 'taken' ? 'refused' : 'taken');
    assert.match(actionsHtml(), SAY_LOCKED, 'ответ у сервера, ждём состояние');
    pushAccepted(first === 'taken' ? 'Каир' : 'Каир!');
    assert.match(actionsHtml(), first === 'taken' ? /value="Каир" readonly/ : /value="Каир!" readonly/);
    assert.deepEqual(toasts(), []);
  });

  test(`первый запрос (${first}), закончившийся после повтора, ничего не меняет`, async (t) => {
    const { finish, pass, toasts } = await retryAnswer(t);
    await finish(1, first === 'taken' ? 'refused' : 'taken');
    pushAccepted('Каир');
    const html = actionsHtml();
    await finish(0, first);
    await pass(4000);
    assert.equal(actionsHtml(), html);
    assert.match(html, /Ответ отправлен, ждём ведущего[^]*value="Каир" readonly/);
    assert.deepEqual(toasts(), []);
  });
}

test('первый запрос принят, а повтор потерялся — это не ошибка', async (t) => {
  const { finish, toasts } = await retryAnswer(t);
  await finish(0, 'taken');
  await finish(1, 'lost');
  assert.deepEqual(toasts(), []);
  assert.match(actionsHtml(), SAY_LOCKED);
});

test('оба запроса потерялись — ошибка одна, и поле открыто', async (t) => {
  const { finish, toasts } = await retryAnswer(t);
  await finish(0, 'lost');
  await finish(1, 'lost');
  assert.deepEqual(toasts(), ['Нет связи с сервером']);
  assert.doesNotMatch(actionsHtml(), /readonly/);
});

test('повтор потерялся раньше, чем пришло, что первый запрос принят: поле запирается', async (t) => {
  const { finish, toasts } = await retryAnswer(t);
  await finish(1, 'lost');
  assert.deepEqual(toasts(), ['Нет связи с сервером']);
  assert.doesNotMatch(actionsHtml(), /readonly/);
  await finish(0, 'taken');
  assert.match(actionsHtml(), SAY_LOCKED);
  pushAccepted('Каир');
  assert.match(actionsHtml(), /value="Каир" readonly/);
});

/* ---------- отправка ответа: все сочетания ---------- */

/** Ход Ани: она ещё может отправить ответ. */
const turnView = ({ timerId = 4, ...question } = {}) => ({
  ...questionView({ answerer: 0, buttonsOpen: false, ...question }),
  timerId,
});
/** Тот же ход: ответ уже на сервере или ещё нет. */
const sameTurn = (isTaken) => (isTaken ? turnView({ timerId: 0, spoken: 'Каир' }) : turnView());

/** Что могло случиться в игре, пока запрос был в пути. isTaken — сервер принял ответ. */
const EVENTS = {
  'тот же ход': { view: sameTurn },
  'новый ход в том же вопросе': { view: () => turnView({ timerId: 9 }) },
  'новый вопрос': { view: () => turnView({ timerId: 9, theme: 'Реки' }) },
  пауза: { view: (isTaken) => paused(sameTurn(isTaken), { timerId: isTaken ? 0 : 4 }) },
  переподключение: { view: sameTurn, isReconnect: true },
  'решение ведущего': { view: () => ({ ...questionView(), timerId: 9 }) },
};

/** Чем закончился запрос и принял ли сервер ответ. */
const OUTCOMES = [
  ['в пути', false],
  ['в пути', true],
  ['принят', true],
  ['отклонён', false],
  ['не дошёл', false],
  ['не дошёл', true],
  ['завис', false],
  ['завис', true],
];

/** Аня отправила «Каир». Часы и запросы действий — в руках теста. */
async function startSaying(t) {
  const { fetch } = globalThis;
  const { setImmediate: soon } = globalThis;
  await typeAnswer(t, 'Каир');
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const calls = [];
  t.mock.method(globalThis, 'fetch', (url, options) =>
    options.method === 'GET'
      ? fetch(url, options)
      : new Promise((resolve, reject) => void calls.push({ resolve, reject, body: JSON.parse(options.body) })),
  );
  const pass = async (ms = 0) => {
    t.mock.timers.tick(ms);
    for (let turn = 0; turn < 20; turn++) await new Promise((resolve) => void soon(resolve));
  };
  const before = elements['#toasts'].children.length;
  pressSubmit('say');
  return { calls, pass, toasts: () => elements['#toasts'].children.slice(before).map((toast) => toast.textContent) };
}

/** Присылает состояние; поле на странице есть, только пока оно есть в разметке. */
function deliver(view) {
  push(view);
  if (!actionsHtml().includes('id="sayText"')) delete elements['#sayText'];
}

async function happen({ view, isReconnect }, isTaken, pass) {
  if (isReconnect) {
    const stream = FakeEventSource.opened.at(-1);
    stream.readyState = FakeEventSource.CLOSED;
    stream.dispatchEvent(new Event('error'));
    await pass();
    assert.notEqual(FakeEventSource.opened.at(-1), stream);
  }
  deliver(view(isTaken));
}

const ENDINGS = {
  принят: ({ resolve }) => resolve(Response.json({ ok: true })),
  отклонён: ({ resolve }) => resolve(Response.json({ error: 'Отказ' }, { status: 409 })),
  'не дошёл': ({ reject }) => reject(new TypeError('Failed to fetch')),
};

async function conclude(outcome, call, pass) {
  ENDINGS[outcome]?.(call);
  await pass(outcome === 'завис' ? 4000 : 0);
}

/** В этом состоянии Аня может ответить, и поле открыто: следующий ответ уходит с номером своего хода. */
async function checkCanSay(view, calls, pass) {
  const input = elements['#sayText'];
  assert.match(actionsHtml(), /<form/);
  assert.doesNotMatch(actionsHtml(), /readonly|Отправляем/);
  assert.equal(input.value, view.timerId === 4 ? 'Каир' : '', 'текст этого хода цел, а прошлого — убран');
  if (view.paused) return;
  input.value = 'Ещё раз';
  const sentBefore = calls.length;
  pressSubmit('say');
  assert.deepEqual(
    calls.slice(sentBefore).map(({ body }) => body),
    [{ type: 'say', text: 'Ещё раз', timer: view.timerId }],
  );
  assert.match(actionsHtml(), SAY_LOCKED);
  await pass();
}

const isMyTurn = ({ question }) => question.answerer === 0 && !question.spoken;

for (const [outcome, isTaken] of OUTCOMES) {
  for (const [name, event] of Object.entries(EVENTS)) {
    for (const order of ['до', 'после', 'никогда']) {
      const title = `запрос ${outcome}${isTaken ? ', ответ на сервере' : ''}; ${name}; состояние ${order}`;
      test(`отправка ответа: ${title}`, async (t) => {
        const { calls, pass, toasts } = await startSaying(t);
        const streams = FakeEventSource.opened.length;
        assert.match(actionsHtml(), SAY_LOCKED);
        let last = turnView();
        const arrive = async () => {
          await happen(event, isTaken, pass);
          last = event.view(isTaken);
        };

        if (order === 'до') await arrive();
        const isStillMyAnswer = last.timerId === 4; // ход не сменился и ответа в состоянии нет
        await conclude(outcome, calls[0], pass);
        if (order === 'после') await arrive();
        if (order === 'никогда' && outcome === 'принят') {
          await pass(3999);
          assert.match(actionsHtml(), SAY_LOCKED, 'ответ принят: поле не отпирают, а спрашивают сервер');
          await pass(1);
          assert.equal(FakeEventSource.opened.length, streams + 1);
          await arrive();
        }
        // Опоздавшая неудача «вечного» запроса: до срока ожидания, а у зависшего — после.
        if (outcome === 'в пути' || outcome === 'завис') calls[0].reject(new TypeError('Failed to fetch'));
        await pass();
        await pass(4000);

        const isOwnError = outcome !== 'принят' && isStillMyAnswer;
        const isOverBeforeError = outcome === 'в пути' && last.timerId !== 4;
        assert.equal(toasts().length, isOwnError && !isOverBeforeError ? 1 : 0, toasts().join('; '));
        if (isMyTurn(last)) await checkCanSay(last, calls, pass);
        else assert.doesNotMatch(actionsHtml(), /<form/);
      });
    }
  }
}

test('принятый ответ не показан: поток открывают снова, всё реже, а забытый сервером ответ можно повторить', async (t) => {
  const { calls, pass, toasts } = await startSaying(t);
  calls[0].resolve(Response.json({ ok: true }));
  await pass();
  deliver(turnView()); // это состояние сервер отправил ещё до ответа
  assert.match(actionsHtml(), SAY_LOCKED);

  const opened = FakeEventSource.opened.length;
  for (const [index, pause] of [4000, 8000, 16_000, 30_000, 30_000].entries()) {
    await pass(pause - 1);
    assert.equal(FakeEventSource.opened.length, opened + index);
    await pass(1);
    assert.equal(FakeEventSource.opened.length, opened + index + 1);
    assert.equal(FakeEventSource.opened.at(-2).readyState, FakeEventSource.CLOSED);
  }
  assert.deepEqual(toasts(), []);

  deliver(turnView()); // новый поток говорит: ответа нет
  assert.match(toasts()[0], /Отправьте его ещё раз/);
  await checkCanSay(turnView(), calls, pass);
  deliver(sameTurn(true));
  await pass(60_000);
  assert.equal(FakeEventSource.opened.length, opened + 5);
});

/** Ответ Ани отправлен и ждёт ведущего. */
const sentView = (changes = {}) => ({
  ...questionView({ answerer: 0, buttonsOpen: false, spoken: '<Каир>' }),
  showman: { id: 'host', name: 'Ведущий', online: true },
  ...changes,
});

test('отправленный ответ: игрок ждёт ведущего, а ведущий видит, что решать ему', async () => {
  await show(sentView());
  assert.match(actionsHtml(), /Ответ отправлен, ждём ведущего[^]*value="&lt;Каир&gt;" readonly/);
  assert.doesNotMatch(actionsHtml(), /<form|не в сети/);
  assert.match(elements['#r-players'].innerHTML, /ждёт решения/);
  push(sentView({ showman: { id: 'host', name: 'Ведущий', online: false } }));
  assert.match(actionsHtml(), /Ведущий не в сети\. Очки за ожидание не снимаются/);

  push(sentView({ me: { id: 'host', name: 'Ведущий', role: 'showman', seat: -1, isHost: true } }));
  assert.match(actionsHtml(), /class="to-judge"[^]*«&lt;Каир&gt;»[^]*Аня ждёт вашего решения[^]*>Верно/);
  assert.match(elements['#r-host'].innerHTML, /disabled>\+10 секунд/);

  push(sentView({ me: { id: 'b', name: 'Боря', role: 'player', seat: 1, isHost: false } }));
  assert.match(actionsHtml(), /<button class="buzz "[^>]*disabled>Ответ ждёт ведущего/);
  push(sentView({ me: { id: 'v', name: 'Зоя', role: 'viewer', seat: -1, isHost: false } }));
  assert.match(actionsHtml(), /Аня: ответ ждёт ведущего/);
});

const RESULTS = [
  {
    place: 1,
    name: '=HYPERLINK("http://evil";"Приз")',
    isMe: false,
    score: 1200,
    right: 5,
    wrong: 2,
    edits: 300,
    bestRound: { name: 'Первый; "разминка"', points: 900 },
    bestQuestion: { theme: 'Кино,-1+1', price: 800 },
  },
  { place: 2, name: '<b>Боря</b>', isMe: true, score: -400, right: 0, wrong: 1, edits: 0 },
  { place: 0, name: 'Вера', isMe: false, score: 100, right: 1, wrong: 0, edits: 0 },
];
const resultsView = (changes = {}) => gameView({ phase: 'gameOver', results: RESULTS, ...changes });
const pressUi = async (ui) => {
  click(new FakeButton({ ui }), 1);
  await settle();
};

test('итоги видят все, а новая игра их убирает', async () => {
  const viewer = { id: 'v', name: 'Зоя', role: 'viewer', seat: -1, isHost: false };
  for (const view of [resultsView(), resultsView({ me: viewer })]) {
    await show(view);
    const { innerHTML } = elements['#r-stage'];
    assert.equal(innerHTML.match(/<li /g).length, 3);
    assert.match(innerHTML, /&lt;b&gt;Боря&lt;\/b&gt; \(вы\)/);
    assert.match(innerHTML, /Вера<small>к концу игры не за столом/);
    assert.equal(innerHTML.match(/Правка ведущего/g).length, 1);
    assert.match(innerHTML, /copyResults.*downloadResults/s);
  }
  push(gameView());
  assert.doesNotMatch(elements['#r-stage'].innerHTML, /Правка ведущего|downloadResults/);
  await show(resultsView({ results: undefined }));
  assert.match(elements['#r-stage'].innerHTML, /Игроков нет/);
  assert.doesNotMatch(elements['#r-stage'].innerHTML, /downloadResults/);
});

test('итоги копируются текстом и по http, а об отказе браузера сказано', async () => {
  await show(resultsView());
  document.execCommand = () => true;
  await pressUi('copyResults');
  const text = created.textarea.value.replaceAll(/\s/g, ' ');
  assert.match(text, /^Итоги игры «Игра», пакет «Пакет» {2}1\. =HYPERLINK/);
  assert.match(text, /верно: 5, неверно: 2, лучший раунд: Первый; "разминка" \(\+900\)/);
  assert.match(text, /— Вера: 100 \(к концу игры не за столом\)/);
  assert.match(elements['#toasts'].children.at(-1).textContent, /скопированы/);

  document.execCommand = () => false;
  await pressUi('copyResults');
  assert.match(elements['#toasts'].children.at(-1).textContent, /не разрешил/);
});

/** Скачивание подменено: файл остаётся в files, клик по ссылке ничего не делает, а уборка ждёт в cleanups. */
function catchDownloads(context) {
  const files = [];
  const cleanups = [];
  context.mock.method(URL, 'createObjectURL', (blob) => {
    files.push(blob);
    return `blob:${files.length}`;
  });
  const { setTimeout: startTimer } = globalThis;
  context.mock.method(globalThis, 'setTimeout', (callback, delay) =>
    delay < 60_000 ? startTimer(callback, delay) : void cleanups.push(callback),
  );
  FakeElement.prototype.click = () => {};
  context.after(() => delete FakeElement.prototype.click);
  return { files, cleanups };
}

test('CSV открывается в Excel по-русски, а имя игрока не станет формулой', async (t) => {
  const { files, cleanups } = catchDownloads(t);
  const revoke = t.mock.method(URL, 'revokeObjectURL', () => {});
  await show(resultsView());
  await pressUi('downloadResults');

  assert.match(created.a.download, /^svoyak-\d{4}-\d\d-\d\d\.csv$/);
  assert.equal(created.a.href, 'blob:1');
  assert.equal(revoke.mock.callCount(), 0);
  cleanups[0]();
  assert.deepEqual(revoke.mock.calls[0].arguments, ['blob:1']);
  const bytes = new Uint8Array(await files[0].arrayBuffer());
  assert.deepEqual([...bytes.slice(0, 3)], [239, 187, 191]);
  const lines = new TextDecoder().decode(bytes).split('\r\n');
  assert.equal(lines[0].split(';').length, 11);
  assert.deepEqual(lines.slice(1), [
    `1;"'=HYPERLINK(""http://evil"";""Приз"")";1200;5;2;"Первый; ""разминка""";900;"Кино,'-1+1";800;300;""`,
    '2;"<b>Боря</b>";-400;0;1;"";;"";;0;""',
    ';"Вера";100;1;0;"";;"";;0;"к концу игры не за столом"',
    '',
  ]);
  assert.ok(!lines.join('').includes(TOKEN));
});

test('ни один вид формулы не проходит в CSV', async (t) => {
  const { files } = catchDownloads(t);
  const cases = {
    '+1': "'+1",
    '-1': "'-1",
    '@SUM(A1)': "'@SUM(A1)",
    '\t=1': "'=1",
    '\r\n=1': "'=1",
    '＝1': "'＝1",
    'x,"=1': `x,'""=1`,
    'x; =1': "x;' =1",
    'Анна-Мария': 'Анна-Мария',
  };
  await show(resultsView({ results: Object.keys(cases).map((name) => ({ ...RESULTS[1], name })) }));
  await pressUi('downloadResults');
  const csv = await files[0].text();
  const lines = csv.split('\r\n').slice(1, -1);
  assert.deepEqual(
    lines.map((line) => /^2;"(.*)";-400;/.exec(line)?.[1]),
    Object.values(cases),
  );
});

const HOST_KEY = 'abcde-fghjk-mnpqr-stuvw';
const HOME = ['userName', 'timerPresets', 'timerFields', 'timersHint', 'hostKeyForm', 'hostKey', 'createForm'];
const HOME_LISTS = ['packSelect', 'packFile', 'roomList', 'uploadProgress'];

/** Открывает главную страницу сервера, которому нужен ключ хозяина (или нет). */
async function openHome(t, keyRequired) {
  t.mock.timers.enable({ apis: ['setInterval'] });
  for (const id of [...HOME, ...HOME_LISTS]) elements[`#${id}`] = new FakeElement();
  elements['#uploadProgress'].querySelector = () => Object.assign(new FakeElement(), { style: {} });
  elements['#createBtn'] = new FakeButton({});
  tabStorage.clear();
  storage.set('svoyak:name', 'Ведущий');
  const { hash } = location;
  location.hash = '';
  t.after(async () => {
    location.hash = hash;
    await openRoom(); // останавливает опрос списка игр
    for (const id of [...HOME, ...HOME_LISTS, 'createBtn']) delete elements[`#${id}`];
    tabStorage.clear();
  });
  Object.assign(server.answers, {
    'GET /api/host': [200, { keyRequired }],
    'POST /api/host': [200, { ok: true }],
    'GET /api/packs': [200, []],
    'GET /api/rooms': [200, []],
  });
  listeners.hashchange();
  await settle();
}

function pressSubmit(name) {
  const form = new FakeForm();
  form.dataset.form = name;
  listeners.submit({ target: form, preventDefault() {} });
}

async function submitForm(name) {
  pressSubmit(name);
  await settle();
}

async function submitKey(key) {
  elements['#hostKey'].value = key;
  await submitForm('hostKey');
}

const sent = () => server.requests.map((r) => `${r.method} ${r.url}`);
const lastToast = () => elements['#toasts'].children.at(-1).textContent;

test('без ключа на сервере главная работает как раньше и о ключе не спрашивает', async (t) => {
  await openHome(t, false);
  assert.equal(elements['#hostKeyForm'].hidden, true);
  assert.equal(elements['#createForm'].hidden, false);
  assert.ok(sent().includes('GET /api/packs'));
  assert.ok(sent().includes('GET /api/rooms'));
  assert.ok(server.requests.every((r) => !('X-Host-Key' in r.headers)));
});

test('ключ хозяина спрашивают один раз и шлют только в заголовке', async (t) => {
  await openHome(t, true);
  assert.equal(elements['#hostKeyForm'].hidden, false);
  assert.equal(elements['#createForm'].hidden, true);
  assert.match(elements['#roomList'].innerHTML, /ссылку-приглашение/);
  t.mock.timers.tick(20_000);
  await settle();
  assert.deepEqual(
    sent().filter((r) => r !== 'GET /api/timers'),
    ['GET /api/host'],
    'без ключа списки не запрашивают',
  );

  server.requests = [];
  await submitKey(` ${HOST_KEY} `);
  assert.deepEqual(sent(), ['POST /api/host', 'GET /api/packs', 'GET /api/rooms']);
  assert.equal(elements['#hostKeyForm'].hidden, true);
  assert.equal(elements['#createForm'].hidden, false);
  assert.equal(elements['#hostKey'].value, '');

  listeners.hashchange(); // вернулись на главную: ключ ещё помнят
  await settle();
  assert.equal(elements['#hostKeyForm'].hidden, true);
  for (const r of server.requests) {
    assert.ok(!r.url.includes(HOST_KEY) && !r.body?.includes(HOST_KEY));
    if (r.url !== '/api/host' && r.url !== '/api/timers') assert.equal(r.headers['X-Host-Key'], HOST_KEY, r.url);
  }
  assert.ok(!storage.values().toArray().includes(HOST_KEY), 'ключ не остаётся после закрытия вкладки');
});

test('неверный ключ не запоминают, а непохожий на ключ не отправляют', async (t) => {
  await openHome(t, true);
  server.requests = [];
  await submitKey('ключ по-русски');
  assert.deepEqual(sent(), []);
  assert.match(lastToast(), /латинские/);

  server.answers['POST /api/host'] = [401, { error: 'Неверный ключ хозяина' }];
  await submitKey('wrong-wrong-wrong');
  assert.equal(lastToast(), 'Неверный ключ хозяина');
  assert.equal(elements['#hostKeyForm'].hidden, false);
  assert.equal(tabStorage.get('svoyak:hostKey'), '');
});

test('после перезапуска с новым ключом страница спрашивает его снова', async (t) => {
  await openHome(t, true);
  await submitKey(HOST_KEY);
  server.answers['GET /api/rooms'] = [401, { error: 'Неверный ключ хозяина' }];
  t.mock.timers.tick(4000);
  await settle();
  assert.equal(elements['#hostKeyForm'].hidden, false);
  assert.equal(elements['#createForm'].hidden, true);
});

/** Запрос загрузки: запоминает заголовки и отвечает, что пакет принят. */
class FakeUpload extends EventTarget {
  static sent = [];
  headers = {};
  upload = new EventTarget();
  status = 200;
  responseText = '{"id":"u-1"}';

  open(method, url) {
    this.url = `${method} ${url}`;
  }

  setRequestHeader(name, value) {
    this.headers[name] = value;
  }

  send() {
    FakeUpload.sent.push(this);
    this.dispatchEvent(new Event('load'));
  }
}

test('ключ проверяют до загрузки пакета и прикладывают к ней и к созданию игры', async (t) => {
  await openHome(t, true);
  await submitKey(HOST_KEY);
  const { FormData: RealFormData } = globalThis;
  globalThis.XMLHttpRequest = FakeUpload;
  globalThis.FormData = class extends RealFormData {
    constructor() {
      super(); // форма здесь ненастоящая
    }
  };
  t.after(() => {
    globalThis.FormData = RealFormData;
    delete globalThis.XMLHttpRequest;
  });
  elements['#userName'].value = 'Ведущий';
  elements['#packFile'].files = [new Blob(['siq'])];
  server.answers['POST /api/rooms'] = [200, { roomId: 'r9', token: 'new-token' }];

  server.requests = [];
  await submitForm('create');
  assert.deepEqual(sent(), ['POST /api/host', 'POST /api/rooms']);
  assert.ok(server.requests.every((r) => r.headers['X-Host-Key'] === HOST_KEY));
  assert.deepEqual(
    FakeUpload.sent.map((r) => [r.url, r.headers]),
    [['POST /api/packs', { 'X-Host-Key': HOST_KEY }]],
  );
  assert.equal(location.hash, '#/room/r9');

  FakeUpload.sent = [];
  server.answers['POST /api/host'] = [401, { error: 'Неверный ключ хозяина' }];
  await submitForm('create');
  assert.deepEqual(FakeUpload.sent, [], 'с неверным ключом файл не отправляют');
  assert.equal(elements['#hostKeyForm'].hidden, false);
});

test('вошедшего по приглашению о ключе не спрашивают', async () => {
  await openRoom();
  await sendChat();
  assert.ok(sent().every((r) => !r.endsWith('/api/host')));
  assert.ok(server.requests.every((r) => !('X-Host-Key' in r.headers)));
});

/* ---------- переключатель звука ---------- */

/** Обновляет страницу: app.js выполняется заново, а хранилище браузера прежнее. */
async function reload(name) {
  listeners.pagehide();
  await import(`../static/app.js?${name}`);
  await settle();
}

const AUDIO = questionView({ content: [{ kind: 'audio', url: '/song.mp3' }] });

test('программа чтения с экрана узнаёт, что со звуком и что сделает нажатие', async (t) => {
  fakeSlot(t);
  await reload('label');
  await show(AUDIO);
  await settle();
  const button = elements['#soundBtn'];
  assert.match(button.ariaLabel, /^Звук ждёт нажатия\. Браузер включит звук/);
  await clickSound();
  assert.equal(button.ariaLabel, 'Звук включён. Выключить звук');
  await clickSound();
  assert.equal(button.ariaLabel, 'Звук выключен. Включить звук');
});

test('звук выключают и включают, медиа и игра при этом не останавливаются', async (t) => {
  fakeSlot(t);
  await reload('toggle');
  await show(AUDIO);
  const player = created.audio;
  await clickSound();
  assert.deepEqual([soundText(), player.muted, player.paused], ['Звук включён', false, false]);

  server.requests = [];
  await clickSound();
  assert.deepEqual([soundText(), player.muted, player.paused], ['Звук выключен', true, false]);
  await clickSound();
  assert.deepEqual([soundText(), player.muted, player.paused], ['Звук включён', false, false]);
  assert.deepEqual(server.requests, [], 'сервер о звуке не знает, и таймеры игры прежние');
});

test('выбор звука переживает обновление страницы', async (t) => {
  fakeSlot(t);
  await reload('before-off');
  await show(AUDIO);
  await clickSound();
  await clickSound();

  await reload('after-off');
  await show(AUDIO);
  assert.deepEqual([soundText(), created.audio.muted], ['Звук выключен', true]);
  await clickSound(new FakeElement()); // жест в стороне выключенный звук не включает
  assert.deepEqual([soundText(), created.audio.muted], ['Звук выключен', true]);

  await clickSound();
  assert.equal(soundText(), 'Звук включён');
  await reload('after-on');
  await show(AUDIO);
  await settle();
  assert.deepEqual([soundText(), created.audio.muted, created.audio.paused], ['Звук ждёт нажатия', false, true]);
  await clickSound();
  assert.deepEqual([soundText(), created.audio.paused], ['Звук включён', false]);
});

test('если браузер играет и без жеста, звук не ждёт нажатия', async (t) => {
  fakeSlot(t);
  await reload('allowed');
  created.audio.isAllowed = true;
  await show(AUDIO);
  await settle();
  assert.deepEqual([soundText(), created.audio.paused], ['Звук включён', false]);
});

test('первый жест не запускает то, что игрок остановил сам', async (t) => {
  fakeSlot(t);
  storage.set('svoyak:sound', 'off');
  await reload('stopped');
  await show(questionView({ content: [{ kind: 'video', url: '/clip.mp4' }] }));
  await settle();
  assert.equal(created.video.paused, false); // без звука играет и до жеста
  created.video.pause();
  await clickSound(new FakeElement());
  assert.equal(created.video.paused, true);
});

test('кнопка звука у самого проигрывателя меняет и переключатель', async (t) => {
  fakeSlot(t);
  await reload('native');
  await show(AUDIO);
  await clickSound();
  created.audio.muted = true;
  created.audio.dispatchEvent(new Event('volumechange'));
  assert.deepEqual([soundText(), created.video.muted], ['Звук выключен', true]);
  assert.equal(storage.get('svoyak:sound'), 'off');
});

test('без хранилища браузера страница работает, а выбор помнит, пока открыта', async (t) => {
  fakeSlot(t);
  const blocked = {
    configurable: true,
    get() {
      throw new DOMException('Хранилище запрещено', 'SecurityError');
    },
  };
  for (const name of ['localStorage', 'sessionStorage']) {
    const before = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, blocked);
    t.after(() => Object.defineProperty(globalThis, name, before));
  }
  server.answers['GET /api/rooms/r1'] = [200, { room: { ...MEMBER.room, players: 0, maxPlayers: 3 } }];
  server.answers['POST /api/rooms/r1/join'] = [200, { token: TOKEN, clientId: 'anna' }];
  await reload('no-storage');
  assert.match(elements['#app'].innerHTML, /Войти в комнату/);
  await openHome(t, false);
  assert.match(elements['#app'].innerHTML, /Создать игру/);
});
