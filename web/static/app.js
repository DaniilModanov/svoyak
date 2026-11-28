// Свояк — веб-клиент. Без сборки и зависимостей.
// Состояние приходит с сервера целиком (SSE), клиент только рисует и шлёт действия.
'use strict';

/* ================= утилиты ================= */

const $ = (sel, el = document) => el.querySelector(sel);
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const app = $('#app');

const store = {
  get name() { return localStorage.getItem('svoyak:name') || ''; },
  set name(v) { localStorage.setItem('svoyak:name', v); },
  token(id) { return localStorage.getItem('svoyak:room:' + id); },
  setToken(id, t) { localStorage.setItem('svoyak:room:' + id, t); },
  clearToken(id) { localStorage.removeItem('svoyak:room:' + id); },
};

async function api(method, url, body) {
  const opt = { method, headers: {} };
  if (body !== undefined) {
    opt.headers['Content-Type'] = 'application/json';
    opt.body = JSON.stringify(body);
  }
  const res = await fetch(url, opt);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || `Ошибка сервера (${res.status})`);
  return data;
}

function toast(msg, kind = 'error') {
  const el = document.createElement('div');
  el.className = `toast ${kind}`;
  el.textContent = msg;
  $('#toasts').append(el);
  setTimeout(() => el.remove(), msg.includes('\n') ? 10000 : 3500);
}

function upload(file, onProgress) {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    const fd = new FormData();
    fd.append('file', file);
    xhr.open('POST', '/api/packs');
    xhr.upload.onprogress = (e) => e.lengthComputable && onProgress(e.loaded / e.total);
    xhr.onload = () => {
      let data = {};
      try { data = JSON.parse(xhr.responseText); } catch { /* пусто */ }
      if (xhr.status === 200) resolve(data);
      else reject(new Error(data.error || 'Не удалось загрузить пакет'));
    };
    xhr.onerror = () => reject(new Error('Сеть недоступна'));
    xhr.send(fd);
  });
}

/* ================= маршрутизация ================= */

let homeTimer = null;

function route() {
  clearInterval(homeTimer);
  closeRoom();
  const m = location.hash.match(/^#\/room\/([\w-]+)/);
  if (m) openRoom(m[1]);
  else renderHome();
}
window.addEventListener('hashchange', route);

/* ================= главная ================= */

let roomsById = {};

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
        <form class="form" data-form="create">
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
              <input class="input" type="number" name="maxPlayers" min="1" max="12" value="3">
            </label>
            <label class="field"><span>Пароль (необязательно)</span>
              <input class="input" type="text" name="password" maxlength="40" autocomplete="off">
            </label>
          </div>
          <fieldset class="field" style="border:0;padding:0;margin:0">
            <legend class="hint" style="margin-bottom:4px">Ваша роль</legend>
            <div class="segmented">
              <label><input type="radio" name="role" value="showman" checked><span>Ведущий</span></label>
              <label><input type="radio" name="role" value="player"><span>Игрок</span></label>
            </div>
          </fieldset>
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
  $('#userName').addEventListener('change', (e) => { store.name = e.target.value.trim(); });
  loadPacks();
  loadRooms();
  homeTimer = setInterval(loadRooms, 4000);
}

async function loadPacks() {
  const sel = $('#packSelect');
  try {
    const packs = await api('GET', '/api/packs');
    const ok = packs.filter((p) => !p.error);
    sel.innerHTML = ok.length
      ? ok.map((p) => `<option value="${esc(p.id)}">${esc(p.name)} — ${p.rounds} раунд., ${p.questions} вопр.</option>`).join('')
      : '<option value="">Нет пакетов — загрузите .siq</option>';
  } catch (e) {
    sel.innerHTML = '<option value="">Не удалось получить список</option>';
  }
}

const PHASE_SHORT = { lobby: 'Набор игроков', gameOver: 'Игра окончена' };

async function loadRooms() {
  const list = $('#roomList');
  if (!list) return;
  try {
    const rooms = await api('GET', '/api/rooms');
    roomsById = Object.fromEntries(rooms.map((r) => [r.id, r]));
    if (!rooms.length) {
      list.innerHTML = '<p class="empty">Пока никто не играет. Создайте первую комнату.</p>';
      return;
    }
    list.innerHTML = rooms.map((r) => {
      const mine = !!store.token(r.id);
      const full = r.players >= r.maxPlayers;
      const status = PHASE_SHORT[r.phase] || 'Идёт игра';
      return `
      <article class="room-item">
        <div>
          <div class="title">${esc(r.name)}</div>
          <div class="meta">${esc(r.packName)}</div>
        </div>
        <div class="row">
          <span class="badge ${r.phase !== 'lobby' && r.phase !== 'gameOver' ? 'live' : ''}">${status}</span>
          <span class="badge">Игроки ${r.players}/${r.maxPlayers}</span>
          <span class="badge">${r.hasShowman ? 'Ведущий есть' : 'Нет ведущего'}</span>
          ${r.hasPassword ? '<span class="badge">С паролем</span>' : ''}
        </div>
        <div class="row">
          ${mine
            ? `<a class="btn primary small" href="#/room/${esc(r.id)}">Вернуться в игру</a>`
            : `<button class="btn primary small" data-ui="join" data-id="${esc(r.id)}" data-role="player" ${full ? 'disabled' : ''}>Играть</button>
               ${r.hasShowman ? '' : `<button class="btn small" data-ui="join" data-id="${esc(r.id)}" data-role="showman">Вести</button>`}
               <button class="btn small ghost" data-ui="join" data-id="${esc(r.id)}" data-role="viewer">Смотреть</button>`}
        </div>
      </article>`;
    }).join('');
  } catch {
    list.innerHTML = '<p class="empty">Сервер недоступен</p>';
  }
}

