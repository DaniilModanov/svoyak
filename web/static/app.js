// Свояк — веб-клиент. Без сборки и зависимостей.
// Состояние приходит с сервера целиком (SSE), клиент только рисует и шлёт действия.
// Типы протокола (web/types/contract.d.ts) генерируются из Go: см. internal/httpapi/contract_test.go.

/**
 * @import {
 *   Action, CreateReq, ErrorResp, HostResp, JoinReq, JoinResp, LeftView, PackInfo, Person, Phase, Role, RoomInfo,
 *   ResultView, RoomResp, Content, LoadingView, QuestionView, SeatView, ThemeView, TimerOptions, TimerPreset, TimerSettings, TimerValues, View,
 * } from '../types/contract.d.ts'
 */

/* ================= утилиты ================= */

/**
 * Значение, которое обязано быть: сервер присылает его в текущей фазе.
 * @template T
 * @param {T | null | undefined} value
 * @returns {T}
 */
function need(value) {
  if (value === null || value === undefined) throw new TypeError('Нет ожидаемого значения');
  return value;
}

/**
 * Элемент страницы или undefined, если его нет или он другого типа.
 * @template {Element} T
 * @param {string} selector
 * @param {new () => T} type
 * @param {ParentNode} [root]
 * @returns {T | undefined}
 */
function find(selector, type, root = document) {
  const element = root.querySelector(selector);
  return element instanceof type ? element : undefined;
}

/**
 * Элемент, который обязан быть на странице.
 * @template {Element} T
 * @param {string} selector
 * @param {new () => T} type
 * @param {ParentNode} [root]
 * @returns {T}
 */
const get = (selector, type, root = document) => need(find(selector, type, root));

/**
 * Ближайший к цели события элемент по селектору.
 * @param {Event} event
 * @param {string} selector
 * @returns {HTMLElement | undefined}
 */
function closest(event, selector) {
  const element = event.target instanceof Element ? event.target.closest(selector) : undefined;
  return element instanceof HTMLElement ? element : undefined;
}

/** @type {Record<string, string>} */
const ENTITIES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

/** @param {string} [text] */
const esc = (text = '') => text.replaceAll(/[&<>"']/g, (c) => ENTITIES[c] ?? c);

/** @param {number} n */
const fmt = (n) => n.toLocaleString('ru-RU');

/** @param {unknown} error */
const errorText = (error) => (error instanceof Error ? error.message : String(error));

/**
 * Текстовое поле формы; пустая строка, если его нет.
 * @param {FormData} data
 * @param {string} name
 */
function formText(data, name) {
  const value = data.get(name);
  return typeof value === 'string' ? value : '';
}

/**
 * Выбранная в форме роль: значения радиокнопок заданы в разметке ниже.
 * @param {FormData} data
 */
const formRole = (data) => /** @type {Role} */ (formText(data, 'role') || 'viewer');

const app = get('#app', HTMLElement);

/**
 * Хранилище браузера. Оно бывает запрещено или переполнено: тогда помним сами, пока открыта страница.
 * @param {() => Storage} open обращение к запрещённому хранилищу — уже исключение
 */
function safeStorage(open) {
  /** @type {Map<string, string>} */
  const memory = new Map();
  return {
    /** @param {string} key */
    get(key) {
      try {
        return memory.get(key) ?? open().getItem(key) ?? undefined;
      } catch {
        return;
      }
    },
    /**
     * @param {string} key
     * @param {string} value
     */
    set(key, value) {
      memory.delete(key);
      try {
        open().setItem(key, value);
      } catch {
        memory.set(key, value);
      }
    },
    /** @param {string} key */
    remove(key) {
      memory.delete(key);
      try {
        open().removeItem(key);
      } catch {
        // Там ничего и не было.
      }
    },
  };
}
const saved = safeStorage(() => localStorage);
const savedInTab = safeStorage(() => sessionStorage);

const store = {
  get name() {
    return saved.get('svoyak:name') || '';
  },
  set name(v) {
    saved.set('svoyak:name', v);
  },
  /** @param {string} id */
  token(id) {
    return saved.get('svoyak:room:' + id);
  },
  /**
   * @param {string} id
   * @param {string} token
   */
  setToken(id, token) {
    saved.set('svoyak:room:' + id, token);
  },
  /** @param {string} id */
  clearToken(id) {
    saved.remove('svoyak:room:' + id);
  },
  /** Ключ хозяина живёт, пока открыта вкладка: обычно он новый при каждом запуске сервера. */
  get hostKey() {
    return savedInTab.get('svoyak:hostKey') || '';
  },
  set hostKey(v) {
    savedInTab.set('svoyak:hostKey', v);
  },
  /** Звук включён, пока его не выключили. */
  get isSoundWanted() {
    return saved.get('svoyak:sound') !== 'off';
  },
  set isSoundWanted(v) {
    saved.set('svoyak:sound', v ? 'on' : 'off');
  },
};

/** Изменяемое состояние клиента. */
/**
 * Отправка ответа в один ход: ход — это timerId, пока отвечать нам. Запись живёт, пока состояние с сервера
 * показывает этот же ход; сменился ход или виден принятый ответ — её нет, и запоздавшим запросам менять нечего.
 * open — можно отправить (снова), pending — последняя попытка в пути, accepted — сервер ответ принял,
 * но в состоянии его ещё нет, checking — то же, и поток открыт заново: первое же состояние из него решит.
 * @typedef {{ timer: number, attempts: number, status: 'open' | 'pending' | 'accepted' | 'checking' }} Answer
 */

const state = {
  /** @type {ReturnType<typeof setInterval> | undefined} */
  homeTimer: undefined,
  /** @type {Map<string, RoomInfo>} */
  rooms: new Map(),
  /** Наборы таймеров и границы своих; до их загрузки «Свои» недоступны. @type {TimerOptions | undefined} */
  timerOptions: undefined,
  /** Сервер открыт интернету: создавать игры и видеть списки можно только с ключом хозяина. */
  isKeyRequired: false,
  /** @type {{ id: string, token: string, clientId: string, events: EventSource } | undefined} */
  connection: undefined,
  /** Последнее состояние с сервера. @type {View | undefined} */
  view: undefined,
  /** Разница часов: serverNow − Date.now(). */
  clockOffset: 0,
  /** Когда страницу скрыли: другая вкладка, погасший экран. */
  hiddenAt: 0,
  /** Игрок нажал «Ответить» и ещё не знает, успел ли. */
  hasBuzzed: false,
  /** Отправка ответа в этот ход; нет записи — ещё не отправляли. @type {Answer | undefined} */
  answer: undefined,
  /** Выбранный вопрос, который ещё не открылся: другие щелчки по ценам не считаются. @type {{ timer: number } | undefined} */
  pick: undefined,
  /** Номер ожидания, о готовности к которому сообщаем прямо сейчас. @type {number | undefined} */
  reporting: undefined,
  /** Звук включён переключателем. */
  isSoundWanted: store.isSoundWanted,
  /** Браузер уже разрешил звук: на странице был жест или звук заиграл и без него. */
  isSoundAllowed: false,
  /** Когда игру последний раз поставили на паузу или продолжили. */
  pauseChangedAt: 0,
  /** Меняется, когда уходят с экрана комнаты: ответ на прежний запрос уже не нужен. */
  visit: 0,
  /** Почему нет связи с комнатой; сбрасывает первое же состояние с сервера. @type {'stopped' | 'lost' | undefined} */
  outage: undefined,
  /** Неудачных подключений подряд. */
  failures: 0,
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  retryTimer: undefined,
};

/** Сервер ответил, что такой комнаты у него нет. */
class GoneError extends Error {}

/** Ответ этого игрока на вопрос уже у сервера: дошла прежняя попытка. */
class AnswerSentError extends Error {}

/** Сервер не принял ключ хозяина. */
class HostKeyError extends Error {}

/** Заголовок с ключом хозяина; в адрес ключ не попадает никогда. */
function hostKeyHeaders() {
  /** @type {Record<string, string>} */
  const headers = {};
  if (store.hostKey) headers['X-Host-Key'] = store.hostKey;
  return headers;
}

const OFFLINE_TEXT = 'Нет связи с сервером';

/**
 * Текст ошибки, если сервер (или туннель перед ним) не прислал свой.
 * @param {number} status
 */
const statusText = (status) =>
  status === 429 ? 'Слишком много запросов. Попробуйте чуть позже' : `Ошибка сервера (${status})`;

/**
 * Запрос к серверу. Тип ответа T задаёт вызывающий по таблице протокола.
 * @template T
 * @param {'GET' | 'POST'} method
 * @param {string} url
 * @param {{ body?: Action | CreateReq | JoinReq, token?: string, isHost?: boolean }} [params] token — токен
 *   участника, isHost — приложить ключ хозяина; оба идут только в заголовках: адреса запросов попадают
 *   в журналы и историю
 * @returns {Promise<T>}
 */
async function api(method, url, { body, token, isHost = false } = {}) {
  /** @type {Record<string, string>} */
  const headers = isHost ? hostKeyHeaders() : {};
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  if (token !== undefined) headers['Authorization'] = `Bearer ${token}`;
  /** @type {Response} */
  let response;
  try {
    response = await fetch(url, { method, headers, body: JSON.stringify(body) });
  } catch {
    throw new Error(OFFLINE_TEXT); // текст браузера английский и непонятный
  }
  /** @type {T & Partial<ErrorResp>} */
  let data;
  try {
    data = await response.json();
  } catch {
    data = /** @type {T & Partial<ErrorResp>} */ ({});
  }
  // 404 без нашего объяснения прислал не сервер, а туннель, за которым его сейчас нет.
  if (response.status === 404 && data.error) throw new GoneError(data.error);
  if (data.code === 'answerSent') throw new AnswerSentError(data.error);
  if (response.status === 401) throw new HostKeyError(data.error || 'Нужен ключ хозяина');
  if (!response.ok) throw new Error(data.error || statusText(response.status));
  return data;
}

/**
 * @param {string} message
 * @param {'error' | 'info'} [kind]
 */
function toast(message, kind = 'error') {
  const element = document.createElement('div');
  element.className = `toast ${kind}`;
  element.textContent = message;
  const list = get('#toasts', HTMLElement);
  // То же самое ещё раз (фальстарт за фальстартом) — не новая строка, но объявлено будет снова.
  for (const shown of list.children) if (shown.textContent === message) shown.remove();
  list.append(element);
  placeToasts();
  setTimeout(() => element.remove(), message.includes('\n') ? 10_000 : 3500);
}

/** Что сообщения не закрывают. Рядом с лентой чата, на широком экране, — ещё и кнопки над ней. */
const KEEP_CLEAR = '#r-top, #r-more, #r-panel, .chat-form';
const KEEP_CLEAR_WIDE = `${KEEP_CLEAR}, .side-head button`;

/**
 * Ставит сообщения в самый высокий промежуток между тем, что закрывать нельзя. Промежуток меняют прокрутка,
 * клавиатура и высота панели; не поместились все — видны последние.
 */
function placeToasts() {
  const list = get('#toasts', HTMLElement);
  if (list.children.length === 0) return;
  const { left, right } = list.getBoundingClientRect();
  const { offsetTop = 0, height = innerHeight } = visualViewport ?? {};
  const end = offsetTop + height;
  const taken = [...document.querySelectorAll(innerWidth > 960 ? KEEP_CLEAR_WIDE : KEEP_CLEAR)]
    .map((element) => element.getBoundingClientRect())
    .filter((box) => box.height > 0 && box.left < right && box.right > left)
    .toSorted((a, b) => a.top - b.top);
  const gap = { top: offsetTop, height: 0 };
  let from = offsetTop;
  for (const { top, bottom } of [...taken, { top: end, bottom: end }]) {
    const free = Math.min(top, end) - from;
    if (free > gap.height) Object.assign(gap, { top: from, height: free });
    from = Math.max(from, bottom);
  }
  list.style.setProperty('--toasts-top', `${gap.top}px`);
  list.style.setProperty('--toasts-height', `${gap.height}px`);
}

/**
 * Загружает пакет. XMLHttpRequest, а не fetch: нужен ход отправки.
 * @param {File} file
 * @param {(part: number) => void} onProgress
 * @returns {Promise<PackInfo>}
 */
function upload(file, onProgress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const body = new FormData();
    body.append('file', file);
    xhr.open('POST', '/api/packs');
    for (const [name, value] of Object.entries(hostKeyHeaders())) xhr.setRequestHeader(name, value);
    xhr.upload.addEventListener('progress', (event) => {
      if (event.lengthComputable) onProgress(event.loaded / event.total);
    });
    xhr.addEventListener('load', () => {
      /** @type {PackInfo & Partial<ErrorResp>} */
      let data;
      try {
        data = JSON.parse(xhr.responseText);
      } catch {
        data = /** @type {PackInfo & Partial<ErrorResp>} */ ({});
      }
      if (xhr.status === 200) resolve(data);
      else reject(new Error(data.error || (xhr.status === 429 ? statusText(429) : 'Не удалось загрузить пакет')));
    });
    xhr.addEventListener('error', () => reject(new Error('Сеть недоступна')));
    xhr.send(body);
  });
}

/* ================= маршрутизация ================= */

function route() {
  clearInterval(state.homeTimer);
  closeRoom();
  const id = /^#\/room\/([\w-]+)/.exec(location.hash)?.[1];
  if (id) openRoom(id);
  else renderHome();
}
addEventListener('hashchange', route);

/* ================= главная ================= */

const ROLE_HTML = `<fieldset class="field" style="border:0;padding:0;margin:0">
            <legend class="hint" style="margin-bottom:4px">Ваша роль</legend>
            <div class="segmented">
              <label><input type="radio" name="role" value="showman" checked><span>Ведущий</span></label>
              <label><input type="radio" name="role" value="player"><span>Игрок</span></label>
            </div>
          </fieldset>`;

const HOST_KEY_HTML = `<form class="form" data-form="hostKey" id="hostKeyForm" hidden>
          <label class="field"><span>Ключ хозяина</span>
            <input class="input" id="hostKey" type="password" autocomplete="off" autocapitalize="off" spellcheck="false">
          </label>
          <p class="hint">Он показан в окне, где запущен сервер. Чтобы играть, ключ не нужен: откройте ссылку-приглашение.</p>
          <button class="btn" type="submit">Продолжить</button>
        </form>`;

function renderHome() {
  document.title = 'Свояк — сетевая «Своя игра»';
  app.innerHTML = `
  <div class="home">
    <header class="home-head">
      <h1 class="wordmark">СВОЯК<small>Сетевая викторина по пакетам вопросов .siq — для ведущего и до 12 игроков</small></h1>
      <label class="field"><span>Ваше имя</span>
        <input class="input" id="userName" maxlength="32" autocomplete="nickname" placeholder="Как вас называть" value="${esc(store.name)}">
      </label>
    </header>
    <div class="home-grid">
      <section class="card" aria-labelledby="create-h">
        <h2 id="create-h">Создать игру</h2>
        ${HOST_KEY_HTML}
        <form class="form" data-form="create" id="createForm" hidden>
          <label class="field"><span>Название комнаты</span>
            <input class="input" name="roomName" maxlength="60" placeholder="Пятничная игра">
          </label>
          <label class="field"><span>Пакет вопросов</span>
            <select class="input" id="packSelect" name="packId"><option value="">Загрузка списка…</option></select>
          </label>
          <label class="field"><span>…или загрузите свой файл .siq</span>
            <input class="input" type="file" id="packFile" accept=".siq">
          </label>
          <div class="upload-progress" hidden id="uploadProgress"><div></div></div>
          <div class="grid-2">
            <label class="field"><span>Игроков</span>
              <input class="input" type="number" inputmode="numeric" name="maxPlayers" min="1" max="12" value="3">
            </label>
            <label class="field"><span>Пароль (необязательно)</span>
              <input class="input" type="text" name="password" maxlength="40" autocomplete="off">
            </label>
          </div>
          ${ROLE_HTML}
          ${timersFormHtml()}
          <button class="btn primary" type="submit" id="createBtn">Создать комнату</button>
        </form>
      </section>
      <section class="card" aria-labelledby="rooms-h">
        <div class="row" style="justify-content:space-between">
          <h2 id="rooms-h">Открытые игры</h2>
          <button class="btn small ghost" data-ui="refreshRooms">Обновить</button>
        </div>
        <div class="room-list" id="roomList"><p class="empty">Загрузка…</p></div>
      </section>
    </div>
  </div>`;
  const input = get('#userName', HTMLInputElement);
  input.addEventListener('change', () => {
    store.name = input.value.trim();
  });
  get('#timerPresets', HTMLElement).addEventListener('change', showTimers);
  loadTimers();
  loadHost();
  state.homeTimer = setInterval(() => {
    if (!isLocked()) loadRooms();
  }, 4000);
}

