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

  append(child) {
    this.children = [...(this.children ?? []), child];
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
    return selector === '[data-ui]' ? this : undefined;
  }
}

class FakeEventSource extends EventTarget {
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

const elements = {
  '#app': new FakeElement(),
  '#toasts': new FakeElement(),
  '#chatInput': new FakeElement(),
  '#r-top': new FakeElement(),
  '#r-stage': new FakeElement(),
  '#r-players': new FakeElement(),
  '#r-actions': new FakeElement(),
  '#r-side': new FakeElement(),
  '#r-feed': new FakeElement(),
};
const storage = new Map();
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
  HTMLFormElement: FakeForm,
  EventSource: FakeEventSource,
  document: {
    title: '',
    querySelector: (selector) => elements[selector],
    createElement: () => new FakeElement(),
    addEventListener(name, listener) {
      listeners[name] = listener;
    },
  },
  localStorage: {
    getItem: (key) => storage.get(key) ?? null,
    setItem: (key, value) => storage.set(key, value),
    removeItem: (key) => storage.delete(key),
  },
  location: { hash: '#/room/r1' },
  addEventListener(name, listener) {
    listeners[name] = listener;
  },
  requestAnimationFrame() {},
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

async function sendChat() {
  elements['#chatInput'].value = 'привет';
  const form = new FakeForm();
  form.dataset.form = 'chat';
  listeners.submit({ target: form, preventDefault() {} });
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
  listeners.pageshow({ persisted: true });
  await settle();
  assert.equal(server.requests.at(-1).headers.Authorization, `Bearer ${TOKEN}`);
  assert.equal(FakeEventSource.opened.length, 2);
});

test('страница пропавшей комнаты всегда объясняет, что случилось', async () => {
  server.answers = { 'GET /api/rooms/r1': [404, { error: 'Комната не найдена' }] };
  await openRoom();
  assert.match(elements['#app'].innerHTML, /<h2>Комната не найдена<\/h2>/);

  const { fetch } = globalThis;
  globalThis.fetch = async () => {
    throw new Error(''); // eslint-disable-line unicorn/error-message -- проверяем как раз ошибку без текста
  };
  await openRoom();
  globalThis.fetch = fetch;
  assert.match(elements['#app'].innerHTML, /<h2>Комната не найдена<\/h2>/);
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
  const message = new Event('message');
  message.data = JSON.stringify(view);
  FakeEventSource.opened.at(-1).dispatchEvent(message);
}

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
  assert.match(actions.innerHTML, /место ведущего освободилось/);
  assert.doesNotMatch(actions.innerHTML, /Вернуться за стол/);
});

test('без ведущего игра предлагает его место любому', async () => {
  const me = { id: 'b', name: 'Боря', role: 'player', seat: 1, isHost: false };
  await show(gameView({ showman: undefined, me }));
  assert.match(elements['#r-actions'].innerHTML, /data-role="showman">Стать ведущим/);
  await show(gameView({ showman: undefined, me, phase: 'gameOver' }));
  assert.doesNotMatch(elements['#r-actions'].innerHTML, /Стать ведущим/);
});