function requireName() {
  const input = $('#userName');
  const name = (input ? input.value : store.name).trim();
  if (!name) {
    toast('Сначала введите имя');
    input?.focus();
    return null;
  }
  store.name = name;
  return name;
}

async function createRoom(form) {
  const name = requireName();
  if (!name) return;
  const fd = new FormData(form);
  const btn = $('#createBtn');
  btn.disabled = true;
  try {
    let packId = fd.get('packId');
    const file = $('#packFile').files[0];
    if (file) {
      const bar = $('#uploadProgress');
      bar.hidden = false;
      btn.textContent = 'Загружаю пакет…';
      const info = await upload(file, (p) => { bar.firstElementChild.style.width = `${Math.round(p * 100)}%`; });
      packId = info.id;
    }
    if (!packId) throw new Error('Выберите или загрузите пакет');
    const res = await api('POST', '/api/rooms', {
      userName: name,
      roomName: fd.get('roomName'),
      password: fd.get('password'),
      packId,
      maxPlayers: Number(fd.get('maxPlayers')) || 3,
      role: fd.get('role'),
    });
    store.setToken(res.roomId, res.token);
    location.hash = `#/room/${res.roomId}`;
  } catch (e) {
    toast(e.message);
    btn.disabled = false;
    btn.textContent = 'Создать комнату';
  }
}

async function joinRoom(id, role, userName, password) {
  try {
    const res = await api('POST', `/api/rooms/${id}/join`, { userName, role, password });
    store.setToken(id, res.token);
    if (location.hash === `#/room/${id}`) route();
    else location.hash = `#/room/${id}`;
  } catch (e) {
    toast(e.message);
  }
}

/* ================= вход по ссылке ================= */

async function renderJoin(id) {
  let info;
  try {
    info = (await api('GET', `/api/rooms/${id}`)).room;
  } catch (e) {
    return renderGone(e.message);
  }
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
      ${info.hasPassword ? `<label class="field"><span>Пароль комнаты</span><input class="input" name="password" type="password" required></label>` : ''}
      <fieldset class="field" style="border:0;padding:0;margin:0">
        <legend class="hint" style="margin-bottom:4px">Роль</legend>
        <div class="segmented">
          <label><input type="radio" name="role" value="player" ${info.players < info.maxPlayers ? 'checked' : 'disabled'}><span>Игрок</span></label>
          <label><input type="radio" name="role" value="showman" ${info.hasShowman ? 'disabled' : ''}><span>Ведущий</span></label>
          <label><input type="radio" name="role" value="viewer" ${info.players >= info.maxPlayers ? 'checked' : ''}><span>Зритель</span></label>
        </div>
      </fieldset>
      <button class="btn primary" type="submit">Войти в комнату</button>
      <a href="#/" class="hint">← На главную</a>
    </form>
  </div>`;
}

function renderGone(msg) {
  app.innerHTML = `
  <div class="card join-card">
    <h2>${esc(msg || 'Комната не найдена')}</h2>
    <p class="hint">Возможно, игра закончилась и комната удалена.</p>
    <a class="btn primary" href="#/">На главную</a>
  </div>`;
}

/* ================= игровая комната ================= */

let R = null;   // { id, token, es }
let S = null;   // последнее состояние с сервера
let offset = 0; // serverNow − Date.now()

async function openRoom(id) {
  const token = store.token(id);
  if (!token) return renderJoin(id);
  try {
    const info = await api('GET', `/api/rooms/${id}?token=${encodeURIComponent(token)}`);
    if (!info.member) {
      store.clearToken(id);
      return renderJoin(id);
    }
  } catch (e) {
    return renderGone(e.message);
  }
  connect(id, token);
}

function closeRoom() {
  if (R?.es) R.es.close();
  R = null;
  S = null;
}

function connect(id, token) {
  app.innerHTML = `
  <div class="game">
    <header class="topbar" id="r-top"></header>
    <main class="stage-wrap">
      <div class="timer" aria-hidden="true"><div id="r-timer"></div></div>
      <div class="stage" id="r-stage"><div class="center"><p class="stage-sub">Подключение…</p></div></div>
    </main>
    <section class="players" id="r-players" aria-label="Игроки"></section>
    <section class="actions" id="r-actions" aria-label="Ваши действия"></section>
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

  const es = new EventSource(`/api/rooms/${id}/events?token=${encodeURIComponent(token)}`);
  R = { id, token, es };
  es.onmessage = (e) => {
    S = JSON.parse(e.data);
    offset = S.serverNow - Date.now();
    renderRoom();
  };
  es.onerror = () => {
    if (es.readyState === EventSource.CLOSED && R?.es === es) {
      closeRoom();
      openRoom(id);
    }
  };
}