/* ---------- ключ хозяина ---------- */

const isLocked = () => state.isKeyRequired && !store.hostKey;

/** Узнаёт, нужен ли ключ, и открывает форму ключа или создания игры. */
async function loadHost() {
  try {
    /** @type {HostResp} */
    const host = await api('GET', '/api/host');
    state.isKeyRequired = host.keyRequired;
  } catch {
    // Нет связи: об этом скажут списки. Если ключ всё же нужен, его отсутствие заметит сервер.
  }
  showHome();
}

function showHome() {
  const keyForm = find('#hostKeyForm', HTMLElement);
  if (!keyForm) return; // уже ушли с главной
  keyForm.hidden = !isLocked();
  get('#createForm', HTMLElement).hidden = isLocked();
  if (isLocked()) {
    get('#roomList', HTMLElement).innerHTML =
      '<p class="empty">Чтобы войти в игру, откройте ссылку-приглашение. Список игр виден только с ключом хозяина.</p>';
    return;
  }
  loadPacks();
  loadRooms();
}

/** Ключ не подошёл, например сервер перезапустили с новым: спрашиваем снова. */
function forgetHostKey() {
  store.hostKey = '';
  state.isKeyRequired = true;
  showHome();
}

async function enterHostKey() {
  const input = get('#hostKey', HTMLInputElement);
  const key = input.value.trim();
  if (!/^[!-~]+$/.test(key)) {
    toast('Введите ключ: латинские буквы, цифры и знаки без пробелов');
    return;
  }
  store.hostKey = key;
  try {
    await api('POST', '/api/host', { isHost: true });
  } catch (error) {
    store.hostKey = '';
    toast(errorText(error));
    return;
  }
  input.value = '';
  showHome();
}

/* ---------- таймеры новой комнаты ---------- */

/** @type {[TimerPreset, string][]} */
const TIMER_PRESETS = [
  ['fast', 'Быстро'],
  ['normal', 'Обычно'],
  ['slow', 'Медленно'],
  ['custom', 'Свои'],
];

/** @type {[keyof TimerValues, string][]} */
const TIMER_FIELDS = [
  ['button', 'Нажать кнопку'],
  ['answer', 'Устный ответ'],
  ['answerShow', 'Показ ответа'],
  ['written', 'Письменный ответ'],
  ['finalStake', 'Ставка в финале'],
  ['final', 'Ответ в финале'],
];

function timersFormHtml() {
  const presets = TIMER_PRESETS.map(
    ([value, label]) =>
      `<label><input type="radio" name="timers" value="${value}" ${value === 'normal' ? 'checked' : ''} ${value === 'custom' ? 'disabled' : ''}><span>${label}</span></label>`,
  );
  return `<fieldset class="field" style="border:0;padding:0;margin:0" id="timerPresets">
            <legend class="hint" style="margin-bottom:4px">Таймеры</legend>
            <div class="segmented timers">${presets.join('')}</div>
            <p class="hint" id="timersHint"></p>
            <fieldset class="timer-fields" id="timerFields" aria-label="Свои таймеры, секунды" hidden disabled></fieldset>
            <label class="check"><input type="checkbox" name="manualAnswer"><span>Ведущий сам решает, когда время на устный ответ вышло<small class="hint">Таймер виден, но ответ не закрывает</small></span></label>
          </fieldset>`;
}

async function loadTimers() {
  /** @type {TimerOptions} */
  let options;
  try {
    options = await api('GET', '/api/timers');
  } catch {
    return; // готовые наборы сервер знает и без подсказок
  }
  state.timerOptions = options;
  const fields = find('#timerFields', HTMLElement);
  if (!fields) return;
  const { presets, min, max } = options;
  const normal = need(presets.find((p) => p.preset === 'normal')).values;
  fields.innerHTML = TIMER_FIELDS.map(
    ([name, label]) => `<label class="field"><span>${label}, с <small>(${min[name]}–${max[name]})</small></span>
        <input class="input" type="number" inputmode="numeric" name="timer-${name}" required min="${min[name]}" max="${max[name]}" value="${normal[name]}"></label>`,
  ).join('');
  get('input[value="custom"]', HTMLInputElement).disabled = false;
  showTimers();
}

/** Показывает длительности выбранного набора или поля для своих. */
function showTimers() {
  const chosen = find('input[name="timers"]:checked', HTMLInputElement)?.value;
  const fields = get('#timerFields', HTMLFieldSetElement);
  fields.hidden = chosen !== 'custom';
  fields.disabled = fields.hidden; // скрытые поля не должны мешать отправке формы
  const values = state.timerOptions?.presets.find((p) => p.preset === chosen)?.values;
  get('#timersHint', HTMLElement).textContent = values
    ? TIMER_FIELDS.map(([name, label]) => `${label.toLowerCase()} — ${values[name]} с`).join(', ')
    : '';
}

/**
 * @param {FormData} data
 * @returns {TimerSettings}
 */
function timerSettings(data) {
  const preset = /** @type {TimerPreset} */ (formText(data, 'timers') || 'normal');
  const settings = { preset, manualAnswer: data.has('manualAnswer') };
  if (preset !== 'custom') return settings;
  const values = TIMER_FIELDS.map(([name]) => [name, Number(formText(data, `timer-${name}`))]);
  return { ...settings, custom: /** @type {TimerValues} */ (Object.fromEntries(values)) };
}

async function loadPacks() {
  const select = get('#packSelect', HTMLSelectElement);
  try {
    /** @type {PackInfo[]} */
    const packs = await api('GET', '/api/packs', { isHost: true });
    const options = packs
      .filter((p) => !p.error)
      .map((p) => `<option value="${esc(p.id)}">${esc(p.name)} — ${p.rounds} раунд., ${p.questions} вопр.</option>`);
    select.innerHTML = options.join('') || '<option value="">Нет пакетов — загрузите .siq</option>';
  } catch (error) {
    select.innerHTML = '<option value="">Не удалось получить список</option>';
    if (error instanceof HostKeyError) forgetHostKey();
  }
}

/** @param {RoomInfo} room */
function joinButtonsHtml(room) {
  const id = esc(room.id);
  if (store.token(room.id)) return `<a class="btn primary small" href="#/room/${id}">Вернуться в игру</a>`;
  const isFull = room.players >= room.maxPlayers;
  return `<button class="btn primary small" data-ui="join" data-id="${id}" data-role="player" ${isFull ? 'disabled' : ''}>Играть</button>
               ${room.hasShowman ? '' : `<button class="btn small" data-ui="join" data-id="${id}" data-role="showman">Вести</button>`}
               <button class="btn small ghost" data-ui="join" data-id="${id}" data-role="viewer">Смотреть</button>`;
}

/** @type {Partial<Record<Phase, string>>} */
const IDLE_PHASES = { lobby: 'Набор игроков', gameOver: 'Игра окончена' };

/** @param {RoomInfo} room */
function roomItemHtml(room) {
  const idle = IDLE_PHASES[room.phase];
  return `
      <article class="room-item">
        <div>
          <div class="title">${esc(room.name)}</div>
          <div class="meta">${esc(room.packName)}</div>
        </div>
        <div class="row">
          <span class="badge ${idle ? '' : 'live'}">${idle ?? 'Идёт игра'}</span>
          <span class="badge">Игроки ${room.players}/${room.maxPlayers}</span>
          <span class="badge">${room.hasShowman ? 'Ведущий есть' : 'Нет ведущего'}</span>
          ${room.hasPassword ? '<span class="badge">С паролем</span>' : ''}
        </div>
        <div class="row">
          ${joinButtonsHtml(room)}
        </div>
      </article>`;
}

async function loadRooms() {
  const list = find('#roomList', HTMLElement);
  if (!list) return;
  try {
    /** @type {RoomInfo[]} */
    const rooms = await api('GET', '/api/rooms', { isHost: true });
    state.rooms = new Map(rooms.map((r) => [r.id, r]));
    list.innerHTML =
      rooms.map((r) => roomItemHtml(r)).join('') ||
      '<p class="empty">Пока никто не играет. Создайте первую комнату.</p>';
  } catch (error) {
    list.innerHTML = `<p class="empty">${esc(errorText(error))}</p>`;
    if (error instanceof HostKeyError) forgetHostKey();
  }
}

/** Имя пользователя; пустая строка, если он его не ввёл. */
function requireName() {
  const input = find('#userName', HTMLInputElement);
  const name = (input ? input.value : store.name).trim();
  if (name) {
    store.name = name;
  } else {
    toast('Сначала введите имя');
    input?.focus();
  }
  return name;
}

/**
 * Загружает выбранный файл и показывает ход загрузки.
 * @param {File} file
 * @param {HTMLButtonElement} button
 */
async function uploadPack(file, button) {
  const bar = get('#uploadProgress', HTMLElement);
  const fill = get('div', HTMLElement, bar);
  bar.hidden = false;
  button.textContent = 'Загружаю пакет…';
  const info = await upload(file, (part) => {
    fill.style.width = `${Math.round(part * 100)}%`;
  });
  return info.id;
}

/** @param {HTMLFormElement} form */
async function createRoom(form) {
  const name = requireName();
  if (!name) return;
  const data = new FormData(form);
  const button = get('#createBtn', HTMLButtonElement);
  button.disabled = true;
  try {
    // Сначала ключ, потом файл: иначе об ошибке узнали бы после долгой загрузки.
    if (state.isKeyRequired) await api('POST', '/api/host', { isHost: true });
    const file = get('#packFile', HTMLInputElement).files?.[0];
    const packId = file ? await uploadPack(file, button) : formText(data, 'packId');
    if (!packId) throw new Error('Выберите или загрузите пакет');
    /** @type {JoinResp} */
    const joined = await api('POST', '/api/rooms', {
      isHost: true,
      body: {
        userName: name,
        roomName: formText(data, 'roomName'),
        password: formText(data, 'password'),
        packId,
        maxPlayers: Number(formText(data, 'maxPlayers')) || 3,
        role: formRole(data),
        timers: timerSettings(data),
      },
    });
    store.setToken(joined.roomId, joined.token);
    location.hash = `#/room/${joined.roomId}`;
  } catch (error) {
    toast(errorText(error));
    button.disabled = false;
    button.textContent = 'Создать комнату';
    if (error instanceof HostKeyError) forgetHostKey();
  }
}

/**
 * @param {string} id
 * @param {JoinReq} request
 */
async function joinRoom(id, request) {
  try {
    /** @type {JoinResp} */
    const joined = await api('POST', `/api/rooms/${id}/join`, { body: request });
    store.setToken(id, joined.token);
    if (location.hash === `#/room/${id}`) route();
    else location.hash = `#/room/${id}`;
  } catch (error) {
    toast(errorText(error));
  }
}

/* ================= вход по ссылке ================= */

/** @param {string} id */
async function renderJoin(id) {
  const { visit } = state;
  /** @type {RoomResp} */
  let response;
  try {
    response = await api('GET', `/api/rooms/${id}`);
  } catch (error) {
    if (visit === state.visit) noRoom(error, id);
    return;
  }
  if (visit !== state.visit) return;
  const info = response.room;
  const hasFreeSeat = info.players < info.maxPlayers;
  document.title = `${info.name} — Свояк`;
  app.innerHTML = `
  <div class="card join-card">
    <h1 class="wordmark" style="font-size:40px">СВОЯК</h1>
    <div>
      <h2>${esc(info.name)}</h2>
      <p class="hint">${esc(info.packName)} · игроки ${info.players}/${info.maxPlayers}</p>
    </div>
    <form class="form" data-form="join" data-id="${esc(id)}">
      <label class="field"><span>Ваше имя</span>
        <input class="input" name="userName" maxlength="32" required value="${esc(store.name)}" autocomplete="nickname">
      </label>
      ${info.hasPassword ? '<label class="field"><span>Пароль комнаты</span><input class="input" name="password" type="password" required></label>' : ''}
      <fieldset class="field" style="border:0;padding:0;margin:0">
        <legend class="hint" style="margin-bottom:4px">Роль</legend>
        <div class="segmented">
          <label><input type="radio" name="role" value="player" ${hasFreeSeat ? 'checked' : 'disabled'}><span>Игрок</span></label>
          <label><input type="radio" name="role" value="showman" ${info.hasShowman ? 'disabled' : ''}><span>Ведущий</span></label>
          <label><input type="radio" name="role" value="viewer" ${hasFreeSeat ? '' : 'checked'}><span>Зритель</span></label>
        </div>
      </fieldset>
      <button class="btn primary" type="submit">Войти в комнату</button>
      <a href="#/" class="hint">← На главную</a>
    </form>
  </div>`;
}

/** @param {string} message */
function renderGone(message) {
  const reason =
    state.outage === 'stopped'
      ? 'Сервер перезапустили, а эта игра не сохранилась.'
      : 'Возможно, игра закончилась и комната удалена.';
  closeRoom();
  renderCard(message, reason);
}

/**
 * @param {string} title
 * @param {string} hint
 */
function renderCard(title, hint) {
  app.innerHTML = `
  <div class="card join-card" role="status">
    <h2>${esc(title)}</h2>
    <p class="hint">${esc(hint)}</p>
    <a class="btn primary" href="#/">На главную</a>
  </div>`;
}

/* ---------- сервер недоступен ---------- */

/** Пауза перед новой попыткой, мс: первая и самая долгая. */
const RETRY_MIN = 3000;
const RETRY_MAX = 30_000;

/** @type {Record<'stopped' | 'lost', [string, string]>} */
const OUTAGES = {
  stopped: ['Сервер остановлен', 'Когда он снова заработает, страница сама вернёт вас в игру'],
  lost: [OFFLINE_TEXT, 'Пробуем подключиться снова'],
};

/**
 * Комнату открыть не удалось: её нет или не отвечает сервер.
 * @param {unknown} error
 * @param {string} id
 * @param {string} [token]
 */
function noRoom(error, id, token) {
  if (error instanceof GoneError) renderGone(error.message);
  else retryLater('lost', id, token);
}

/**
 * Говорит, что связи нет, и пробует снова: всё реже и каждый раз в случайный момент,
 * чтобы все страницы разом не обрушились на только что запущенный сервер.
 * @param {'stopped' | 'lost'} outage
 * @param {string} id
 * @param {string} [token]
 */
function retryLater(outage, id, token) {
  const pause = Math.min(RETRY_MAX, RETRY_MIN * 2 ** state.failures) * (0.5 + Math.random() / 2);
  state.failures += 1;
  state.outage ??= outage; // остановленный сервер так и останется остановленным, пока не ответит
  clearTimeout(state.retryTimer);
  state.retryTimer = setTimeout(() => openRoom(id, token), pause);
  const [title, hint] = OUTAGES[state.outage];
  // Открытую игру не убираем: на экране могут быть итоги или начатый ответ.
  if (state.connection) {
    patch(get('#r-link', HTMLElement), `<div class="pause-sign offline"><b>${title}</b><span>${hint}</span></div>`);
  } else {
    renderCard(title, `${hint}.`);
  }
  keepAwake();
}

/* ================= игровая комната ================= */

/**
 * @param {string} id
 * @param {string} [token] чьё место занять; по умолчанию — последнего вошедшего из этого браузера
 */
async function openRoom(id, token = store.token(id)) {
  if (!token) {
    await renderJoin(id);
    return;
  }
  const { visit } = state;
  /** @type {RoomResp} */
  let info;
  try {
    info = await api('GET', `/api/rooms/${id}`, { token });
  } catch (error) {
    if (visit === state.visit) noRoom(error, id, token);
    return;
  }
  if (visit !== state.visit) return;
  if (info.clientId) {
    if (state.connection) listen(id, token, info.clientId);
    else connect(id, token, info.clientId);
    return;
  }
  closeRoom();
  if (store.token(id) === token) store.clearToken(id);
  await renderJoin(id);
}

