// Запускает настоящий app.js с заглушками браузера и смотрит, что уходит на сервер.

import assert from 'node:assert/strict';
import { beforeEach, test } from 'node:test';

const TOKEN = 'secret-token-of-anna';

/** Элемент страницы: ровно то, что трогает app.js. */
class FakeElement extends EventTarget {
  dataset = {};
  innerHTML = '';
  textContent = '';
  value = '';

  append(child) {
    this.children = [...(this.children ?? []), child];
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
};
const storage = new Map();
const listeners = {};
const server = {
  /** @type {{ method: string, url: string, headers: Record<string, string> }[]} */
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
  async fetch(url, { method, headers }) {
    server.requests.push({ method, url, headers });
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