async function send(action) {
  if (!R) return;
  try {
    await api('POST', `/api/rooms/${R.id}/action?token=${encodeURIComponent(R.token)}`, action);
  } catch (e) {
    toast(e.message);
  }
}

// patch заменяет разметку области, только если она изменилась,
// сохраняя введённые значения и фокус. Так медиа в вопросе не перезапускается.
function patch(el, html) {
  if (!el || el._html === html) return;
  const keep = {};
  el.querySelectorAll('[data-keep]').forEach((i) => { keep[i.id] = i.value; });
  const active = el.contains(document.activeElement) ? document.activeElement.id : '';
  el.innerHTML = html;
  el._html = html;
  for (const [id, v] of Object.entries(keep)) {
    const i = el.querySelector('#' + CSS.escape(id));
    if (i && v !== '') i.value = v;
  }
  if (active) el.querySelector('#' + CSS.escape(active))?.focus();
}

/* ---------- помощники по состоянию ---------- */

const isShowman = () => S.me.role === 'showman';
const mySeat = () => S.me.seat;
const nameOf = (i) => S.seats[i]?.name || '—';
const fmt = (n) => Number(n).toLocaleString('ru-RU');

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

function renderRoom() {
  if (!S) return;
  document.title = `${S.room.name} — Свояк`;
  patch($('#r-top'), topHtml());
  patch($('#r-stage'), stageHtml());
  patch($('#r-players'), playersHtml());
  patch($('#r-actions'), actionsHtml());
  patch($('#r-side'), sideHtml());
  renderFeed();

  const q = S.question;
  $('#r-stage').classList.toggle('armed', S.phase === 'question' && !!q?.buttonsOpen);
}

function topHtml() {
  const parts = [S.pack.name];
  if (S.round) parts.push(S.round.name);
  parts.push(PHASE_LABEL[S.phase] || '');
  return `
    <div class="brand" aria-hidden="true">СВОЯК</div>
    <div class="info"><strong>${esc(S.room.name)}</strong><span>${esc(parts.join(' · '))}</span></div>
    <button class="btn small ghost" data-ui="invite">Пригласить</button>
    <button class="btn small" data-ui="leave">Выйти</button>`;
}

function contentHtml(items) {
  if (!items || !items.length) return '<p class="q-replic">Слушайте ведущего</p>';
  return items.map((c) => {
    switch (c.kind) {
      case 'text':
        return c.placement === 'replic'
          ? `<p class="q-replic">${esc(c.text)}</p>`
          : `<p class="q-text">${esc(c.text).replace(/\n/g, '<br>')}</p>`;
      case 'image':
        return `<img class="q-media" src="${esc(c.url)}" alt="Изображение к вопросу">`;
      case 'audio':
        return `<audio class="q-audio" src="${esc(c.url)}" controls autoplay></audio>`;
      case 'video':
        return `<video class="q-media" src="${esc(c.url)}" controls autoplay playsinline></video>`;
      case 'html':
        return `<iframe class="q-frame" src="${esc(c.url)}" sandbox="allow-scripts" title="Материал вопроса"></iframe>`;
      default:
        return '';
    }
  }).join('');
}

function qHead(q, titleOverride) {
  const price = titleOverride ?? (q.price ? fmt(q.price) : '');
  return `
    <div class="q-head">
      <span class="theme-name">${esc(q.theme)}</span>
      <span class="row">${q.kindLabel ? `<span class="q-kind">${esc(q.kindLabel)}</span>` : ''}<span class="price">${esc(price)}</span></span>
    </div>`;
}