function closeRoom() {
  state.visit += 1;
  clearTimeout(state.retryTimer);
  state.retryTimer = undefined;
  state.failures = 0;
  state.outage = undefined;
  state.connection?.events.close();
  state.connection = undefined;
  state.view = undefined;
  state.hasBuzzed = false;
  state.answer = undefined;
  state.pick = undefined;
  state.pauseChangedAt = 0;
  state.reporting = undefined;
  setFiles([], '');
  keepAwake();
}

/**
 * @param {string} id
 * @param {string} token
 * @param {string} clientId
 */
function connect(id, token, clientId) {
  app.innerHTML = `
  <div class="game">
    <header class="topbar" id="r-top"></header>
    <main class="stage-wrap">
      <div class="timer" aria-hidden="true"><div></div></div>
      <div id="r-link" role="status"></div>
      <div id="r-pause" role="status"></div>
      <div class="stage" id="r-stage"><div class="center"><p class="stage-sub">Подключение…</p></div></div>
    </main>
    <button class="more" id="r-more" data-ui="more" hidden></button>
    <section class="players" id="r-players" aria-label="Игроки"></section>
    <section class="actions" id="r-panel" aria-label="Ваши действия">
      <div class="remote" aria-hidden="true">
        <div class="remote-line"><div id="r-me"></div><div class="remote-left" id="r-left"></div></div>
        <div class="timer"><div></div></div>
      </div>
      <div class="host-controls" id="r-host"></div>
      <div class="vote" id="r-vote"></div>
      <div class="actions-body" id="r-actions"></div>
    </section>
    <aside class="side" aria-label="Ведущий и чат">
      <div class="side-head" id="r-side"></div>
      <div class="feed" id="r-feed" aria-live="polite"></div>
      <form class="chat-form" data-form="chat">
        <label class="sr-only" for="chatInput">Сообщение в чат</label>
        <input class="input" id="chatInput" maxlength="500" placeholder="Сообщение…" autocomplete="off">
        <button class="btn" type="submit" aria-label="Отправить сообщение">↵</button>
      </form>
    </aside>
  </div>`;
  frameSize.disconnect();
  for (const selector of [...FRAME.keys(), '#r-stage']) frameSize.observe(get(selector, HTMLElement));
  frameSize.observe(document.documentElement);

  listen(id, token, clientId);
}

/**
 * Открывает поток состояния. Экран не перерисовывает: введённое в поля остаётся.
 * @param {string} id
 * @param {string} token
 * @param {string} clientId
 */
function listen(id, token, clientId) {
  // Токен потоку передаёт cookie, которую поставил ответ на запрос комнаты. У каждого
  // участника она своя, поэтому вкладка и после обрыва связи вернётся за своего игрока.
  state.connection?.events.close();
  if (state.answer?.status === 'accepted') state.answer.status = 'checking';
  const events = new EventSource(`/api/rooms/${id}/events?client=${encodeURIComponent(clientId)}`);
  state.connection = { id, token, clientId, events };
  let breaks = 0;
  events.addEventListener('message', (event) => {
    breaks = 0;
    state.failures = 0;
    state.outage = undefined;
    patch(get('#r-link', HTMLElement), '');
    /** @type {View} */
    const view = JSON.parse(event.data);
    const isNewPhase = state.view?.phase !== view.phase;
    if ((state.view?.paused ?? false) !== view.paused) state.pauseChangedAt = Date.now();
    noticeAnswer(view);
    if (view.phase !== 'choose' || view.timerId !== state.pick?.timer) state.pick = undefined;
    state.view = view;
    state.clockOffset = view.serverNow - Date.now();
    renderRoom(view);
    if (isNewPhase) showStage();
    noticeBuzz(view);
    keepAwake();
  });
  // Сервер прощается, когда его останавливают.
  events.addEventListener('stop', () => {
    events.close();
    retryLater('stopped', id, token);
  });
  events.addEventListener('error', () => {
    if (state.connection?.events !== events) return;
    if (events.readyState === EventSource.CLOSED) {
      // Сервер отказал. Сразу спрашиваем почему, но один раз: дальше с паузами.
      if (state.failures > 0) {
        retryLater('lost', id, token);
      } else {
        state.failures = 1;
        openRoom(id, token);
      }
      return;
    }
    // Короткий обрыв браузер чинит сам. Не вышло с первого раза — он повторял бы
    // вечно, молча и у всех одинаково часто, поэтому дальше пробуем сами.
    breaks += 1;
    if (breaks < 2) return;
    events.close();
    retryLater('lost', id, token);
  });
}

// Ушедшую страницу браузер может заморозить ради кнопки «Назад» вместе с открытым
// потоком, и участник ещё долго числился бы в сети. Поток закрываем сами, а если
// страницу вернули — подключаемся заново. Экран при этом остаётся: в поле может быть начатый ответ.
addEventListener('pagehide', () => state.connection?.events.close());
addEventListener('pageshow', (event) => {
  if (!event.persisted || !state.connection) return;
  const { id, token } = state.connection;
  openRoom(id, token);
});

/** Сколько страница должна быть скрыта, чтобы не верить открытому потоку, мс. */
const LONG_HIDDEN = 10_000;

// Телефон во сне рвёт соединение молча: поток выглядит открытым, но ничего не
// приносит. Проснулись — открываем новый, не дожидаясь, пока это заметит браузер.
document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'hidden') {
    state.hiddenAt = Date.now();
    presses.clear();
    return;
  }
  const { connection } = state;
  if (!connection || state.outage) return; // без связи новая попытка уже назначена
  const { id, token, clientId, events } = connection;
  if (events.readyState !== EventSource.OPEN || Date.now() - state.hiddenAt > LONG_HIDDEN) {
    events.close();
    listen(id, token, clientId);
  }
  keepAwake();
});

/**
 * Отправляет действие; отказ и обрыв связи — исключение.
 * @param {Action} action
 */
async function perform(action) {
  if (state.outage) throw new Error(OUTAGES[state.outage][0]);
  const { id, token } = need(state.connection);
  await api('POST', `/api/rooms/${id}/action`, { body: action, token });
}

/**
 * @param {Action} action
 * @returns {Promise<boolean>} принял ли сервер действие
 */
async function send(action) {
  if (!state.connection) return false;
  try {
    await perform(action);
    return true;
  } catch (error) {
    toast(errorText(error));
    return false;
  }
}

/* ---------- возможности телефона: есть не везде, игра идёт и без них ---------- */

const wake = {
  /** @type {WakeLockSentinel | undefined} */
  lock: undefined,
  isPending: false,
};

/** Экран нужен, пока открыта комната и игра не закончена. */
const isScreenNeeded = () =>
  document.visibilityState === 'visible' &&
  !!state.connection &&
  !state.outage &&
  !!state.view &&
  state.view.phase !== 'gameOver';

/**
 * Не даёт экрану погаснуть. Скрытая страница блокировку теряет, поэтому функцию
 * зовут и при возвращении. Без HTTPS и в старых браузерах блокировки нет.
 */
async function keepAwake() {
  if (!isScreenNeeded()) {
    const { lock } = wake;
    wake.lock = undefined;
    try {
      await lock?.release();
    } catch {
      // Браузер уже отпустил экран сам.
    }
    return;
  }
  const wakeLock = /** @type {WakeLock | undefined} */ (navigator.wakeLock);
  if (!wakeLock || wake.isPending || wake.lock?.released === false) return;
  wake.isPending = true;
  try {
    wake.lock = await wakeLock.request('screen');
  } catch {
    // Отказ (например, режим энергосбережения): попробуем при следующем обновлении.
  }
  wake.isPending = false;
  if (!isScreenNeeded()) keepAwake(); // пока ждали, из комнаты вышли
}

/** Панели браузера тоже меняют видимую высоту, но меньше, чем клавиатура, px. */
const MIN_KEYBOARD = 100;

/**
 * Поднимает «пульт» над клавиатурой там, где она ложится поверх страницы (iOS).
 * Если страница сжимается сама, перекрытия нет и ничего не меняется.
 */
function liftAboveKeyboard() {
  const viewport = need(visualViewport);
  const { clientHeight, style } = document.documentElement;
  const covered = Math.round(clientHeight - viewport.height - viewport.offsetTop);
  const isTyping = document.activeElement instanceof HTMLInputElement;
  const isKeyboard = isTyping && viewport.scale === 1 && covered >= MIN_KEYBOARD;
  style.setProperty('--keyboard', isKeyboard ? `${covered}px` : '0px');
  placeToasts();
}
visualViewport?.addEventListener('resize', liftAboveKeyboard);
visualViewport?.addEventListener('scroll', liftAboveKeyboard);

/** Что занимает экран телефона кроме окна вопроса: шапка и панель действий. */
const FRAME = new Map([
  ['#r-top', '--top'],
  ['#r-panel', '--panel'],
]);

/**
 * На узком экране страница листается, и сама сетка не знает, сколько места осталось окну
 * вопроса над прилипшей панелью. Сообщаем CSS высоту того, что его занимает.
 */
const frameSize = new ResizeObserver(() => {
  for (const [selector, name] of FRAME) {
    const element = find(selector, HTMLElement);
    if (element) document.documentElement.style.setProperty(name, `${element.offsetHeight}px`);
  }
  noticeThemes();
});

/** Где сейчас темы, которые выбирают: табло или список финала. */
const themesShown = {
  place: '',
  /** Когда они последний раз появились или сдвинулись под указателем. */
  movedAt: 0,
  /** @type {ReturnType<typeof setTimeout> | undefined} */
  readyTimer: undefined,
};

/** Сколько после сдвига не принимать щелчок по теме или цене: целились ещё в прежнее место, мс. */
const AIM_TIME = 400;

/**
 * Замечает, что темы появились или сдвинулись (пауза, карточки игроков, размер окна), и говорит,
 * если видны не все. Прокрутка сдвигом не считается: листает сам игрок.
 */
function noticeThemes() {
  const themes = find('.board, .final-themes', HTMLElement);
  const stage = find('#r-stage', HTMLElement);
  const more = find('#r-more', HTMLElement);
  if (!stage || !more) return;
  const { offsetTop = 0, offsetWidth = 0, offsetHeight = 0 } = themes ?? {};
  const place = themes ? [offsetTop, offsetWidth, offsetHeight, stage.clientHeight].join(' ') : '';
  if (place !== themesShown.place) {
    Object.assign(themesShown, { place, movedAt: Date.now() });
    // Пока щелчки не считаются, темы выглядят не готовыми.
    stage.classList.toggle('unready', !!themes);
    clearTimeout(themesShown.readyTimer);
    themesShown.readyTimer = setTimeout(() => stage.classList.toggle('unready', false), AIM_TIME);
  }
  more.hidden = !themes || !isThemesCut(stage, more);
  const text = more.hidden ? '' : WAYS[hiddenWay(stage, more)];
  if (more.textContent !== text) more.textContent = text;
  placeToasts();
}

/** На узком экране листается вся страница, и полоса-подсказка к ней прилипает. @param {HTMLElement} more */
const isPageScrolled = (more) => getComputedStyle(more).position === 'sticky';

/**
 * Не помещаются ли темы на экран. Ответ не зависит ни от прокрутки, ни от того, стоит ли уже полоса-подсказка:
 * место, которое она заняла, считается свободным. Иначе она мигала бы или заставляла листать то, что помещалось.
 * @param {HTMLElement} stage
 * @param {HTMLElement} more
 */
function isThemesCut(stage, more) {
  const { clientLeft, offsetWidth, scrollWidth, scrollTop } = stage;
  if (scrollWidth > offsetWidth - clientLeft * 2 + 1) return true;
  const frame = stage.getBoundingClientRect();
  if (!isPageScrolled(more)) return themesEnd(stage) + scrollTop > frame.bottom + more.offsetHeight + 1;
  const panel = get('#r-panel', HTMLElement).getBoundingClientRect();
  // Панель под табло или, на телефоне набок, сбоку от него.
  const edge = innerHeight - (panel.left < frame.right ? panel.height : 0);
  return themesEnd(stage) + scrollY > edge + 1;
}

/** @param {HTMLElement} stage */
const themesEnd = (stage) => stage.lastElementChild?.getBoundingClientRect().bottom ?? 0;

/** Что написано на полосе-подсказке. */
const WAYS = { down: 'Ниже ещё темы ↓', right: 'Правее ещё цены →', start: 'Вернуться к началу' };

/**
 * Куда листать, чтобы увидеть остальное: вниз, потом вправо, а с самого конца — к началу.
 * @param {HTMLElement} stage
 * @param {HTMLElement} more
 * @returns {keyof typeof WAYS}
 */
function hiddenWay(stage, more) {
  const isBelow = isPageScrolled(more)
    ? themesEnd(stage) > more.getBoundingClientRect().top + 2
    : stage.scrollHeight - stage.scrollTop - stage.clientHeight > 2;
  if (isBelow) return 'down';
  return stage.scrollWidth - stage.scrollLeft - stage.clientWidth > 2 ? 'right' : 'start';
}
// Листается либо само табло, либо вся страница.
// eslint-disable-next-line unicorn/prefer-observer-apis -- край задаёт панель, её высота меняется, и IntersectionObserver пришлось бы каждый раз создавать заново
document.addEventListener('scroll', noticeThemes, { capture: true, passive: true });

/**
 * Листает туда, куда зовёт полоса-подсказка. Шаг меньше экрана, чтобы не пропустить клетку на краю. Вправо — сразу
 * с верхней темы: снизу начало следующих столбцов так и осталось бы не показанным.
 */
function showMoreThemes() {
  const stage = get('#r-stage', HTMLElement);
  const more = get('#r-more', HTMLElement);
  const way = hiddenWay(stage, more);
  const isPage = isPageScrolled(more);
  const pane = isPage ? document.documentElement : stage;
  if (way === 'down') {
    pane.scrollBy({ top: (isPage ? more.getBoundingClientRect().top : stage.clientHeight) * 0.6 });
    return;
  }
  pane.scrollTo({ top: 0 });
  stage.scrollTo({ top: 0, left: way === 'right' ? stage.scrollLeft + stage.clientWidth * 0.6 : 0 });
}

/**
 * Щелчок по теме или цене, которая только что оказалась под указателем. С клавиатуры (detail 0) не промахнуться.
 * @param {MouseEvent} event
 * @param {Action['type']} type
 */
function isMissedThemes({ detail }, type) {
  if (detail === 0 || (type !== 'pick' && type !== 'removeTheme')) return false;
  noticeThemes();
  return Date.now() - themesShown.movedAt < AIM_TIME;
}

/**
 * Выбирает вопрос. Повторные щелчки, пока он отправляется и открывается, не считаются, но и не дольше SAY_WAIT:
 * зависший запрос не должен отнять ход.
 * @param {Action} action
 */
async function pickQuestion(action) {
  if (state.pick) return;
  const pick = { timer: need(state.view).timerId };
  state.pick = pick;
  const free = () => {
    if (state.pick === pick) state.pick = undefined;
  };
  const release = setTimeout(free, SAY_WAIT);
  try {
    await perform(action);
    setTimeout(free, SAY_WAIT); // принят: осталось дождаться состояния с вопросом
  } catch (error) {
    // Вопрос уже открыт или его выбирают снова: неудача этой попытки ничего не значит.
    if (!state.view?.question && (!state.pick || state.pick === pick)) toast(errorText(error));
    free();
  } finally {
    clearTimeout(release);
  }
}

/** @param {number | number[]} pattern */
function vibrate(pattern) {
  // В Safari вибрации нет, хотя типы DOM обещают её всегда.
  /** @type {{ vibrate?: Navigator['vibrate'] }} */ (navigator).vibrate?.(pattern);
}

/** Нажатие игровой кнопки: касание, клавиша или программа чтения с экрана. */
async function buzz() {
  if (state.view?.paused || state.view?.loading) return;
  const isEarly = !state.view?.question?.buttonsOpen;
  state.hasBuzzed = true;
  const isAccepted = await send({ type: 'buzz' });
  if (isAccepted) return;
  state.hasBuzzed = false;
  if (isEarly) vibrate([60, 60, 60]);
}