function stageHtml() {
  const q = S.question;
  switch (S.phase) {
    case 'lobby': return lobbyHtml();
    case 'roundIntro':
      return `<div class="center">
        <div class="stage-title">${esc(S.round.name)}</div>
        <div class="themes-list">${S.round.themes.map((t) => `<span class="chip">${esc(t.name)}</span>`).join('')}</div>
      </div>`;
    case 'choose': return boardHtml();
    case 'secretTransfer':
      return `<div class="center">
        <span class="q-kind">${esc(q.kindLabel)}</span>
        <div class="stage-title">Кот в мешке</div>
        <p class="stage-sub">Тема: ${esc(q.theme)}</p>
        <p class="stage-sub">${esc(nameOf(S.chooser))} отдаёт вопрос другому игроку</p>
      </div>`;
    case 'secretPrice':
      return `<div class="center">
        <div class="stage-title">Кот в мешке</div>
        <p class="stage-sub">Вопрос достался игроку ${esc(nameOf(S.secret.recipient))}. Он выбирает цену</p>
      </div>`;
    case 'auction': {
      const a = S.auction;
      return `<div class="center">
        <span class="q-kind">${esc(q.kindLabel)}</span>
        <p class="stage-sub">Тема: ${esc(q.theme)}</p>
        <div class="big-number">${fmt(a.amount)}</div>
        <p class="stage-sub">${a.leader >= 0 ? `Лидирует ${esc(nameOf(a.leader))}${a.allIn ? ' — ва-банк' : ''}` : 'Ставок ещё нет'}</p>
        <div class="bid-list">${a.bids.map((b) => `<span class="chip">${esc(nameOf(b.seat))}: ${b.pass ? 'пас' : fmt(b.amount)}</span>`).join('')}</div>
      </div>`;
    }
    case 'question':
      return qHead(q) + `<div class="q-body">${contentHtml(q.content)}</div>`;
    case 'written':
      return qHead(q, S.written.final ? 'Финал' : undefined) + `<div class="q-body">${contentHtml(q.content)}</div>`;
    case 'writtenJudge': return writtenJudgeHtml();
    case 'answer':
      return qHead(q) + `<div class="q-body">
        <div class="answer-label">Правильный ответ</div>
        <div class="answer-text">${esc((q.right || []).join(' / ') || '—')}</div>
        ${q.answerContent?.length ? contentHtml(q.answerContent) : ''}
        ${q.comment ? `<p class="q-replic">${esc(q.comment)}</p>` : ''}
      </div>`;
    case 'finalRemove': {
      const can = isShowman() || mySeat() === S.final.turn;
      return `<div class="center">
        <div class="stage-title">Финал</div>
        <p class="stage-sub">Тему убирает ${esc(nameOf(S.final.turn))}</p>
        <div class="final-themes">${S.round.themes.map((t, i) => t.removed
          ? `<div class="final-theme removed">${esc(t.name)}</div>`
          : can ? `<button class="final-theme" data-act="removeTheme" data-theme="${i}" aria-label="Убрать тему ${esc(t.name)}">${esc(t.name)}</button>`
            : `<div class="final-theme">${esc(t.name)}</div>`).join('')}</div>
      </div>`;
    }
    case 'finalStake':
      return `<div class="center">
        <p class="stage-sub">Финальная тема</p>
        <div class="stage-title">${esc(S.round.themes[S.final.theme]?.name || '')}</div>
        <p class="stage-sub">Участники делают ставки</p>
      </div>`;
    case 'gameOver': {
      const rows = S.seats.filter((s) => !s.empty).sort((a, b) => b.score - a.score);
      return `<div class="center">
        <div class="stage-title">Игра окончена</div>
        <div class="results">${rows.map((s) => `<div class="result-row"><span>${esc(s.name)}</span><b>${fmt(s.score)}</b></div>`).join('') || '<p class="stage-sub">Игроков нет</p>'}</div>
      </div>`;
    }
  }
  return '';
}

function lobbyHtml() {
  const me = S.me;
  const showmanSeat = S.showman
    ? `<div class="seat taken showman"><div class="role">Ведущий</div><div class="who">${esc(S.showman.name)}</div><div class="hint">${S.showman.online ? 'в сети' : 'не в сети'}</div></div>`
    : `<div class="seat showman"><div class="role">Ведущий</div><div class="who">Свободно</div>
        <button class="btn small" data-act="seat" data-role="showman">Стать ведущим</button></div>`;
  const seats = S.seats.map((s) => s.empty
    ? `<div class="seat"><div class="role">Игрок ${s.index + 1}</div><div class="who">Свободно</div>
        <button class="btn small" data-act="seat" data-role="player" data-seat="${s.index}">Сесть сюда</button></div>`
    : `<div class="seat taken"><div class="role">Игрок ${s.index + 1}</div><div class="who">${esc(s.name)}${s.isMe ? ' (вы)' : ''}</div><div class="hint">${s.online ? 'в сети' : 'не в сети'}</div></div>`).join('');
  return `<div class="lobby">
    <div class="pack-card">
      ${S.pack.logo ? `<img src="${esc(S.pack.logo)}" alt="Обложка пакета «${esc(S.pack.name)}»">` : ''}
      <h3>${esc(S.pack.name)}</h3>
      ${S.pack.authors?.length ? `<p class="hint">Автор: ${esc(S.pack.authors.join(', '))}</p>` : ''}
      <ol>${S.pack.rounds.map((r) => `<li>${esc(r)}</li>`).join('')}</ol>
    </div>
    <div>
      <h2>Места за столом</h2>
      <div class="seat-grid">${showmanSeat}${seats}</div>
      <div class="row" style="margin-top:16px">
        <span class="hint">Зрители: ${S.viewers.length ? esc(S.viewers.map((v) => v.name).join(', ')) : 'нет'}</span>
        ${me.role !== 'viewer' ? '<button class="btn small ghost" data-act="seat" data-role="viewer">Стать зрителем</button>' : ''}
      </div>
    </div>
  </div>`;
}

function boardHtml() {
  const themes = S.round.themes;
  const cols = Math.max(1, ...themes.map((t) => t.questions.length));
  const can = isShowman() || (mySeat() >= 0 && mySeat() === S.chooser);
  const cells = themes.map((t, ti) => {
    let row = `<div class="theme">${esc(t.name)}</div>`;
    for (let qi = 0; qi < cols; qi++) {
      const c = t.questions[qi];
      if (!c) row += '<div class="cell blank"></div>';
      else if (c.played) row += '<div class="cell played" aria-hidden="true"></div>';
      else if (can) row += `<button class="cell" data-act="pick" data-theme="${ti}" data-question="${qi}" aria-label="${esc(t.name)} за ${c.price}">${fmt(c.price)}</button>`;
      else row += `<div class="cell">${fmt(c.price)}</div>`;
    }
    return row;
  }).join('');
  return `<div class="board" style="--cols:${cols}" role="grid" aria-label="Табло раунда">${cells}</div>`;
}

function writtenJudgeHtml() {
  const q = S.question;
  const sm = isShowman();
  const rows = S.written.participants.map((i) => {
    const s = S.seats[i];
    const v = s.verdict;
    const cls = v === 1 ? 'v-ok' : v === -1 ? 'v-bad' : '';
    const stake = s.stake != null ? ` · ${fmt(s.stake)}` : '';
    return `<div class="written-row ${cls}">
      <div class="who">${esc(s.name)}<div class="hint">${esc(stake.replace(' · ', 'ставка '))}</div></div>
      <div class="what">${s.answer ? esc(s.answer) : '<span class="hint">нет ответа</span>'}</div>
      ${sm
        ? `<button class="btn small ok" data-act="judgeWritten" data-seat="${i}" data-correct="true" aria-pressed="${v === 1}">Верно</button>
           <button class="btn small bad" data-act="judgeWritten" data-seat="${i}" data-correct="false" aria-pressed="${v === -1}">Неверно</button>`
        : v ? `<span class="verdict ${v === 1 ? 'ok' : 'bad'}">${v === 1 ? 'Верно' : 'Неверно'}</span>` : ''}
    </div>`;
  }).join('');
  return qHead(q, S.written.final ? 'Финал' : undefined) + `<div class="q-body">
    <div class="answer-label">Правильный ответ</div>
    <div class="answer-text">${esc((q.right || []).join(' / '))}</div>
    <div class="written-list">${rows}</div>
  </div>`;
}

function playerStatus(s) {
  const q = S.question;
  switch (S.phase) {
    case 'choose': return s.index === S.chooser ? 'выбирает вопрос' : '';
    case 'secretTransfer': return s.index === S.chooser ? 'отдаёт кота' : '';
    case 'secretPrice': return s.index === S.secret.recipient ? 'выбирает цену' : '';
    case 'auction': {
      const b = S.auction.bids.find((x) => x.seat === s.index);
      if (S.auction.turn === s.index) return 'делает ставку…';
      return b ? (b.pass ? 'пас' : `ставка ${fmt(b.amount)}`) : '';
    }
    case 'question':
      if (q.answerer === s.index) return 'отвечает';
      if (q.fixed === s.index) return 'отвечает после чтения';
      return s.tried ? 'уже отвечал' : '';
    case 'written': return s.participant ? (s.answerSet ? 'ответ записан' : 'пишет ответ…') : '';
    case 'finalRemove': return S.final.turn === s.index ? 'убирает тему' : '';
    case 'finalStake': return s.participant ? (s.stake != null && s.stakeSet ? `ставка ${fmt(s.stake)}` : s.stakeSet ? 'ставка сделана' : 'думает…') : 'не в финале';
  }
  return '';
}

function playersHtml() {
  if (S.phase === 'lobby') return '';
  const q = S.question;
  return S.seats.filter((s) => !s.empty).map((s) => {
    const cls = ['player'];
    if (s.isMe) cls.push('me');
    if (!s.online) cls.push('offline');
    if (S.chooser === s.index && ['choose', 'secretTransfer', 'auction'].includes(S.phase)) cls.push('chooser');
    if (S.phase === 'question' && (q.answerer === s.index)) cls.push('answering');
    if (S.phase === 'auction' && S.auction.turn === s.index) cls.push('answering');
    if (S.phase === 'question' && s.tried) cls.push('tried');
    return `<div class="${cls.join(' ')}">
      <div class="name">${esc(s.name)}${s.isMe ? ' (вы)' : ''}</div>
      <div class="score ${s.score < 0 ? 'neg' : ''}">${fmt(s.score)}</div>
      <div class="status">${esc(playerStatus(s))}</div>
      ${isShowman() ? `<button class="btn small ghost edit" data-ui="editScore" data-seat="${s.index}" aria-label="Изменить счёт игрока ${esc(s.name)}">±</button>` : ''}
    </div>`;
  }).join('');
}