/**
 * Вибрирует, если нажатие оказалось первым.
 * @param {View} view
 */
function noticeBuzz({ me, question }) {
  const answerer = question?.answerer ?? -1;
  if (state.hasBuzzed && answerer >= 0 && answerer === me.seat) vibrate(120);
  if (!question || answerer >= 0) state.hasBuzzed = false;
}

/**
 * Проигрыватели вопросов. Они одни на всю игру: iOS разрешает звук не странице,
 * а элементу, который запустили жестом, и новый на каждый вопрос снова бы молчал.
 */
const mediaPlayers = {
  audio: document.createElement('audio'),
  video: document.createElement('video'),
};

/**
 * Медиа, которое стоит из-за паузы и продолжится вместе с игрой.
 * @type {Set<HTMLMediaElement>}
 */
const heldMedia = new Set();

/**
 * Медиа, которое браузер не дал запустить без жеста.
 * @type {Set<HTMLMediaElement>}
 */
const blockedMedia = new Set();

/** @param {HTMLMediaElement} element */
function hold(element) {
  heldMedia.add(element);
  element.pause();
}

/** @param {HTMLMediaElement} element */
async function play(element) {
  try {
    const started = element.play();
    // Запуск нужен и на паузе: им жест разрешает звук этому элементу.
    if (state.view?.paused) hold(element);
    await started;
    // Видео без звука браузер играет и до жеста: это ещё не разрешение.
    if (!element.muted) noteSound(true);
  } catch (error) {
    // Остальные ошибки — не запрет: запуск прервала пауза или файл не загрузился.
    if (!(error instanceof DOMException) || error.name !== 'NotAllowedError') return;
    blockedMedia.add(element);
    noteSound(false);
  }
}

/**
 * Останавливает медиа вопроса на паузе и продолжает с того же места после неё.
 * Что игрок остановил сам, остаётся остановленным.
 * @param {HTMLElement} stage
 * @param {boolean} isPaused
 */
function syncMedia(stage, isPaused) {
  if (isPaused) {
    for (const element of stage.querySelectorAll('audio, video')) {
      if (element instanceof HTMLMediaElement && !element.paused && !element.ended) hold(element);
    }
    return;
  }
  for (const element of heldMedia) play(element);
  heldMedia.clear();
}

// На паузе вопрос стоит у всех: кнопка проигрывателя сработает, когда игра продолжится.
document.addEventListener(
  'play',
  ({ target }) => {
    if (state.view?.paused && target instanceof HTMLMediaElement) hold(target);
  },
  { capture: true },
);

/** @param {HTMLMediaElement} element */
function unload(element) {
  if (!element.hasAttribute('src')) return;
  element.removeAttribute('src');
  element.load(); // без этого файл остаётся открытым
}

/* ---------- файлы вопроса: картинки, звук и видео ---------- */

/**
 * Файл вопроса. failed — сами больше не пробуем, missing — его нет в пакете, и пробовать нечего.
 * @typedef {{
 *   kind: 'image' | 'audio' | 'video', url: string, element: HTMLElement,
 *   status: 'loading' | 'ready' | 'failed' | 'missing', attempts: number,
 *   retryTimer?: ReturnType<typeof setTimeout> | undefined,
 * }} QuestionFile
 */

/** Файлы того, что сейчас на табло; key — что это за файлы, isStarted — звук и видео уже запускали. */
const files = { key: '', isStarted: false, list: /** @type {QuestionFile[]} */ ([]) };

/** Паузы перед новыми попытками загрузить файл, мс. */
const FILE_RETRIES = [1000, 2000, 4000];

/** @param {Content} item */
const isFile = ({ kind }) => ['image', 'audio', 'video'].includes(kind);

/** Какие файлы нужны на этом экране. @param {View} view */
function filesOf({ phase, question }) {
  if (!question) return [];
  if (phase === 'answer') return (question.answerContent ?? []).filter((item) => isFile(item));
  return phase === 'question' || phase === 'written' ? question.content.filter((item) => isFile(item)) : [];
}

/** Начинает загрузку файлов, как только они стали другими. @param {View} view */
function syncFiles(view) {
  const wanted = filesOf(view);
  const stage = view.phase === 'answer' ? 'answer' : 'question';
  const key = wanted.length > 0 ? JSON.stringify([stage, wanted.map(({ kind, url }) => [kind, url])]) : '';
  if (key !== files.key) setFiles(wanted, key);
}

/**
 * @param {Content[]} wanted
 * @param {string} key
 */
function setFiles(wanted, key) {
  for (const file of files.list) {
    clearTimeout(file.retryTimer);
    if (file.element instanceof HTMLMediaElement) unload(file.element);
    else file.element.removeAttribute('src'); // картинка прошлого вопроса не должна занимать канал
  }
  heldMedia.clear();
  blockedMedia.clear();
  Object.assign(files, { key, isStarted: false, list: [] });
  for (const { kind, url = '' } of wanted) {
    files.list.push(openFile(/** @type {QuestionFile['kind']} */ (kind), url));
  }
}

/**
 * Первые аудио и видео играют общие проигрыватели, остальным нужны свои.
 * @param {QuestionFile['kind']} kind
 * @param {string} url
 * @returns {QuestionFile}
 */
function openFile(kind, url) {
  /** @type {QuestionFile} */
  const file = { kind, url, element: fileElement(kind), status: url ? 'loading' : 'missing', attempts: 0 };
  if (url) requestFile(file);
  return file;
}

/** @param {QuestionFile['kind']} kind */
function fileElement(kind) {
  if (kind === 'image') {
    const image = document.createElement('img');
    image.className = 'q-media';
    image.alt = 'Изображение к вопросу';
    image.addEventListener('load', () => settleFile(image, 'ready'));
    image.addEventListener('error', () => settleFile(image, 'failed'));
    return image;
  }
  const isFirst = files.list.every((file) => file.kind !== kind);
  return isFirst ? mediaPlayers[kind] : preparePlayer(document.createElement(kind));
}

/**
 * Звуку и видео хватает того, что можно начать играть: весь файл ждать незачем.
 * suspend — браузер дальше сам не грузит: бережёт трафик или ждёт жеста. Ждать от него больше нечего.
 * @template {HTMLMediaElement} T
 * @param {T} player
 * @returns {T}
 */
function preparePlayer(player) {
  player.className = player instanceof HTMLVideoElement ? 'q-media' : 'q-audio';
  player.controls = true;
  player.preload = 'auto';
  player.muted = !state.isSoundWanted;
  // Звук выключили или включили кнопкой самого проигрывателя: переключатель говорит то же.
  player.addEventListener('volumechange', () => {
    if (player.muted === state.isSoundWanted) setSound(!player.muted);
  });
  if (player instanceof HTMLVideoElement) player.playsInline = true;
  for (const event of ['canplay', 'suspend']) {
    player.addEventListener(event, () => {
      // Проигрыватель общий: событие могло остаться от прежнего файла, а состояние у него уже новое.
      const { readyState, networkState } = player;
      const isPlayable = readyState >= HTMLMediaElement.HAVE_FUTURE_DATA;
      if (isPlayable || networkState === HTMLMediaElement.NETWORK_IDLE) settleFile(player, 'ready');
    });
  }
  player.addEventListener('error', () => {
    if (player.error) settleFile(player, 'failed');
  });
  return player;
}
for (const player of Object.values(mediaPlayers)) preparePlayer(player);

/** @param {QuestionFile} file */
function requestFile(file) {
  file.status = 'loading';
  file.attempts += 1;
  const element = /** @type {HTMLImageElement | HTMLMediaElement} */ (file.element);
  element.removeAttribute('src'); // тот же адрес после ошибки иначе могут и не запросить
  element.src = file.url;
  if (files.isStarted && element instanceof HTMLMediaElement) play(element);
}

/**
 * Файл загрузился или нет. Неудачу сначала исправляем сами, и только потом о ней говорим.
 * @param {HTMLElement} element
 * @param {'ready' | 'failed'} result
 */
function settleFile(element, result) {
  const file = files.list.find((other) => other.element === element);
  if (!file || !element.hasAttribute('src')) return;
  if (result === 'ready') {
    if (file.status !== 'loading') return;
    file.status = 'ready';
  } else {
    clearTimeout(file.retryTimer);
    const pause = FILE_RETRIES[file.attempts - 1];
    file.status = pause === undefined ? 'failed' : 'loading';
    if (pause !== undefined) file.retryTimer = setTimeout(requestFile, pause, file);
  }
  if (state.view) renderFiles(state.view);
  reportReady();
}

/** Кнопка «Повторить». */
function retryFiles() {
  for (const file of files.list) {
    if (file.status !== 'failed') continue;
    file.attempts = 0;
    requestFile(file);
  }
  if (state.view) renderFiles(state.view);
}

/** Ставит файлы на их места в новой разметке. @param {HTMLElement} stage */
function placeFiles(stage) {
  for (const slot of stage.querySelectorAll('[data-file]')) {
    const file = slot instanceof HTMLElement ? files.list[Number(slot.dataset['file'])] : undefined;
    if (file) slot.replaceWith(file.element);
  }
}

/** Отсчёт пошёл: вопрос виден, звук и видео играют. */
function startFiles() {
  if (files.isStarted) return;
  files.isStarted = true;
  for (const { element, url } of files.list) if (url && element instanceof HTMLMediaElement) play(element);
}

/** Как сказать о файле: [ещё грузится, не загрузился]. */
const FILE_TEXT = {
  image: ['Картинка ещё загружается…', 'Картинка не загрузилась'],
  audio: ['Звук ещё загружается…', 'Звук не загрузился'],
  video: ['Видео ещё загружается…', 'Видео не загрузилось'],
};

/** Что у нас с файлами: одна строка о каждом виде бед и «Повторить», если есть что. */
function filesHtml() {
  const lines = new Set();
  for (const { kind, status: now } of files.list) {
    if (now === 'missing') lines.add('Файла этого вопроса нет в пакете');
    else if (now !== 'ready') lines.add(FILE_TEXT[kind][now === 'loading' ? 0 : 1]);
  }
  const retry = files.list.some((file) => file.status === 'failed')
    ? ' <button class="btn small" data-ui="retryFiles" id="retryFiles">Повторить</button>'
    : '';
  return [...lines].map((line) => `<span>${line}</span>`).join(' ') + retry;
}

/** Сколько имён назвать, прежде чем написать «и ещё». */
const MAX_WAITING = 2;
/** Имя длиннее этого сокращаем: место нужно и для «Повторить». */
const MAX_WAITING_NAME = 20;

/** @param {LoadingView} loading */
function waitingText({ waiting }) {
  if (waiting.length === 0) return 'Все готовы';
  const names = waiting
    .slice(0, MAX_WAITING)
    .map((name) => esc(name.length > MAX_WAITING_NAME ? `${name.slice(0, MAX_WAITING_NAME)}…` : name));
  const rest = waiting.length - names.length;
  return `Ждём: ${names.join(', ')}${rest > 0 ? ` и ещё ${rest}` : ''}`;
}

/**
 * Сообщения о файлах: во время ожидания — вместо вопроса, потом — строкой в нём.
 * @param {View} view
 */
function renderFiles(view) {
  for (const { element, status: now } of files.list) element.hidden = now === 'failed' || now === 'missing';
  const area = find('#q-files', HTMLElement);
  if (!area) return;
  if (!view.loading || view.phase === 'answer') {
    patch(area, filesHtml());
    return;
  }
  const hasFailed = files.list.some((file) => file.status === 'failed');
  patch(
    area,
    `<p class="stage-sub"><b>Загружаем вопрос…</b></p>
    ${hasFailed ? `<p class="q-files">${filesHtml()}</p>` : ''}
    <p class="hint">${waitingText(view.loading)}${hasFailed ? '' : '. Начнём не позже чем через 15 секунд'}</p>`,
  );
}

/** Через сколько повторить сообщение о готовности, если оно не дошло, мс. */
const REPORT_RETRY = 1000;

/**
 * Говорит серверу, что у нас всё загрузилось, — или что загрузить не вышло и ждать нас незачем.
 * Решает сервер: это сообщение только перестаёт задерживать остальных.
 */
async function reportReady() {
  const { view } = state;
  const isLoading = files.list.some((file) => file.status === 'loading');
  if (isLoading || !view?.loading?.needed || state.outage || state.reporting === view.timerId) return;
  const timer = view.timerId;
  state.reporting = timer;
  try {
    await perform({ type: 'ready', timer });
  } catch {
    // Связь пропала или отсчёт уже пошёл. Во втором случае новое состояние отменит повтор.
    await new Promise((resolve) => {
      setTimeout(resolve, REPORT_RETRY);
    });
    if (state.reporting !== timer) return;
    state.reporting = undefined;
    reportReady();
    return;
  }
  if (state.reporting === timer) state.reporting = undefined;
}

/** Проигрыватели всей игры и этого вопроса. */
const allPlayers = () =>
  [...new Set([...Object.values(mediaPlayers), ...files.list.map(({ element }) => element)])].filter(
    (element) => element instanceof HTMLMediaElement,
  );

/** Получает у браузера разрешение на звук для всей игры. Работает только внутри жеста пользователя. */
function allowSound() {
  if (state.isSoundAllowed) return;
  noteSound(true);
  for (const element of allPlayers()) {
    if (!element.hasAttribute('src')) element.load();
    else if (!files.isStarted) {
      play(element);
      element.pause(); // жест засчитан, а звук начнётся вместе с отсчётом
    } else if (blockedMedia.has(element)) play(element);
  }
  blockedMedia.clear();
}

/** @param {boolean} isAllowed */
function noteSound(isAllowed) {
  state.isSoundAllowed = isAllowed;
  renderSound();
}

/**
 * Включает или выключает звук и запоминает выбор. Медиа не останавливается: игра и её таймеры идут как шли.
 * @param {boolean} isWanted
 */
function setSound(isWanted) {
  state.isSoundWanted = isWanted;
  store.isSoundWanted = isWanted;
  for (const element of allPlayers()) element.muted = !isWanted;
  renderSound();
}

/** Переключатель. Если звук только ждал жеста, нажатие его запускает, а не выключает. */
function toggleSound() {
  const isPlaying = state.isSoundWanted && state.isSoundAllowed;
  setSound(!isPlaying);
  allowSound();
}

/** Что написано на переключателе (в узкой шапке — в две строки, поэтому один пробел неразрывный) и что сделает нажатие. */
const SOUND = {
  on: ['включён', 'Выключить звук'],
  off: ['выключен', 'Включить звук'],
  waiting: ['ждёт нажатия', 'Браузер включит звук, когда вы нажмёте в любом месте страницы'],
};

/** Показывает на переключателе, что со звуком на самом деле. */
function renderSound() {
  const button = find('#soundBtn', HTMLElement);
  if (!button) return;
  const allowed = state.isSoundAllowed ? 'on' : 'waiting';
  const now = state.isSoundWanted ? allowed : 'off';
  const [text = '', hint = ''] = SOUND[now];
  button.dataset['sound'] = now;
  // Состояние и что сделает нажатие: подсказку под мышью программа чтения с экрана может и не прочесть.
  button.ariaLabel = `Звук ${text}. ${hint}`;
  button.title = button.ariaLabel;
  patch(button, `Звук${now === 'waiting' ? '&nbsp;' : ' '}${text}`);
}

/**
 * Разметка, которая сейчас стоит в области экрана.
 * @type {WeakMap<Element, string>}
 */
const rendered = new WeakMap();

/**
 * Заменяет разметку области, только если она изменилась, сохраняя введённые
 * значения, фокус и место, до которого дочитали. Так медиа в вопросе не перезапускается.
 * @param {HTMLElement} element
 * @param {string} html
 */