function answerBox(q) {
  if (!q?.right) return '';
  return `<div class="answer-box">Ответ: <b>${esc(q.right.join(' / '))}</b>
    ${q.wrong?.length ? `<div class="hint">Неверные: ${esc(q.wrong.join(' / '))}</div>` : ''}
    ${q.comment ? `<div class="hint">${esc(q.comment)}</div>` : ''}</div>`;
}

function actionsHtml() {
  const sm = isShowman();
  const seat = mySeat();
  const q = S.question;
  const status = (t) => `<div class="status-line">${t}</div>`;

  switch (S.phase) {
    case 'lobby': {
      if (!(S.me.isHost || sm)) return status('Ждём, когда ведущий начнёт игру');
      const missing = [];
      if (!S.showman) missing.push('нужен ведущий');
      if (!S.seats.some((s) => !s.empty)) missing.push('нужен хотя бы один игрок');
      return `<div class="row">
        <button class="btn primary" data-act="start" ${missing.length ? 'disabled' : ''}>Начать игру</button>
        <span class="hint">${missing.length ? esc(missing.join(', ')) : 'Отправьте друзьям ссылку кнопкой «Пригласить»'}</span>
      </div>`;
    }
    case 'roundIntro':
      return `<div class="row">${status(`Начинается раунд «${esc(S.round.name)}»`)}${sm ? '<button class="btn" data-act="next">Далее</button>' : ''}</div>`;
    case 'choose': {
      const mine = seat >= 0 && seat === S.chooser;
      return `<div class="row">
        ${status(mine ? 'Ваш ход — выберите вопрос на табло' : `Вопрос выбирает ${esc(nameOf(S.chooser))}`)}
        ${sm ? '<span class="hint">Ведущий может выбрать вопрос за игрока</span><button class="btn small ghost" data-act="nextRound">Завершить раунд</button>' : ''}
      </div>`;
    }
    case 'secretTransfer': {
      if (!(sm || seat === S.chooser)) return status(`${esc(nameOf(S.chooser))} решает, кому отдать кота`);
      return `<div class="row">${status('Кому отдать кота?')}
        ${S.secret.candidates.map((i) => `<button class="btn" data-act="transfer" data-seat="${i}">${esc(nameOf(i))}</button>`).join('')}</div>`;
    }
    case 'secretPrice': {
      const rc = S.secret.recipient;
      if (!(sm || seat === rc)) return status(`${esc(nameOf(rc))} выбирает цену вопроса`);
      return `<div class="row">${status('Выберите цену вопроса')}
        ${S.secret.options.map((v) => `<button class="btn" data-act="secretPrice" data-amount="${v}">${fmt(v)}</button>`).join('')}</div>`;
    }
    case 'auction': {
      const a = S.auction;
      if (!(sm || seat === a.turn)) return status(`Ставку делает ${esc(nameOf(a.turn))}`);
      const score = S.seats[a.turn].score;
      const first = a.leader < 0;
      const min = first ? a.amount : a.amount + 100;
      const canPass = !(first && a.turn === S.chooser);
      return `<div>${status(sm && seat !== a.turn ? `Ставка за игрока ${esc(nameOf(a.turn))} (счёт ${fmt(score)})` : `Ваша ставка. Счёт: ${fmt(score)}`)}</div>
        <form class="inline-form" data-form="bid">
          <label class="sr-only" for="bidAmount">Сумма ставки</label>
          <input class="input" type="number" id="bidAmount" data-keep min="${min}" step="100" value="${min}" ${a.allIn ? 'disabled' : ''}>
          <button class="btn primary" type="submit" ${a.allIn ? 'disabled' : ''}>Поставить</button>
          <button class="btn" type="button" data-act="bid" data-kind="allin" ${score > (first ? a.amount - 1 : a.amount) ? '' : 'disabled'}>Ва-банк (${fmt(score)})</button>
          ${canPass ? '<button class="btn ghost" type="button" data-act="bid" data-kind="pass">Пас</button>' : ''}
        </form>`;
    }
    case 'question': {
      const spoken = q.spoken ? `<div class="spoken">${esc(nameOf(q.answerer))}: «${esc(q.spoken)}»</div>` : '';
      if (sm) {
        let ctl;
        if (q.reading) ctl = `${status('Идёт чтение вопроса')}<button class="btn" data-act="openButtons">${q.fixed >= 0 ? 'Дать слово игроку' : 'Открыть кнопки'}</button>`;
        else if (q.answerer >= 0) ctl = `${status(`Отвечает ${esc(nameOf(q.answerer))}`)}
          <button class="btn ok" data-act="judge" data-correct="true">Верно +${fmt(q.price)}</button>
          <button class="btn bad" data-act="judge" data-correct="false">Неверно${q.noRisk ? '' : ` −${fmt(q.price)}`}</button>`;
        else ctl = status('Кнопки открыты — ждём нажатия');
        return `${answerBox(q)}${spoken}<div class="row">${ctl}<button class="btn small ghost" data-act="skip">Показать ответ</button></div>`;
      }
      if (seat < 0) return spoken + status(q.answerer >= 0 ? `Отвечает ${esc(nameOf(q.answerer))}` : 'Идёт вопрос');
      if (q.answerer === seat) {
        return `${status('Ваш ответ! Скажите его вслух или напишите — ведущий проверит')}
          <form class="inline-form" data-form="say">
            <label class="sr-only" for="sayText">Ваш ответ</label>
            <input class="input" id="sayText" data-keep maxlength="200" placeholder="Ваш ответ" autocomplete="off" autofocus>
            <button class="btn primary" type="submit">Отправить</button>
          </form>${spoken}`;
      }
      if (q.fixed >= 0) {
        return spoken + status(q.fixed === seat ? 'Вы отвечаете на этот вопрос, когда закончится чтение' : `Отвечает ${esc(nameOf(q.fixed))}`);
      }
      const me = S.seats[seat];
      let label = 'Ответить';
      let disabled = false;
      if (me.tried) { label = 'Вы уже отвечали'; disabled = true; }
      else if (q.answerer >= 0) { label = `Отвечает ${nameOf(q.answerer)}`; disabled = true; }
      else if (!q.buttonsOpen) label = 'Ждите — рано жать';
      return `${spoken}<button class="buzz ${q.buttonsOpen && !disabled ? 'armed' : ''}" data-act="buzz" ${disabled ? 'disabled' : ''}>${esc(label)}</button>
        <p class="hint">Пробел — тоже кнопка. Нажатие до того, как рамка табло загорится, — фальстарт и блокировка на секунду.</p>`;
    }
    case 'written': {
      const parts = S.written.participants;
      if (sm) {
        const done = parts.filter((i) => S.seats[i].answerSet).length;
        return `${answerBox(q)}<div class="row">${status(`Ответили ${done} из ${parts.length}`)}<button class="btn" data-act="next">Завершить приём ответов</button></div>`;
      }
      if (seat >= 0 && parts.includes(seat)) {
        const me = S.seats[seat];
        return `<div>${status(S.written.final ? `Ваша ставка: ${fmt(me.stake ?? 0)}. Напишите ответ` : `Напишите ответ. Цена: ${fmt(q.price)}`)}</div>
          <form class="inline-form" data-form="written">
            <label class="sr-only" for="writtenAnswer">Ваш ответ</label>
            <input class="input" id="writtenAnswer" data-keep maxlength="200" placeholder="Ваш ответ" autocomplete="off" value="${esc(me.answer ?? '')}">
            <button class="btn primary" type="submit">${me.answerSet ? 'Изменить' : 'Отправить'}</button>
          </form>
          ${me.answerSet ? '<p class="hint">Ответ принят. Его можно изменить, пока идёт время.</p>' : ''}`;
      }
      return status('Участники пишут ответы');
    }
    case 'writtenJudge':
      return sm ? `${answerBox(q)}${status('Отметьте каждый ответ на табло: верно или неверно')}` : status('Ведущий проверяет ответы');
    case 'answer':
      return `<div class="row">${status('Правильный ответ на табло')}${sm ? '<button class="btn primary" data-act="next">Дальше</button>' : ''}</div>`;
    case 'finalRemove': {
      const t = S.final.turn;
      if (sm || seat === t) return status(sm && seat !== t ? `Уберите тему за игрока ${esc(nameOf(t))}` : 'Нажмите на тему, которую хотите убрать');
      return status(`Тему убирает ${esc(nameOf(t))}`);
    }
    case 'finalStake': {
      const parts = S.final.participants;
      if (sm) {
        const done = parts.filter((i) => S.seats[i].stakeSet).length;
        return `<div class="row">${status(`Ставки: ${done} из ${parts.length}`)}<button class="btn" data-act="next">К вопросу (остальным — ставка 1)</button></div>`;
      }
      if (seat >= 0 && parts.includes(seat)) {
        const me = S.seats[seat];
        if (me.stakeSet) return status(`Ставка сделана: ${fmt(me.stake)}. Ждём остальных`);
        return `<div>${status(`Ваш счёт: ${fmt(me.score)}. Ставка от 1 до ${fmt(me.score)}`)}</div>
          <form class="inline-form" data-form="stake">
            <label class="sr-only" for="stakeAmount">Ставка</label>
            <input class="input" type="number" id="stakeAmount" data-keep min="1" max="${me.score}" value="${me.score}">
            <button class="btn primary" type="submit">Сделать ставку</button>
          </form>`;
      }
      return status(seat >= 0 ? 'Вы не участвуете в финале — нужен положительный счёт' : 'Участники делают ставки');
    }
    case 'gameOver':
      return `<div class="row">${S.me.isHost || sm ? '<button class="btn primary" data-act="restart">Сыграть ещё раз</button>' : ''}<a class="btn" href="#/">На главную</a></div>`;
  }
  return '';
}