function patch(element, html) {
  if (rendered.get(element) === html) return;
  /** @type {Map<string, string>} */
  const kept = new Map();
  for (const input of element.querySelectorAll('input[data-keep]')) {
    // Нетронутое поле не храним: с сервера могло прийти новое значение.
    if (input instanceof HTMLInputElement && input.value !== input.defaultValue) kept.set(input.id, input.value);
  }
  const activeId = element.contains(document.activeElement) ? document.activeElement?.id : '';
  const scrolled = [...element.querySelectorAll('[data-scroll]')].map(({ id, scrollTop }) => ({ id, scrollTop }));
  element.innerHTML = html;
  rendered.set(element, html);
  for (const { id, scrollTop } of scrolled) {
    const area = find('#' + CSS.escape(id), HTMLElement, element);
    if (area) area.scrollTop = scrollTop;
  }
  for (const [id, value] of kept) {
    const input = find('#' + CSS.escape(id), HTMLInputElement, element);
    if (input) input.value = value;
  }
  // Без прокрутки: на телефоне панель действий прилипла к низу, и страница уехала бы от вопроса.
  if (activeId) find('#' + CSS.escape(activeId), HTMLElement, element)?.focus({ preventScroll: true });
}

/* ---------- помощники по состоянию ---------- */

/** @param {View} view */
const isShowman = (view) => view.me.role === 'showman';

/**
 * @param {View} view
 * @param {number} seat
 */
const nameOf = (view, seat) => view.seats[seat]?.name || '—';

/**
 * Сам пользователь сидит на этом месте или ведёт игру.
 * @param {View} view
 * @param {number} seat
 */
const canActFor = (view, seat) => isShowman(view) || view.me.seat === seat;

/** @param {View} view */
const takenSeats = (view) => view.seats.filter((s) => !s.empty);

/** @param {View} view */
const viewerNames = (view) => esc(view.viewers.map((v) => v.name).join(', ')) || 'нет';

/** @param {QuestionView} q */
const rightAnswer = (q) => esc((q.right ?? []).join(' / '));

/**
 * Атрибуты кнопки, которая отправляет действие; обратно их читает actionFrom.
 * @param {Action} action
 */
const act = ({ type, ...fields }) =>
  [`data-act="${type}"`, ...Object.entries(fields).map(([name, value]) => `data-${name}="${value}"`)].join(' ');

/** @type {Record<Phase, string>} */
const PHASE_LABEL = {
  lobby: 'Лобби',
  roundIntro: 'Начало раунда',
  choose: 'Выбор вопроса',
  secretTransfer: 'Кот в мешке',
  secretPrice: 'Кот в мешке',
  auction: 'Аукцион',
  question: 'Вопрос',
  written: 'Письменный ответ',
  writtenJudge: 'Проверка ответов',
  answer: 'Ответ',
  finalRemove: 'Финал: выбор темы',
  finalStake: 'Финал: ставки',
  gameOver: 'Игра окончена',
};

/* ---------- отрисовка ---------- */

/** @param {View} view */
function renderRoom(view) {
  document.title = `${view.room.name} — Свояк`;
  const stage = get('#r-stage', HTMLElement);
  patch(get('#r-top', HTMLElement), topHtml(view));
  renderSound();
  const shown = rendered.get(stage);
  patch(get('#r-pause', HTMLElement), pauseHtml(view));
  syncFiles(view);
  patch(stage, frozen(view, STAGE[view.phase]?.(view) ?? ''));
  if (rendered.get(stage) !== shown) {
    placeFiles(stage);
    // Сразу после смены ширины окна размер табло бывает ещё не окончательным: верный сообщит наблюдатель.
    const themes = find('.board, .final-themes', HTMLElement);
    if (themes) frameSize.observe(themes);
  }
  if (!view.loading) startFiles();
  syncMedia(stage, view.paused);
  renderFiles(view);
  reportReady();
  patch(get('#r-players', HTMLElement), playersHtml(view));
  patch(get('#r-me', HTMLElement), myScoreHtml(view));
  const isHadAnswerForm = !!find('#sayText', HTMLInputElement);
  patch(get('#r-host', HTMLElement), hostControlsHtml(view));
  renderActions(view);
  patch(get('#r-vote', HTMLElement), voteHtml(view));
  if (!isHadAnswerForm) focusAnswer();
  patch(get('#r-side', HTMLElement), sideHtml(view));
  renderFeed(view);
  stage.classList.toggle('armed', view.phase === 'question' && !!view.question?.buttonsOpen && !view.paused);
  noticeThemes();
}

/** @param {View} view */
function renderActions(view) {
  patch(get('#r-actions', HTMLElement), noticeHtml(view) + frozen(view, ACTIONS[view.phase]?.(view) ?? ''));
}

/**
 * На паузе игру не двигает никто, поэтому кнопки выключены. Поля ввода остаются:
 * начатый ответ можно дописать и отправить, когда игра продолжится.
 * @param {View} view
 * @param {string} html
 */
const frozen = (view, html) => (view.paused ? html.replaceAll('<button ', '<button disabled ') : html);

/** @param {View} view */
function pauseHtml(view) {
  if (!view.paused) return '';
  const hint = isShowman(view) ? 'Игра ждёт, пока вы её продолжите' : 'Игра ждёт, пока ведущий её продолжит';
  return `<div class="pause-sign"><b>Пауза</b><span>${hint}</span></div>`;
}

/**
 * Пауза и добавка времени: у ведущего, пока идёт игра.
 * @param {View} view
 */
function hostControlsHtml(view) {
  if (!isShowman(view) || view.phase === 'lobby' || view.phase === 'gameOver') return '';
  const toggle = view.paused
    ? `<button class="btn primary" id="pauseBtn" ${act({ type: 'resume' })}>Продолжить</button>`
    : `<button class="btn" id="pauseBtn" ${act({ type: 'pause' })}>Пауза</button>`;
  return `${toggle}<button class="btn" id="addTimeBtn" ${act({ type: 'addTime', timer: view.timerId })} ${view.canAddTime ? '' : 'disabled'}>+10 секунд</button>`;
}

/**
 * Свой счёт в «пульте» на телефоне: карточки игроков могут быть за экраном.
 * @param {View} view
 */
function myScoreHtml(view) {
  const me = view.seats[view.me.seat];
  return me && view.phase !== 'lobby' ? `Ваш счёт: <b>${fmt(me.score)}</b>` : '';
}

/**
 * Ставит курсор в поле ответа, когда оно появилось. На телефоне нет: клавиатура
 * закрыла бы вопрос, а ответ чаще говорят вслух.
 */
function focusAnswer() {
  const input = find('#sayText', HTMLInputElement);
  if (!input || document.activeElement instanceof HTMLInputElement) return;
  if (matchMedia('(pointer: fine)').matches) input.focus({ preventScroll: true });
}

/** На телефоне страница листается: новый вопрос не должен остаться за верхним краем. */
function showStage() {
  if (!(document.activeElement instanceof HTMLInputElement)) scrollTo({ top: 0 });
}

/** @param {View} view */
function topHtml(view) {
  const parts = [view.pack.name];
  if (view.round) parts.push(view.round.name);
  parts.push(PHASE_LABEL[view.phase] ?? '');
  return `
    <div class="brand" aria-hidden="true">СВОЯК</div>
    <div class="info"><strong>${esc(view.room.name)}</strong><span>${esc(parts.join(' · '))}</span></div>
    <button class="btn small sound" id="soundBtn" data-ui="sound"></button>
    <button class="btn small ghost" data-ui="invite">Пригласить</button>
    <button class="btn small" data-ui="leave">Выйти</button>`;
}

/**
 * Длинному тексту — шрифт поменьше, чтобы реже приходилось листать.
 * @param {string | undefined} text
 * @param {number} limit
 */
const longClass = (text = '', limit = 0) => (text.length > limit ? ' long' : '');

/**
 * Всё, что в окне вопроса под темой и ценой. Не поместилось — листается, в том числе с клавиатуры.
 * В id — фаза: перерисовка той же фазы не сбивает прокрутку, а следующая начинается с первой строки.
 * @param {View} view
 * @param {string} html
 */
const questionBodyHtml = ({ phase }, html) =>
  `<div class="q-body" id="q-${phase}" data-scroll tabindex="0" role="region" aria-label="Вопрос">${html}</div>`;

/**
 * Картинку, звук и видео грузим сами (файлы вопроса), а в разметке держим для них место.
 * @param {Content} item
 * @param {number} file какой это по счёту файл
 */
function contentItemHtml(item, file) {
  switch (item.kind) {
    case 'text': {
      return item.placement === 'replic'
        ? `<p class="q-replic">${esc(item.text)}</p>`
        : `<p class="q-text${longClass(item.text, 200)}">${esc(item.text).replaceAll('\n', '<br>')}</p>`;
    }
    case 'image': {
      return `<img data-file="${file}" data-src="${esc(item.url)}" alt="">`;
    }
    case 'audio':
    case 'video': {
      return `<i data-file="${file}" data-src="${esc(item.url)}"></i>`;
    }
    case 'html': {
      return `<iframe class="q-frame" src="${esc(item.url)}" sandbox="allow-scripts" title="Материал вопроса"></iframe>`;
    }
    default: {
      return '';
    }
  }
}

/** @param {Content[]} items */
function contentHtml(items) {
  if (items.length === 0) return '<p class="q-replic">Слушайте ведущего</p>';
  let file = 0;
  return items.map((item) => contentItemHtml(item, isFile(item) ? file++ : -1)).join('');
}

/**
 * Окно вопроса. Пока он загружается, его не видит никто: у кого картинка уже есть, тот не думает дольше других.
 * @param {View} view
 */
const questionContentHtml = (view) =>
  questionBodyHtml(
    view,
    view.loading
      ? '<div class="q-wait" id="q-files" role="status"></div>'
      : FILES_HTML + contentHtml(need(view.question).content),
  );

/** Место для сообщений о файлах, которые ещё грузятся или не загрузились: его заполняет renderFiles. */
const FILES_HTML = '<div class="q-files" id="q-files" role="status"></div>';

/**
 * @param {QuestionView} q
 * @param {string} [priceLabel]
 */
function questionHeadHtml(q, priceLabel = q.price ? fmt(q.price) : '') {
  return `
    <div class="q-head">
      <span class="theme-name">${esc(q.theme)}</span>
      <span class="row">${q.kindLabel ? `<span class="q-kind">${esc(q.kindLabel)}</span>` : ''}<span class="price">${esc(priceLabel)}</span></span>
    </div>`;
}

/** @param {QuestionView} q */
function answerTextHtml(q) {
  const answer = rightAnswer(q) || '—';
  return `<div class="answer-label">Правильный ответ</div>
        <div class="answer-text${longClass(answer, 60)}">${answer}</div>`;
}

/** @param {View} view */
const writtenHeadHtml = (view) => questionHeadHtml(need(view.question), need(view.written).final ? 'Финал' : undefined);

/**
 * Что показывает табло в каждой фазе.
 * @type {Record<Phase, (view: View) => string>}
 */
const STAGE = {
  lobby: lobbyHtml,
  roundIntro(view) {
    const round = need(view.round);
    return `<div class="center">
        <div class="stage-title">${esc(round.name)}</div>
        <div class="themes-list">${round.themes.map((t) => `<span class="chip">${esc(t.name)}</span>`).join('')}</div>
      </div>`;
  },
  choose: boardHtml,
  secretTransfer(view) {
    const q = need(view.question);
    return `<div class="center">
        <span class="q-kind">${esc(q.kindLabel)}</span>
        <div class="stage-title">Кот в мешке</div>
        <p class="stage-sub">Тема: ${esc(q.theme)}</p>
        <p class="stage-sub">${esc(nameOf(view, view.chooser))} отдаёт вопрос другому игроку</p>
      </div>`;
  },
  secretPrice(view) {
    return `<div class="center">
        <div class="stage-title">Кот в мешке</div>
        <p class="stage-sub">Вопрос достался игроку ${esc(nameOf(view, need(view.secret).recipient))}. Он выбирает цену</p>
      </div>`;
  },
  auction: auctionHtml,
  question(view) {
    const q = need(view.question);
    return questionHeadHtml(q) + questionContentHtml(view);
  },
  written(view) {
    return writtenHeadHtml(view) + questionContentHtml(view);
  },
  writtenJudge: writtenJudgeHtml,
  answer(view) {
    const q = need(view.question);
    return (
      questionHeadHtml(q) +
      questionBodyHtml(
        view,
        `${answerTextHtml(q)}${FILES_HTML}
        ${q.answerContent?.length ? contentHtml(q.answerContent) : ''}
        ${q.comment ? `<p class="q-replic">${esc(q.comment)}</p>` : ''}`,
      )
    );
  },
  finalRemove: finalThemesHtml,
  finalStake(view) {
    return `<div class="center">
        <p class="stage-sub">Финальная тема</p>
        <div class="stage-title">${esc(need(view.round).themes[need(view.final).theme]?.name)}</div>
        <p class="stage-sub">Участники делают ставки</p>
      </div>`;
  },
  gameOver: resultsHtml,
};

/** @param {number} n */
const signed = (n) => (n > 0 ? '+' : '') + fmt(n);

/**
 * Числа итогов игрока: подпись и значение. Правка ведущего видна, только если она была.
 * @param {ResultView} result
 * @returns {[label: string, value: string][]}
 */
function resultFacts({ right, wrong, bestRound, bestQuestion, edits }) {
  /** @type {[string, string][]} */
  const facts = [
    ['Верно', fmt(right)],
    ['Неверно', fmt(wrong)],
    ['Лучший раунд', bestRound ? `${bestRound.name} (${signed(bestRound.points)})` : '—'],
    ['Самый дорогой вопрос', bestQuestion ? `${bestQuestion.theme || 'без темы'} (${fmt(bestQuestion.price)})` : '—'],
  ];
  if (edits !== 0) facts.push(['Правка ведущего', signed(edits)]);
  return facts;
}

const GONE_TEXT = 'к концу игры не за столом';

/** @param {ResultView} result */
function resultHtml(result) {
  const { place, name, isMe, score } = result;
  const facts = resultFacts(result).map(([label, value]) => `<div><dt>${label}</dt><dd>${esc(value)}</dd></div>`);
  return `<li class="result ${place === 1 ? 'first' : ''} ${isMe ? 'me' : ''}">
      <div class="result-head">
        <span class="place">${place ? `<span class="sr-only">Место </span>${place}` : '—'}</span>
        <span class="who">${esc(name)}${isMe ? ' (вы)' : ''}${place ? '' : `<small>${GONE_TEXT}</small>`}</span>
        <b>${fmt(score)}</b>
      </div>
      <dl>${facts.join('')}</dl>
    </li>`;
}

/** @param {View} view */
function resultsHtml({ results = [] }) {
  const list =
    results.length > 0
      ? `<ul class="results">${results.map((result) => resultHtml(result)).join('')}</ul>
        <div class="row export">
          <button class="btn touch" data-ui="copyResults">Скопировать текстом</button>
          <button class="btn touch" data-ui="downloadResults">Скачать таблицу (CSV)</button>
        </div>`
      : '<p class="stage-sub">Игроков нет</p>';
  return `<div class="center">
        <div class="stage-title">Игра окончена</div>
        ${list}
      </div>`;
}

/* ---------- экспорт итогов ---------- */

/**
 * Итоги для чата.
 * @param {View} view
 */
function resultsText({ room, pack, results = [] }) {
  const players = results.map((result) => {
    const { place, name, score } = result;
    const facts = resultFacts(result).map(([label, value]) => `${label.toLowerCase()}: ${value}`);
    return `${place ? `${place}.` : '—'} ${name}: ${fmt(score)}${place ? '' : ` (${GONE_TEXT})`}\n${facts.join(', ')}`;
  });
  return [`Итоги игры «${room.name}», пакет «${pack.name}»`, ...players].join('\n\n');
}

/**
 * Текстовая ячейка CSV. Имена и темы приходят от чужих людей, а Excel считает формулой всё, что начинается
 * с = + - @. Апостроф перед ними делает ячейку текстом. Он нужен и после разделителей внутри ячейки:
 * программа с другими настройками может разрезать строку по запятой.
 * @param {string} text
 */