function sideHtml() {
  const sm = S.showman;
  return `
    <div class="role">Ведущий</div>
    <div class="who">${sm ? esc(sm.name) + (sm.online ? '' : ' <span class="hint">· не в сети</span>') : '<span class="hint">не назначен</span>'}</div>
    <div class="viewers">Зрители: ${S.viewers.length ? esc(S.viewers.map((v) => v.name).join(', ')) : 'нет'}</div>
    ${!sm && S.me.role === 'viewer' && S.phase !== 'lobby' ? '<button class="btn small" data-act="seat" data-role="showman">Стать ведущим</button>' : ''}
    ${S.me.role === 'viewer' && S.phase !== 'lobby' && S.seats.some((s) => s.empty)
      ? `<button class="btn small" data-act="seat" data-role="player" data-seat="${S.seats.find((s) => s.empty).index}">Сесть за свободное место</button>` : ''}`;
}

function renderFeed() {
  const el = $('#r-feed');
  const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
  const html = S.feed.map((e) => e.kind === 'chat'
    ? `<div class="msg"><b>${esc(e.author)}:</b> ${esc(e.text)}</div>`
    : `<div class="sys">${esc(e.text)}</div>`).join('');
  if (el._html !== html) {
    el.innerHTML = html;
    el._html = html;
    if (atBottom) el.scrollTop = el.scrollHeight;
  }
}