function csvText(text) {
  const safe = text
    .replaceAll(/[\s\p{Cc}]+/gu, ' ')
    .trim()
    .replaceAll(/(^|[,;])([\s"']*)([=+\-@＝＋－＠])/g, "$1'$2$3");
  return `"${safe.replaceAll('"', '""')}"`;
}

const CSV_HEADER = [
  'Место',
  'Игрок',
  'Счёт',
  'Верно',
  'Неверно',
  'Лучший раунд',
  'Очки за лучший раунд',
  'Самый дорогой вопрос',
  'Цена вопроса',
  'Правка ведущего',
  'Примечание',
];

/** По этой метке Excel узнаёт UTF-8. */
const BOM = '\u{FEFF}';
const CSV_LINE_END = '\r\n';

/**
 * Таблица для Excel: точка с запятой — разделитель ячеек в русских настройках.
 * @param {View} view
 */
function resultsCsv({ results = [] }) {
  const rows = results.map(({ place, name, score, right, wrong, bestRound, bestQuestion, edits }) => [
    place || '',
    csvText(name),
    score,
    right,
    wrong,
    csvText(bestRound?.name ?? ''),
    bestRound?.points ?? '',
    csvText(bestQuestion?.theme ?? ''),
    bestQuestion?.price ?? '',
    edits,
    csvText(place ? '' : GONE_TEXT),
  ]);
  return BOM + [CSV_HEADER, ...rows].map((row) => row.join(';') + CSV_LINE_END).join('');
}

/** @param {View} view */
function auctionHtml(view) {
  const q = need(view.question);
  const { amount, leader, allIn: isAllIn, bids } = need(view.auction);
  const leaderText = `Лидирует ${esc(nameOf(view, leader))}${isAllIn ? ' — ва-банк' : ''}`;
  const chips = bids.map(
    (b) => `<span class="chip">${esc(nameOf(view, b.seat))}: ${b.pass ? 'пас' : fmt(b.amount)}</span>`,
  );
  return `<div class="center">
        <span class="q-kind">${esc(q.kindLabel)}</span>
        <p class="stage-sub">Тема: ${esc(q.theme)}</p>
        <div class="big-number">${fmt(amount)}</div>
        <p class="stage-sub">${leader >= 0 ? leaderText : 'Ставок ещё нет'}</p>
        <div class="bid-list">${chips.join('')}</div>
      </div>`;
}

/** @param {View} view */
function finalThemesHtml(view) {
  const { turn } = need(view.final);
  const canRemove = canActFor(view, turn);
  const themes = need(view.round).themes.map((t, index) => {
    const name = esc(t.name);
    if (t.removed) return `<div class="final-theme removed">${name}</div>`;
    if (!canRemove) return `<div class="final-theme">${name}</div>`;
    return `<button class="final-theme" ${act({ type: 'removeTheme', theme: index })} aria-label="Убрать тему ${name}">${name}</button>`;
  });
  return `<div class="center">
        <div class="stage-title">Финал</div>
        <p class="stage-sub">Тему убирает ${esc(nameOf(view, turn))}</p>
        <div class="final-themes">${themes.join('')}</div>
      </div>`;
}

/**
 * «не в сети» и когда освободится место; пустая строка, если участник на связи.
 * @param {SeatView | Person} who
 */
function offlineText({ online: isOnline, freesAt }) {
  if (isOnline) return '';
  if (!freesAt) return 'не в сети';
  const time = new Date(freesAt - state.clockOffset).toLocaleTimeString('ru-RU', {
    hour: '2-digit',
    minute: '2-digit',
  });
  return `не в сети, место освободится в ${time}`;
}

/** @param {SeatView | Person} who */
const onlineHtml = (who) => `<div class="hint">${offlineText(who) || 'в сети'}</div>`;

/** @param {View} view */
function showmanSeatHtml(view) {
  if (view.showman) {
    return `<div class="seat taken showman"><div class="role">Ведущий</div><div class="who">${esc(view.showman.name)}</div>${onlineHtml(view.showman)}</div>`;
  }
  return `<div class="seat showman"><div class="role">Ведущий</div><div class="who">Свободно</div>
        <button class="btn small" ${act({ type: 'seat', role: 'showman' })}>Стать ведущим</button></div>`;
}

/**
 * @param {SeatView} seat
 * @param {View} view
 */
function playerSeatHtml(seat, view) {
  const role = `<div class="role">Игрок ${seat.index + 1}</div>`;
  if (seat.empty) {
    return `<div class="seat">${role}<div class="who">Свободно</div>
        <button class="btn small" ${act({ type: 'seat', role: 'player', seat: seat.index })}>Сесть сюда</button></div>`;
  }
  return `<div class="seat taken">${role}<div class="who">${esc(seat.name)}${seat.isMe ? ' (вы)' : ''}</div>${onlineHtml(seat)}
        ${isShowman(view) ? `<button class="btn small ghost" data-ui="freeSeat" data-seat="${seat.index}">Освободить место</button>` : ''}</div>`;
}

/** @param {View} view */
function lobbyHtml(view) {
  const { pack } = view;
  return `<div class="lobby">
    <div class="pack-card">
      ${pack.logo ? `<img src="${esc(pack.logo)}" alt="Обложка пакета «${esc(pack.name)}»">` : ''}
      <h3>${esc(pack.name)}</h3>
      ${pack.authors?.length ? `<p class="hint">Автор: ${esc(pack.authors.join(', '))}</p>` : ''}
      <ol>${pack.rounds.map((r) => `<li>${esc(r)}</li>`).join('')}</ol>
    </div>
    <div>
      <h2>Места за столом</h2>
      <div class="seat-grid">${showmanSeatHtml(view)}${view.seats.map((s) => playerSeatHtml(s, view)).join('')}</div>
      <div class="row" style="margin-top:16px">
        <span class="hint">Зрители: ${viewerNames(view)}</span>
        ${view.me.role === 'viewer' ? '' : `<button class="btn small ghost" ${act({ type: 'seat', role: 'viewer' })}>Стать зрителем</button>`}
      </div>
    </div>
  </div>`;
}

/**
 * Клетка табло: пустая, сыгранная, кнопка или просто цена.
 * @param {ThemeView} theme
 * @param {number} themeIndex
 * @param {number} questionIndex
 * @param {boolean} canPick
 */
function cellHtml(theme, themeIndex, questionIndex, canPick) {
  const cell = theme.questions[questionIndex];
  if (!cell) return '<div class="cell blank"></div>';
  if (cell.played) return '<div class="cell played" aria-hidden="true"></div>';
  if (!canPick) return `<div class="cell">${fmt(cell.price)}</div>`;
  return `<button class="cell" ${act({ type: 'pick', theme: themeIndex, question: questionIndex })} aria-label="${esc(theme.name)} за ${cell.price}">${fmt(cell.price)}</button>`;
}

/** @param {View} view */
const isChooser = (view) => view.me.seat >= 0 && view.me.seat === view.chooser;

/** @param {ThemeView} theme */
const isPlayable = (theme) => theme.questions.some((question) => !question.played);

/**
 * Табло. Темы без вопросов уходят из него вниз, в одну строку с названиями. Меняется это только между вопросами:
 * пока игрок выбирает, клетки не сыграет никто.
 * @param {View} view
 */
function boardHtml(view) {
  const canPick = isShowman(view) || isChooser(view);
  const all = need(view.round).themes.map((theme, index) => ({ theme, index }));
  const left = all.filter(({ theme }) => isPlayable(theme));
  const done = all.filter(({ theme }) => !isPlayable(theme)).map(({ theme }) => `<s>${esc(theme.name)}</s>`);
  const columns = Math.max(1, ...left.map(({ theme }) => theme.questions.length));
  const prices = left.flatMap(({ theme }) => theme.questions.map((q) => (q.played ? 0 : fmt(q.price).length)));
  const rows = left.map(({ theme, index }, row) => {
    const cells = Array.from({ length: columns }, (_, question) => cellHtml(theme, index, question, canPick));
    return `${themeNameHtml(theme.name, row * 2 >= left.length)}${cells.join('')}`;
  });
  const sizes = { cols: columns, rows: left.length, chars: Math.max(3, ...prices), lines: left.length > 5 ? 2 : 3 };
  const style = Object.entries(sizes).map(([name, value]) => `--${name}:${value}`);
  return `<div class="board" style="${style.join(';')}" role="grid" aria-label="Табло раунда">${rows.join('')}</div>
    ${done.length > 0 ? `<p class="board-done">Сыграны: ${done.join(' ')}</p>` : ''}`;
}

/**
 * Название темы на табло. В колонку помещаются две-три строки; длинное раскрывается целиком
 * под мышью, касанием или с клавиатуры.
 * @param {string} name
 * @param {boolean} isLow тема в нижней половине: раскрывается вверх
 */
function themeNameHtml(name, isLow) {
  if (name.length <= 18) return `<div class="theme"><span class="theme-text">${esc(name)}</span></div>`;
  return `<div class="theme long${isLow ? ' low' : ''}" tabindex="0"><span class="theme-text">${esc(name)}</span></div>`;
}

/**
 * Кнопки ведущего или уже поставленная им оценка.
 * @param {View} view
 * @param {SeatView} seat
 */
function verdictHtml(view, { index, verdict }) {
  if (isShowman(view)) {
    return `<button class="btn small ok" ${act({ type: 'judgeWritten', seat: index, correct: true })} aria-pressed="${verdict === 1}">Верно</button>
           <button class="btn small bad" ${act({ type: 'judgeWritten', seat: index, correct: false })} aria-pressed="${verdict === -1}">Неверно</button>`;
  }
  if (!verdict) return '';
  return verdict === 1 ? '<span class="verdict ok">Верно</span>' : '<span class="verdict bad">Неверно</span>';
}

/** Рамка строки по оценке. @type {Record<number, string>} */
const VERDICT_CLASS = { 1: 'v-ok', [-1]: 'v-bad' };

/** @param {View} view */
function writtenJudgeHtml(view) {
  const rows = need(view.written).participants.map((index) => {
    const s = need(view.seats[index]);
    return `<div class="written-row ${VERDICT_CLASS[s.verdict] ?? ''}">
      <div class="who">${esc(s.name)}<div class="hint">${s.stake === undefined ? '' : `ставка ${fmt(s.stake)}`}</div></div>
      <div class="what">${s.answer ? esc(s.answer) : '<span class="hint">нет ответа</span>'}</div>
      ${verdictHtml(view, s)}
    </div>`;
  });
  return (
    writtenHeadHtml(view) +
    questionBodyHtml(
      view,
      `${answerTextHtml(need(view.question))}
    <div class="written-list">${rows.join('')}</div>`,
    )
  );
}

/**
 * Подпись под счётом игрока; в остальных фазах её нет.
 * @type {Partial<Record<Phase, (seat: SeatView, view: View) => string>>}
 */
const PLAYER_STATUS = {
  choose: (s, view) => (s.index === view.chooser ? 'выбирает вопрос' : ''),
  secretTransfer: (s, view) => (s.index === view.chooser ? 'отдаёт кота' : ''),
  secretPrice: (s, view) => (s.index === need(view.secret).recipient ? 'выбирает цену' : ''),
  auction(s, view) {
    const { turn, bids } = need(view.auction);
    if (turn === s.index) return 'делает ставку…';
    const bid = bids.find((b) => b.seat === s.index);
    if (!bid) return '';
    return bid.pass ? 'пас' : `ставка ${fmt(bid.amount)}`;
  },
  question(s, view) {
    const q = need(view.question);
    if (view.loading) return '';
    if (q.answerer === s.index) return q.spoken ? 'ждёт решения' : 'отвечает';
    if (q.fixed === s.index) return 'отвечает после чтения';
    return s.tried ? 'уже отвечал' : '';
  },
  written(s, view) {
    if (!s.participant || view.loading) return '';
    return s.answerSet ? 'ответ записан' : 'пишет ответ…';
  },
  finalRemove: (s, view) => (need(view.final).turn === s.index ? 'убирает тему' : ''),
  finalStake(s) {
    if (!s.participant) return 'не в финале';
    if (!s.stakeSet) return 'думает…';
    return s.stake === undefined ? 'ставка сделана' : `ставка ${fmt(s.stake)}`;
  },
};

/**
 * @param {SeatView} seat
 * @param {View} view
 */
function playerClasses(seat, { phase, chooser, question, auction }) {
  const isAnswering = phase === 'question' && question?.answerer === seat.index;
  const isBidding = phase === 'auction' && auction?.turn === seat.index;
  const flags = {
    player: true,
    me: seat.isMe,
    offline: !seat.online,
    chooser: chooser === seat.index && ['choose', 'secretTransfer', 'auction'].includes(phase),
    answering: isAnswering || isBidding,
    tried: phase === 'question' && seat.tried,
  };
  return Object.entries(flags)
    .filter(([, isOn]) => isOn)
    .map(([name]) => name)
    .join(' ');
}

/**
 * Кнопки ведущего на карточке игрока.
 * @param {SeatView} seat
 */
const playerToolsHtml = ({ index, name }) => `<div class="tools">
        <button class="btn small ghost" data-ui="editScore" data-seat="${index}" aria-label="Изменить счёт игрока ${esc(name)}" title="Изменить счёт">±</button>
        <button class="btn small ghost" data-ui="freeSeat" data-seat="${index}" aria-label="Освободить место игрока ${esc(name)}" title="Освободить место">✕</button>
      </div>`;

/** @param {View} view */
function playersHtml(view) {
  if (view.phase === 'lobby') return '';
  return takenSeats(view)
    .map(
      (s) => `<div class="${playerClasses(s, view)}">
      <div class="name">${esc(s.name)}${s.isMe ? ' (вы)' : ''}</div>
      <div class="score ${s.score < 0 ? 'neg' : ''}">${fmt(s.score)}</div>
      <div class="status">${PLAYER_STATUS[view.phase]?.(s, view) ?? ''}</div>
      ${s.online ? '' : `<div class="offline-mark">${offlineText(s)}</div>`}
      ${isShowman(view) ? playerToolsHtml(s) : ''}
    </div>`,
    )
    .join('');
}

/* ---------- панель действий ---------- */

/** @param {QuestionView} q */
function answerBox(q) {
  if (!q.right) return '';
  return `<div class="answer-box">Ответ: <b>${rightAnswer(q)}</b>
    ${q.wrong?.length ? `<div class="hint">Неверные: ${esc(q.wrong.join(' / '))}</div>` : ''}
    ${q.comment ? `<div class="hint">${esc(q.comment)}</div>` : ''}</div>`;
}

/**
 * Что ведущему читать, пока он решает. Места мало — листается эта часть, а кнопки остаются на виду.
 * Отправленный ответ первый, и с каждым новым чтение начинается с него, поэтому он в id.
 * @param {View} view
 */
function notesHtml(view) {
  const q = need(view.question);
  const html = sentAnswerHtml(view) + answerBox(q);
  const id = `notes-${q.spoken ? q.answerer : 'none'}`;
  return (
    html && `<div class="notes" id="${id}" data-scroll tabindex="0" role="region" aria-label="Ответы">${html}</div>`
  );
}

/** @param {string} html */
const status = (html) => `<div class="status-line">${html}</div>`;

/**
 * Голосование за смену ведущего, которого нет в сети. На широком экране оно в боковой панели
 * рядом с именем ведущего, на узком та внизу страницы, и голосование стоит над действиями.
 * Отдельно от них: новый голос не перерисовывает кнопку «Ответить» и поле ответа.
 * @param {View} view
 */
function voteHtml({ showmanVote }) {
  if (!showmanVote || showmanVote.needed === 0) return '';
  const { id, votes, needed, canVote, voted: hasVoted } = showmanVote;
  const count = `${votes} из ${needed}`;
  if (!canVote) return `<span class="hint">Игроки голосуют за смену ведущего: ${count}</span>`;
  const label = hasVoted ? 'Вы за смену ведущего' : 'Сменить ведущего';
  return `<button class="btn" ${act({ type: 'voteShowman', vote: id })} ${hasVoted ? 'disabled' : ''}>${label} (${count})</button>`;
}

/**
 * Почему вернувшийся участник больше не на своём месте.
 * @param {LeftView} left
 * @param {View['showman']} showman
 */
function leftText({ role, byShowman, score }, showman) {
  if (role === 'showman') {
    const now = showman ? ` Теперь ведёт ${esc(showman.name)}.` : '';
    return `Пока вас не было, место ведущего освободилось.${now}`;
  }
  const reason = byShowman ? 'Ведущий освободил ваше место.' : 'Вас долго не было, и ваше место освободилось.';
  return score === 0 ? reason : `${reason} Ваш счёт ${fmt(score)} сохранён: он вернётся, когда вы сядете за стол.`;
}

/**
 * Объявление над действиями: участник лишился места или игра осталась без ведущего.
 * @param {View} view
 */
function noticeHtml(view) {
  const isPlaying = view.phase !== 'lobby' && view.phase !== 'gameOver';
  const { left } = view.me;
  const lines = [];
  if (left) {
    const empty = view.seats.find((s) => s.empty);
    let button = '';
    if (left.role === 'player') {
      button = empty
        ? `<button class="btn primary" ${act({ type: 'seat', role: 'player', seat: empty.index })}>Вернуться за стол</button>`
        : '<span class="hint">Свободных мест сейчас нет</span>';
    }
    lines.push(`<div class="notice row">${status(leftText(left, view.showman))}${button}</div>`);
  }
  if (isPlaying && !view.showman) {
    lines.push(`<div class="notice row">${status('Ведущий вышел. Без него игра дальше не пойдёт')}
        <button class="btn" ${act({ type: 'seat', role: 'showman' })}>Стать ведущим</button>
        ${view.me.role === 'player' ? '<span class="hint">Место игрока и счёт вы потеряете</span>' : ''}</div>`);
  }
  return lines.join('');
}

/**
 * Что показывает панель действий в каждой фазе.
 * @type {Record<Phase, (view: View) => string>}
 */
const ACTIONS = {
  lobby: lobbyActions,
  roundIntro(view) {
    return `<div class="row">${status(`Начинается раунд «${esc(need(view.round).name)}»`)}${isShowman(view) ? `<button class="btn" ${act({ type: 'next' })}>Далее</button>` : ''}</div>`;
  },
  choose(view) {
    return `<div class="row">
        ${status(isChooser(view) ? 'Ваш ход — выберите вопрос на табло' : `Вопрос выбирает ${esc(nameOf(view, view.chooser))}`)}
        ${isShowman(view) ? `<span class="hint host-pick">Ведущий может выбрать вопрос за игрока</span><button class="btn small ghost" ${act({ type: 'nextRound' })}>Завершить раунд</button>` : ''}
      </div>`;
  },
  secretTransfer(view) {
    if (!canActFor(view, view.chooser)) return status(`${esc(nameOf(view, view.chooser))} решает, кому отдать кота`);
    const buttons = need(view.secret).candidates.map(
      (index) => `<button class="btn" ${act({ type: 'transfer', seat: index })}>${esc(nameOf(view, index))}</button>`,
    );
    return `<div class="row">${status('Кому отдать кота?')}
        ${buttons.join('')}</div>`;
  },
  secretPrice(view) {
    const { recipient, options } = need(view.secret);
    if (!canActFor(view, recipient)) return status(`${esc(nameOf(view, recipient))} выбирает цену вопроса`);
    const buttons = need(options).map(
      (v) => `<button class="btn" ${act({ type: 'secretPrice', amount: v })}>${fmt(v)}</button>`,
    );
    return `<div class="row">${status('Выберите цену вопроса')}
        ${buttons.join('')}</div>`;
  },
  auction: auctionActions,
  question(view) {
    if (isShowman(view)) return showmanQuestionActions(view);
    return view.me.seat < 0 ? viewerQuestionActions(view) : playerQuestionActions(view);
  },
  written: writtenActions,
  writtenJudge(view) {
    return isShowman(view)
      ? `${notesHtml(view)}${status('Отметьте каждый ответ на табло: верно или неверно')}`
      : status('Ведущий проверяет ответы');
  },
  answer(view) {
    return `<div class="row">${status('Правильный ответ на табло')}${isShowman(view) ? `<button class="btn primary" ${act({ type: 'next' })}>Дальше</button>` : ''}</div>`;
  },
  finalRemove(view) {
    const { turn } = need(view.final);
    if (view.me.seat === turn) return status('Нажмите на тему, которую хотите убрать');
    const name = esc(nameOf(view, turn));
    return status(isShowman(view) ? `Уберите тему за игрока ${name}` : `Тему убирает ${name}`);
  },
  finalStake: finalStakeActions,
  gameOver(view) {
    const canRestart = view.me.isHost || isShowman(view);
    return `<div class="row">${canRestart ? `<button class="btn primary touch" ${act({ type: 'restart' })}>Сыграть ещё раз</button>` : ''}<a class="btn touch" href="#/">На главную</a></div>`;
  },
};

/** @param {View} view */
function lobbyActions(view) {
  if (!view.me.isHost && !isShowman(view)) return status('Ждём, когда ведущий начнёт игру');
  const missing = [];
  if (!view.showman) missing.push('нужен ведущий');
  if (takenSeats(view).length === 0) missing.push('нужен хотя бы один игрок');
  return `<div class="row">
        <button class="btn primary" ${act({ type: 'start' })} ${missing.length > 0 ? 'disabled' : ''}>Начать игру</button>
        <span class="hint">${missing.join(', ') || 'Отправьте друзьям ссылку кнопкой «Пригласить»'}</span>
      </div>`;
}

/** @param {View} view */
function auctionActions(view) {
  const { amount, leader, turn, allIn } = need(view.auction);
  if (!canActFor(view, turn)) return status(`Ставку делает ${esc(nameOf(view, turn))}`);
  const { score } = need(view.seats[turn]);
  const isFirst = leader < 0;
  const min = isFirst ? amount : amount + 100;
  const canGoAllIn = isFirst ? score >= amount : score > amount;
  const canPass = !isFirst || turn !== view.chooser;
  const title =
    view.me.seat === turn
      ? `Ваша ставка. Счёт: ${fmt(score)}`
      : `Ставка за игрока ${esc(nameOf(view, turn))} (счёт ${fmt(score)})`;
  return `<div>${status(title)}</div>
        <form class="inline-form" data-form="bid">
          <label class="sr-only" for="bidAmount">Сумма ставки</label>
          <input class="input" type="number" inputmode="numeric" id="bidAmount" data-keep min="${min}" step="100" value="${min}" ${allIn ? 'disabled' : ''}>
          <button class="btn primary" type="submit" ${allIn ? 'disabled' : ''}>Поставить</button>
          <button class="btn" type="button" ${act({ type: 'bid', kind: 'allin' })} ${canGoAllIn ? '' : 'disabled'}>Ва-банк (${fmt(score)})</button>
          ${canPass ? `<button class="btn ghost" type="button" ${act({ type: 'bid', kind: 'pass' })}>Пас</button>` : ''}
        </form>`;
}

/**
 * Письменный ответ игрока, который видят все.
 * @param {View} view
 */
function spokenHtml(view) {
  const { spoken, answerer } = need(view.question);
  return spoken ? `<div class="spoken">${esc(nameOf(view, answerer))}: «${esc(spoken)}»</div>` : '';
}

/**
 * Вопрос загружается, об этом сказано на табло: ведущий может не ждать остальных.
 * @param {View} view
 */
const beginHtml = (view) =>
  `<button class="btn" ${act({ type: 'begin', timer: view.timerId })}>Начать, не дожидаясь</button>`;

/** @param {View} view */
function showmanControls(view) {
  const q = need(view.question);
  if (view.loading) return beginHtml(view);
  if (q.reading) {
    return `${status('Идёт чтение вопроса')}<button class="btn" ${act({ type: 'openButtons' })}>${q.fixed >= 0 ? 'Дать слово игроку' : 'Открыть кнопки'}</button>`;
  }
  if (q.answerer < 0) return status('Кнопки открыты — ждём нажатия');
  const name = esc(nameOf(view, q.answerer));
  return `${status(q.spoken ? `${name} ждёт вашего решения` : `Отвечает ${name}`)}${view.timerManual ? '<span class="hint">Время не ограничивает ответ — решаете вы</span>' : ''}
          <button class="btn ok" ${act({ type: 'judge', correct: true })}>Верно +${fmt(q.price)}</button>
          <button class="btn bad" ${act({ type: 'judge', correct: false })}>Неверно${q.noRisk ? '' : ` −${fmt(q.price)}`}</button>`;
}

/**
 * Отправленный ответ у ведущего: таймера больше нет, игра стоит, пока он не решит.
 * @param {View} view
 */
function sentAnswerHtml(view) {
  const { spoken, answerer } = need(view.question);
  return spoken
    ? `<div class="to-judge${longClass(nameOf(view, answerer) + spoken, 80)}">${spokenHtml(view)}</div>`
    : '';
}

/** @param {View} view */
const showmanQuestionActions = (view) =>
  `${notesHtml(view)}<div class="row">${showmanControls(view)}<button class="btn small ghost" ${act({ type: 'skip' })}>Показать ответ</button></div>`;

/** @param {View} view */
function viewerQuestionActions(view) {
  const { answerer } = need(view.question);
  if (view.loading) return status('Вопрос загружается');
  return spokenHtml(view) + status(answerer >= 0 ? answererText(view) : 'Идёт вопрос');
}

/**
 * Кто отвечает и чего ждёт игра; для тех, кто не отвечает и не ведёт.
 * @param {View} view
 */
function answererText(view) {
  const { answerer, spoken } = need(view.question);
  const name = esc(nameOf(view, answerer));
  return spoken ? `${name}: ответ ждёт ведущего` : `Отвечает ${name}`;
}

/**
 * Поле ответа. Отправленный ответ изменить нельзя, поэтому вместо поля — он сам.
 * @param {View} view
 */
function sayHtml(view) {
  const { spoken } = need(view.question);
  if (!spoken) {
    const isShut = isAnswerLocked();
    return `${status('Ваш ответ! Скажите его вслух или напишите — ведущий проверит')}
          <form class="inline-form" data-form="say">
            <label class="sr-only" for="sayText">Ваш ответ</label>
            <input class="input" id="sayText" data-keep maxlength="200" placeholder="Ваш ответ" autocomplete="off"${isShut ? ' readonly' : ''}>
            <button class="btn primary" type="submit"${isShut ? ' disabled>Отправляем…' : '>Отправить'}</button>
          </form>`;
  }
  const { showman } = view;
  const isAway = showman && !showman.online;
  return `${status('Ответ отправлен, ждём ведущего')}
          <label class="sr-only" for="sentText">Отправленный ответ</label>
          <input class="input sent" id="sentText" value="${esc(spoken)}" readonly>
          ${isAway ? `<p class="hint">Ведущий ${offlineText(showman)}. Очки за ожидание не снимаются.</p>` : ''}`;
}

/** @param {View} view */
function playerQuestionActions(view) {
  const q = need(view.question);
  const { seat } = view.me;
  if (q.answerer === seat) return sayHtml(view);
  if (q.fixed === seat) {
    return spokenHtml(view) + status('Вы отвечаете на этот вопрос, когда закончится чтение');
  }
  if (q.fixed >= 0) {
    return spokenHtml(view) + status(q.spoken ? answererText(view) : `Отвечает ${esc(nameOf(view, q.fixed))}`);
  }
  return `${spokenHtml(view)}${buzzHtml(view)}
        <p class="hint"><span class="keyboard-hint">Пробел — тоже кнопка. </span>Нажатие до того, как рамка табло загорится, — фальстарт и блокировка на секунду.</p>`;
}

/** @param {View} view */
function buzzHtml(view) {
  const q = need(view.question);
  const hasTried = need(view.seats[view.me.seat]).tried;
  const isDisabled = hasTried || q.answerer >= 0 || view.paused || !!view.loading;
  let label = q.buttonsOpen ? 'Ответить' : 'Ждите — рано жать';
  if (hasTried) label = 'Вы уже отвечали';
  else if (q.spoken) label = 'Ответ ждёт ведущего';
  else if (q.answerer >= 0) label = `Отвечает ${nameOf(view, q.answerer)}`;
  else if (view.paused) label = 'Пауза';
  else if (view.loading) label = 'Загружаем вопрос…';
  return `<button class="buzz ${!isDisabled && q.buttonsOpen ? 'armed' : ''}" id="buzz" ${act({ type: 'buzz' })} ${isDisabled ? 'disabled' : ''}>${esc(label)}</button>`;
}

/** @param {View} view */
function writtenActions(view) {
  const q = need(view.question);
  const { final: isFinal, participants } = need(view.written);
  if (view.loading) {
    return isShowman(view)
      ? `${notesHtml(view)}<div class="row">${beginHtml(view)}</div>`
      : status('Вопрос загружается. Ответ можно будет написать, когда он появится');
  }
  if (isShowman(view)) {
    const done = participants.filter((index) => view.seats[index]?.answerSet).length;
    return `${notesHtml(view)}<div class="row">${status(`Ответили ${done} из ${participants.length}`)}<button class="btn" ${act({ type: 'next' })}>Завершить приём ответов</button></div>`;
  }
  if (!participants.includes(view.me.seat)) return status('Участники пишут ответы');
  const me = need(view.seats[view.me.seat]);
  return `<div>${status(isFinal ? `Ваша ставка: ${fmt(me.stake ?? 0)}. Напишите ответ` : `Напишите ответ. Цена: ${fmt(q.price)}`)}</div>
          <form class="inline-form" data-form="written">
            <label class="sr-only" for="writtenAnswer">Ваш ответ</label>
            <input class="input" id="writtenAnswer" data-keep maxlength="200" placeholder="Ваш ответ" autocomplete="off" value="${esc(me.answer)}">
            <button class="btn primary" type="submit">${me.answerSet ? 'Изменить' : 'Отправить'}</button>
          </form>
          ${me.answerSet ? '<p class="hint">Ответ принят. Его можно изменить, пока идёт время.</p>' : ''}`;
}

/** @param {View} view */
function finalStakeActions(view) {
  const { participants } = need(view.final);
  if (isShowman(view)) {
    const done = participants.filter((index) => view.seats[index]?.stakeSet).length;
    return `<div class="row">${status(`Ставки: ${done} из ${participants.length}`)}<button class="btn" ${act({ type: 'next' })}>К вопросу (остальным — ставка 1)</button></div>`;
  }
  if (view.me.seat < 0) return status('Участники делают ставки');
  if (!participants.includes(view.me.seat)) return status('Вы не участвуете в финале — нужен положительный счёт');
  const me = need(view.seats[view.me.seat]);
  if (me.stakeSet) return status(`Ставка сделана: ${fmt(need(me.stake))}. Ждём остальных`);
  return `<div>${status(`Ваш счёт: ${fmt(me.score)}. Ставка от 1 до ${fmt(me.score)}`)}</div>
          <form class="inline-form" data-form="stake">
            <label class="sr-only" for="stakeAmount">Ставка</label>
            <input class="input" type="number" inputmode="numeric" id="stakeAmount" data-keep min="1" max="${me.score}" value="${me.score}">
            <button class="btn primary" type="submit">Сделать ставку</button>
          </form>`;
}

/* ---------- боковая панель ---------- */

/** @param {View} view */
function showmanNameHtml({ showman }) {
  if (!showman) return '<span class="hint">не назначен</span>';
  return esc(showman.name) + (showman.online ? '' : ` <span class="hint">· ${offlineText(showman)}</span>`);
}

/** @param {View} view */
function sideHtml(view) {
  const canSit = view.me.role === 'viewer' && view.phase !== 'lobby';
  const freeSeat = view.seats.find((s) => s.empty);
  return `
    <div class="role">Ведущий</div>
    <div class="who">${showmanNameHtml(view)}</div>
    <div class="vote">${voteHtml(view)}</div>
    <div class="viewers">Зрители: ${viewerNames(view)}</div>
    ${canSit && !view.showman ? `<button class="btn small" ${act({ type: 'seat', role: 'showman' })}>Стать ведущим</button>` : ''}
    ${canSit && freeSeat ? `<button class="btn small" ${act({ type: 'seat', role: 'player', seat: freeSeat.index })}>Сесть за свободное место</button>` : ''}`;
}

/** @param {View} view */
function renderFeed(view) {
  const feed = get('#r-feed', HTMLElement);
  const isAtBottom = feed.scrollHeight - feed.scrollTop - feed.clientHeight < 40;
  const html = view.feed
    .map((entry) =>
      entry.kind === 'chat'
        ? `<div class="msg"><b>${esc(entry.author)}:</b> ${esc(entry.text)}</div>`
        : `<div class="sys">${esc(entry.text)}</div>`,
    )
    .join('');
  if (rendered.get(feed) === html) return;
  feed.innerHTML = html;
  rendered.set(feed, html);
  if (isAtBottom) feed.scrollTop = feed.scrollHeight;
}

/* ---------- таймер ---------- */

/** @param {View} view */
function drawTimer({ deadline, deadlineDur, timeLeft, paused: isPaused }) {
  const hasTimer = deadlineDur > 0;
  const left = isPaused ? timeLeft : Math.max(0, deadline - (Date.now() + state.clockOffset));
  for (const bar of document.querySelectorAll('.timer > div')) {
    if (!(bar instanceof HTMLElement)) continue;
    bar.style.width = hasTimer ? `${(left / deadlineDur) * 100}%` : '0';
    bar.parentElement?.classList.toggle('low', hasTimer && left < 3000);
  }
  const seconds = get('#r-left', HTMLElement);
  const parts = [];
  if (isPaused) parts.push('Пауза');
  if (hasTimer) parts.push(`${Math.ceil(left / 1000)} с`);
  const text = parts.join(' · ');
  if (seconds.textContent !== text) seconds.textContent = text;
}

function tick() {
  if (state.view) drawTimer(state.view);
  requestAnimationFrame(tick);
}
requestAnimationFrame(tick);

/* ================= события ================= */

/**
 * Действие из атрибутов кнопки, которые записал act.
 * @param {DOMStringMap} data
 */
function actionFrom(data) {
  const action = /** @type {Action} */ ({ type: data['act'] });
  for (const name of /** @type {const} */ (['seat', 'theme', 'question', 'amount', 'timer'])) {
    if (data[name] !== undefined) action[name] = Number(data[name]);
  }
  if (data['vote']) action.vote = data['vote'];
  if (data['role']) action.role = /** @type {Role} */ (data['role']);
  if (data['kind']) action.kind = /** @type {Action['kind']} */ (data['kind']);
  if (data['correct']) action.correct = data['correct'] === 'true';
  return action;
}

/** Второй щелчок по «Пауза» не должен попасть в появившееся на её месте «Продолжить», мс. */
const PAUSE_GUARD = 400;

/** @param {Action['type']} type */
const isPauseBounce = (type) =>
  (type === 'pause' || type === 'resume') && Date.now() - state.pauseChangedAt < PAUSE_GUARD;

/** Сколько после отпускания ждать click того же касания, мс. */
const CLICK_DELAY = 500;

/**
 * Касания кнопки «Ответить» по pointerId: действие уже отправлено, их click отправлять нельзя.
 * isHeld — этим касанием кнопку нажали и ещё держат.
 * @type {Map<number, { type: string, isHeld: boolean }>}
 */
const presses = new Map();

/**
 * Кнопку уже держат другим пальцем (или мышью, если жмут мышью).
 * @param {string} type
 */
function isButtonHeld(type) {
  for (const press of presses.values()) if (press.isHeld && press.type === type) return true;
  return false;
}

// Гонку за кнопку честнее решать по касанию, а не по отпусканию пальца, как click.
// Прокрутку с самой кнопки начать нельзя (touch-action в app.css), поэтому любое
// касание здесь — нажатие, а прокрутка, начатая в другом месте, кнопку не заденет.
// Палец может лежать на экране, пока жмут другим, поэтому isPrimary не важен.
document.addEventListener('pointerdown', (event) => {
  const { pointerId, pointerType: type, isPrimary } = event;
  // Основное касание — первое на экране: прежние пальцы подняты, даже если об этом не сообщили.
  for (const [id, press] of presses) {
    if (id === pointerId || (isPrimary && press.type === type)) presses.delete(id);
  }
  const button = closest(event, 'button[data-act="buzz"]');
  if (event.button !== 0 || !(button instanceof HTMLButtonElement) || button.disabled) return;
  const isHeldAlready = isButtonHeld(type);
  presses.set(pointerId, { type, isHeld: !isHeldAlready });
  capturePointer(pointerId);
  if (!isHeldAlready) buzz();
});

/**
 * Кнопка под пальцем сменится при перерисовке, и об отпускании могли бы не сообщить.
 * Поэтому события касания получает элемент, который остаётся на странице.
 * @param {number} pointerId
 */
function capturePointer(pointerId) {
  try {
    app.setPointerCapture(pointerId);
  } catch {
    // Касание уже закончилось.
  }
}

/** @param {PointerEvent} event */
function endPress({ pointerId }) {
  const press = presses.get(pointerId);
  if (!press) return;
  press.isHeld = false;
  setTimeout(() => {
    // Мышь всегда с одним pointerId: за это время ею могли нажать снова.
    if (presses.get(pointerId) === press) presses.delete(pointerId);
  }, CLICK_DELAY);
}
document.addEventListener('pointerup', endPress);
// За прерванным касанием click не приходит.
document.addEventListener('pointercancel', ({ pointerId }) => presses.delete(pointerId));
document.addEventListener('lostpointercapture', (event) => {
  // Захват, который кнопка отдала странице, — ещё не конец касания.
  if (event.target === app) endPress(event);
});

/**
 * Click касания, которое уже отправлено по pointerdown. У клавиатуры и программ чтения
 * с экрана detail равен 0. Старые браузеры не сообщают, чей это click: считаем, что того же касания.
 * @param {MouseEvent} event
 */
function isPressClick(event) {
  if (presses.size === 0 || event.detail === 0) return false;
  const { pointerId } = /** @type {Partial<PointerEvent>} */ (event);
  return !pointerId || pointerId < 0 || presses.has(pointerId);
}

document.addEventListener('click', (event) => {
  const ui = closest(event, '[data-ui]');
  if (ui?.dataset['ui'] !== 'sound') allowSound(); // переключатель разрешит звук сам
  // Кнопка под пальцем могла уже смениться формой ответа, поэтому гасим click, куда бы он ни пришёл.
  if (isPressClick(event)) {
    event.preventDefault();
    return;
  }
  if (ui) {
    event.preventDefault();
    UI_ACTIONS[ui.dataset['ui'] ?? '']?.(ui.dataset);
    return;
  }
  const button = closest(event, 'button[data-act]');
  if (!(button instanceof HTMLButtonElement) || button.disabled || !state.connection) return;
  event.preventDefault();
  const action = actionFrom(button.dataset);
  if (action.type === 'buzz') buzz();
  else if (!isPauseBounce(action.type) && !isMissedThemes(event, action.type)) {
    if (action.type === 'pick') pickQuestion(action);
    else send(action);
  }
});

/** @param {DOMStringMap} data */
function joinFromList(data) {
  const name = requireName();
  if (!name) return;
  const id = need(data['id']);
  let password = '';
  if (state.rooms.get(id)?.hasPassword) {
    password = prompt('Пароль комнаты') ?? '';
    if (!password) return;
  }
  joinRoom(id, { userName: name, role: /** @type {Role} */ (data['role']), password });
}

/**
 * Копирует текст без Clipboard API: по http его нет, а выделенное поле копируется везде.
 * @param {string} text
 */
function copySelected(text) {
  const active = document.activeElement;
  const field = document.createElement('textarea');
  field.value = text;
  field.readOnly = true; // иначе на телефоне выскочит клавиатура
  field.className = 'sr-only';
  document.body.append(field);
  field.select();
  let isCopied = false;
  try {
    isCopied = document.execCommand('copy');
  } catch {
    // Копирование запрещено: покажем ссылку.
  }
  field.remove();
  if (active instanceof HTMLElement) active.focus({ preventScroll: true });
  return isCopied;
}

/** @param {string} text */
async function copyText(text) {
  // Вне HTTPS и localhost буфера обмена нет, хотя типы DOM обещают его всегда.
  const clipboard = /** @type {Clipboard | undefined} */ (navigator.clipboard);
  if (!clipboard) return copySelected(text);
  try {
    await clipboard.writeText(text);
    return true;
  } catch {
    return copySelected(text);
  }
}

async function invite() {
  const url = location.href;
  const isCopied = await copyText(url);
  // Хозяин сервера открыл игру по localhost: у друзей такая ссылка ведёт на их же компьютер.
  if (['localhost', '127.0.0.1', '[::1]'].includes(new URL(url).hostname)) {
    toast(
      'Эта ссылка работает только на вашем компьютере.\n' +
        'Откройте игру по адресу, который доступен друзьям, и пригласите оттуда.',
    );
  }
  if (isCopied) toast('Ссылка на комнату скопирована', 'info');
  else prompt('Скопируйте ссылку на комнату', url);
}

async function copyResults() {
  if (await copyText(resultsText(need(state.view)))) toast('Итоги скопированы', 'info');
  else toast('Браузер не разрешил копирование. Выделите итоги на экране или скачайте таблицу');
}

function downloadResults() {
  const csv = resultsCsv(need(state.view));
  const url = URL.createObjectURL(new Blob([csv], { type: 'text/csv;charset=utf-8' }));
  const link = document.createElement('a');
  link.href = url;
  link.download = `svoyak-${new Date().toLocaleDateString('sv-SE')}.csv`; // 2026-12-31
  link.click();
  // Не сразу: телефон сначала спрашивает, сохранять ли файл.
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}

/** @param {DOMStringMap} data */
function editScore(data) {
  const seat = Number(data['seat']);
  const view = need(state.view);
  const input = prompt(`Новый счёт игрока ${nameOf(view, seat)}`, String(need(view.seats[seat]).score)) ?? '';
  const amount = Number(input);
  if (input.trim() === '' || Number.isNaN(amount)) return;
  send({ type: 'setScore', seat, amount: Math.round(amount) });
}

/** @param {DOMStringMap} data */
function releaseSeat(data) {
  const seat = Number(data['seat']);
  const player = need(need(state.view).seats[seat]);
  const { name = '', online } = player;
  const effect = 'Игрок станет зрителем и сможет снова сесть на свободное место с тем же счётом.';
  const who = online ? `Игрок ${name} в сети.` : `Игрок ${name} ${offlineText(player)}.`;
  // Пока открыт вопрос, игрок мог вернуться: сервер сверит, кого и каким видел ведущий.
  if (confirm(`${who} Освободить место сейчас?\n\n${effect}`)) send({ type: 'freeSeat', seat, name, online });
}

/**
 * Кнопки интерфейса (data-ui): действия, которые не уходят на сервер напрямую.
 * @type {Record<string, (data: DOMStringMap) => void>}
 */
const UI_ACTIONS = {
  refreshRooms: () => (isLocked() ? undefined : loadRooms()),
  join: joinFromList,
  invite,
  copyResults,
  downloadResults,
  leave() {
    location.hash = '#/';
  },
  sound: toggleSound,
  editScore,
  freeSeat: releaseSeat,
  retryFiles,
  more: showMoreThemes,
};

/** @param {HTMLFormElement} form */
function joinFromLink(form) {
  const data = new FormData(form);
  const name = formText(data, 'userName').trim();
  if (!name) {
    toast('Введите имя');
    return;
  }
  store.name = name;
  joinRoom(need(form.dataset['id']), { userName: name, role: formRole(data), password: formText(data, 'password') });
}

function sendChat() {
  const input = get('#chatInput', HTMLInputElement);
  const text = input.value.trim();
  if (!text) return;
  send({ type: 'chat', text });
  input.value = '';
}

/** @param {string} selector */
const inputText = (selector) => get(selector, HTMLInputElement).value.trim();

/**
 * Сколько ждать ответа на запрос, прежде чем отпереть поле, или состояния с принятым ответом, прежде
 * чем спросить его снова, мс. По плохой связи запрос может висеть минутами, а время на ответ идёт.
 * Дошли обе попытки — сервер возьмёт первую.
 */
const SAY_WAIT = 4000;

/** Поле заперто: ответ в пути или уже принят. */
const isAnswerLocked = () => !!state.answer && state.answer.status !== 'open';

/**
 * Ход, в который пользователь может отправить ответ.
 * @param {View | undefined} view
 */
function answerTurn(view) {
  const q = view?.question;
  return q && !q.spoken && q.answerer >= 0 && q.answerer === view.me.seat ? view.timerId : undefined;
}

/**
 * Сверяет отправку ответа с новым состоянием; state.view ещё прежнее.
 * @param {View} view
 */
function noticeAnswer(view) {
  const turn = answerTurn(view);
  const before = answerTurn(state.view);
  // Один ход сменился другим без промежуточного состояния: начатое относилось к прежнему вопросу.
  const input = find('#sayText', HTMLInputElement);
  if (input && turn !== undefined && before !== undefined && turn !== before) input.value = '';
  const { answer } = state;
  if (!answer) return;
  if (answer.timer !== turn) {
    state.answer = undefined;
  } else if (answer.status === 'checking') {
    answer.status = 'open'; // сервер упал сразу после приёма и ответа не помнит
    toast('Ответ не сохранился на сервере. Отправьте его ещё раз');
  }
}

/**
 * @param {Answer} answer
 * @param {Answer['status']} next
 */
function setAnswer(answer, next) {
  answer.status = next;
  if (state.view) renderActions(state.view);
}

/**
 * Ждёт состояние с принятым ответом. Не пришло — открывает поток заново, всё реже, пока оно не придёт.
 * @param {Answer} answer
 * @param {number} [pause]
 */
function awaitAnswer(answer, pause = SAY_WAIT) {
  setTimeout(() => {
    if (state.answer !== answer || answer.status === 'open' || !state.connection) return;
    const { id, token, clientId } = state.connection;
    if (!state.outage) listen(id, token, clientId); // без связи новая попытка уже назначена
    awaitAnswer(answer, Math.min(pause * 2, RETRY_MAX));
  }, pause);
}

/**
 * Отправляет устный ответ. Не дошёл — текст остаётся в поле, и его можно отправить снова.
 * Прежний запрос при этом может быть ещё жив: его неудача уже не важна, а то, что он принят, — важно.
 */
async function sayAnswer() {
  const timer = answerTurn(state.view);
  if (timer === undefined || !state.connection || isAnswerLocked()) return;
  const text = inputText('#sayText');
  if (!text) {
    toast('Напишите ответ');
    return;
  }
  const answer = (state.answer ??= { timer, attempts: 0, status: 'open' });
  const attempt = ++answer.attempts;
  /** @param {string} problem */
  const fail = (problem) => {
    if (state.answer !== answer || attempt !== answer.attempts || answer.status !== 'pending') return;
    toast(problem);
    setAnswer(answer, 'open');
  };
  setAnswer(answer, 'pending');
  const unlock = setTimeout(() => fail('Сервер не отвечает. Попробуйте отправить ещё раз'), SAY_WAIT);
  try {
    await perform({ type: 'say', text, timer });
  } catch (error) {
    if (!(error instanceof AnswerSentError)) {
      fail(errorText(error));
      return;
    }
  } finally {
    clearTimeout(unlock);
  }
  if (state.answer !== answer || answer.status === 'accepted' || answer.status === 'checking') return;
  setAnswer(answer, 'accepted');
  awaitAnswer(answer);
}

/**
 * Обработчики форм (data-form).
 * @type {Record<string, (form: HTMLFormElement) => void>}
 */
const FORMS = {
  create: createRoom,
  hostKey: enterHostKey,
  join: joinFromLink,
  chat: sendChat,
  bid: () => send({ type: 'bid', kind: 'raise', amount: Number(inputText('#bidAmount')) }),
  stake: () => send({ type: 'stake', amount: Number(inputText('#stakeAmount')) }),
  written: () => send({ type: 'writeAnswer', text: inputText('#writtenAnswer') }),
  say: sayAnswer,
};

document.addEventListener('submit', (event) => {
  const form = closest(event, 'form[data-form]');
  if (!(form instanceof HTMLFormElement)) return;
  event.preventDefault();
  FORMS[form.dataset['form'] ?? '']?.(form);
});

// Пробел — игровая кнопка (если фокус не в поле ввода).
document.addEventListener('keydown', (event) => {
  const { view } = state;
  if (
    event.code !== 'Space' ||
    view?.phase !== 'question' ||
    view.me.seat < 0 ||
    closest(event, 'input, textarea, select')
  )
    return;
  event.preventDefault();
  if (!event.repeat) buzz();
});

route();