/* ---------- таймер ---------- */

function tick() {
  const bar = $('#r-timer');
  if (bar && S) {
    if (S.deadline && S.deadlineDur) {
      const left = Math.max(0, S.deadline - (Date.now() + offset));
      bar.style.width = `${(left / S.deadlineDur) * 100}%`;
      bar.parentElement.classList.toggle('low', left < 3000);
    } else {
      bar.style.width = '0';
    }
  }
  requestAnimationFrame(tick);
}
requestAnimationFrame(tick);

/* ================= события ================= */

function payloadFrom(ds) {
  const a = { type: ds.act };
  for (const k of ['seat', 'theme', 'question', 'amount']) if (ds[k] != null) a[k] = Number(ds[k]);
  if (ds.role) a.role = ds.role;
  if (ds.kind) a.kind = ds.kind;
  if (ds.correct) a.correct = ds.correct === 'true';
  return a;
}

document.addEventListener('click', (e) => {
  const ui = e.target.closest('[data-ui]');
  if (ui) {
    e.preventDefault();
    uiAction(ui);
    return;
  }
  const act = e.target.closest('[data-act]');
  if (act && R && !act.disabled) {
    e.preventDefault();
    send(payloadFrom(act.dataset));
  }
});

function uiAction(el) {
  const ds = el.dataset;
  switch (ds.ui) {
    case 'refreshRooms': loadRooms(); break;
    case 'join': {
      const name = requireName();
      if (!name) return;
      const room = roomsById[ds.id];
      let password = '';
      if (room?.hasPassword) {
        password = prompt('Пароль комнаты') ?? '';
        if (!password) return;
      }
      joinRoom(ds.id, ds.role, name, password);
      break;
    }
    case 'invite': {
      const url = location.href;
      navigator.clipboard?.writeText(url).then(
        () => toast('Ссылка на комнату скопирована', 'info'),
        () => prompt('Скопируйте ссылку на комнату', url),
      );
      break;
    }
    case 'leave': location.hash = '#/'; break;
    case 'editScore': {
      const seat = Number(ds.seat);
      const v = prompt(`Новый счёт игрока ${nameOf(seat)}`, String(S.seats[seat].score));
      if (v != null && v.trim() !== '' && !Number.isNaN(Number(v))) send({ type: 'setScore', seat, amount: Math.round(Number(v)) });
      break;
    }
  }
}

document.addEventListener('submit', (e) => {
  const form = e.target.closest('[data-form]');
  if (!form) return;
  e.preventDefault();
  const val = (sel) => $(sel, form)?.value.trim() ?? '';
  switch (form.dataset.form) {
    case 'create': createRoom(form); break;
    case 'join': {
      const fd = new FormData(form);
      const name = String(fd.get('userName') || '').trim();
      if (!name) return toast('Введите имя');
      store.name = name;
      joinRoom(form.dataset.id, fd.get('role') || 'viewer', name, fd.get('password') || '');
      break;
    }
    case 'chat': {
      const input = $('#chatInput');
      const text = input.value.trim();
      if (text) { send({ type: 'chat', text }); input.value = ''; }
      break;
    }
    case 'bid': send({ type: 'bid', kind: 'raise', amount: Number(val('#bidAmount')) }); break;
    case 'stake': send({ type: 'stake', amount: Number(val('#stakeAmount')) }); break;
    case 'written': send({ type: 'writeAnswer', text: val('#writtenAnswer') }); break;
    case 'say': send({ type: 'say', text: val('#sayText') }); break;
  }
});

// Пробел — игровая кнопка (если фокус не в поле ввода).
document.addEventListener('keydown', (e) => {
  if (e.code !== 'Space' || !S || S.phase !== 'question' || mySeat() < 0) return;
  if (e.target.closest('input, textarea, select')) return;
  e.preventDefault();
  if (!e.repeat) send({ type: 'buzz' });
});

route();
