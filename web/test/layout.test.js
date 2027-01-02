// Вёрстка окна вопроса в настоящем Chrome: всё ли видно ведущему, игроку и зрителю.
// Нет Chrome — локально проверки пропускаются, а в CI это ошибка.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';
import { chromePath, openPage, startSite } from './browser.js';
import {
  board,
  CONTENT,
  crowd,
  finalJudge,
  finalThemes,
  LOADING_SCREENS,
  SCREENS,
  themesOf,
  voting,
} from './layout-views.js';

const SIZES = {
  'окно 1020×650': { width: 1020, height: 650 },
  'окно 1280×720': { width: 1280, height: 720 },
  'окно 1440×900': { width: 1440, height: 900 },
  'узкое окно 900×650': { width: 900, height: 650 },
  'телефон 375×667': { width: 375, height: 667, isPhone: true },
  'телефон 390×844': { width: 390, height: 844, isPhone: true },
  'телефон набок 844×390': { width: 844, height: 390, isPhone: true },
};
const ROLES = ['host', 'player', 'viewer'];

/** Здесь всё сразу поместиться не может, и окно листается. */
const isScrollable = (size, screen, name) =>
  name === 'text' ||
  name === 'long text+picture' ||
  (screen === 'long answer' &&
    (size === 'телефон набок 844×390' || (size === 'телефон 375×667' && name === 'text+picture')));

const options = { skip: !chromePath && !process.env.CI && 'нет Chrome: укажите его в CHROME_PATH' };
/** Что открыто на время проверок: сайт, вкладка, адрес видео и счётчик показов. */
const open = { shown: 0 };

/** Записывает секунду видео прямо в браузере: файла в репозитории нет. */
async function recordVideo() {
  const canvas = document.createElement('canvas');
  canvas.width = 640;
  canvas.height = 360;
  const brush = canvas.getContext('2d');
  const recorder = new MediaRecorder(canvas.captureStream(), { mimeType: 'video/webm' });
  const chunks = [];
  recorder.addEventListener('dataavailable', ({ data }) => {
    chunks.push(data);
  });
  const stopped = new Promise((resolve) => {
    recorder.addEventListener('stop', resolve);
  });
  recorder.start();
  for (let index = 0; index < 10; index += 1) {
    brush.fillRect(index * 10, 0, 50, 50);
    await new Promise((resolve) => {
      setTimeout(resolve, 40);
    });
  }
  recorder.stop();
  await stopped;
  return URL.createObjectURL(new Blob(chunks, { type: 'video/webm' }));
}

/** Ждёт, пока страница покажет нужное состояние, загрузит медиа и пересчитает размеры. */
async function settle(mark) {
  const isReady = () =>
    document.querySelector('#r-top')?.textContent.includes(mark) &&
    [...document.querySelectorAll('#r-stage :is(img, video):not([hidden])')].every(
      (item) => item.naturalWidth || item.videoWidth,
    );
  for (const started = Date.now(); !isReady();) {
    if (Date.now() - started > 5000) throw new Error('страница не показала состояние или его медиа');
    await new Promise((resolve) => {
      requestAnimationFrame(resolve);
    });
  }
  // После смены размера окна высота панели доходит до CSS через кадр-другой: ждём, пока всё замрёт.
  // eslint-disable-next-line unicorn/consistent-function-scoping -- функцию передают в браузер целиком
  const measure = () =>
    ['#r-panel', '#r-stage', '#r-players'].map((id) => document.querySelector(id).offsetHeight).join(' ');
  let last = '';
  for (let still = 0; still < 2;) {
    await new Promise((resolve) => {
      requestAnimationFrame(resolve);
    });
    const now = measure();
    still = now === last ? still + 1 : 0;
    last = now;
  }
}

/** Что на экране не так; пустой список — всё хорошо. Выполняется на странице. */
function findProblems(isLong) {
  // eslint-disable-next-line unicorn/consistent-function-scoping -- функцию передают в браузер целиком
  const box = (element) => element.getBoundingClientRect();
  const problems = [];
  const check = (isFine, problem) => {
    if (!isFine) problems.push(problem);
  };
  const stage = document.querySelector('#r-stage');
  const head = box(stage.querySelector('.q-head'));
  const body = stage.querySelector('.q-body');
  const area = box(body);
  const panel = box(document.querySelector('#r-panel'));
  const isPanelBelow = panel.left < area.right;

  check(head.top >= box(stage).top && head.bottom <= area.top + 1, 'тема и цена закрыты');
  check(
    body.scrollTop === 0 && box([...body.children].find((item) => item.offsetHeight > 0)).top >= area.top - 1,
    'начало вопроса срезано',
  );
  check(area.bottom <= (isPanelBelow ? panel.top : innerHeight) + 1, 'окно вопроса уходит под панель');
  check(
    area.height >= 140 || body.scrollHeight <= body.clientHeight + 1,
    `окно вопроса слишком низкое: ${area.height}`,
  );
  check(body.scrollWidth <= body.clientWidth, 'вопрос шире окна');
  check(isLong || body.scrollHeight <= body.clientHeight + 1, 'содержимое не поместилось');
  for (const media of body.querySelectorAll(':is(.q-media, .q-frame):not([hidden])')) {
    const { height, width } = box(media);
    check(height >= 90 && height <= area.height + 1 && width <= area.width, `медиа ${width}×${height} не помещается`);
  }
  for (const button of document.querySelectorAll('#r-panel button')) {
    if (button.offsetParent) check(box(button).bottom <= innerHeight + 1, `не видно кнопку «${button.textContent}»`);
  }
  const sent = document.querySelector('.notes .spoken');
  if (sent) {
    check(box(sent).bottom <= box(sent.closest('.notes')).bottom + 1, 'отправленный ответ виден не целиком');
  }
  const card = document.querySelector('.player.answering');
  if (card) check(box(card).top >= box(card.parentElement).top, 'карточка отвечающего срезана');
  return problems;
}

/** Помещается ли всё в карточках игроков. Выполняется на странице. */
function findCardProblems() {
  // eslint-disable-next-line unicorn/consistent-function-scoping -- функцию передают в браузер целиком
  const box = (element) => element.getBoundingClientRect();
  const problems = [];
  const check = (isFine, problem) => {
    if (!isFine) problems.push(problem);
  };
  for (const player of document.querySelectorAll('.player')) {
    const { left, right, top, bottom } = box(player);
    const name = player.querySelector('.name').textContent.slice(0, 12);
    const tools = [...player.querySelectorAll(':scope > .tools button')];
    for (const button of tools) {
      const { left: start, right: end, top: above, bottom: below } = box(button);
      const isInside = start >= left && end <= right && above >= top && below <= bottom;
      check(isInside, `кнопка «${button.textContent}» вылезла из карточки «${name}»`);
    }
    for (const line of player.querySelectorAll(':scope > .name, :scope > .score')) {
      const text = box(line);
      const isCovered = tools.some((button) => {
        const { left: start, right: end, top: above, bottom: below } = box(button);
        return start < text.right && end > text.left && above < text.bottom && below > text.top;
      });
      check(!isCovered, `кнопки закрывают карточку «${name}»`);
      check(text.width >= 70, `для имени и счёта «${name}» осталось ${text.width}`);
    }
    const score = player.querySelector('.score');
    check(score.scrollWidth <= score.clientWidth, `счёт «${score.textContent}» не помещается`);
  }
  return problems;
}

/** Всё, что не так на экране. */
const findAll = async (isLong) => [
  ...(await open.page.run(findProblems, isLong)),
  ...(await open.page.run(findCardProblems)),
];

async function show(view) {
  open.shown += 1;
  const mark = `показ ${open.shown};`;
  open.site.show({ ...view, pack: { ...view.pack, name: mark } });
  await open.page.run(settle, mark);
}

const contentOf = (name) =>
  CONTENT[name].map((item) => (item.kind === 'video' ? { ...item, url: open.videoUrl } : item));

/** Все экраны с содержимым, от которого зависит высота; редкое содержимое — только у ведущего. */
function* cases() {
  for (const [screen, view] of Object.entries(SCREENS)) {
    for (const role of ROLES) {
      for (const name of Object.keys(CONTENT)) {
        const isCommon = ['tall', 'text', 'text+picture'].includes(name);
        if (isCommon || role === 'host') yield { title: `${role}, ${screen}, ${name}`, name, view, role, screen };
      }
    }
  }
}

before(
  async () => {
    if (options.skip) return;
    open.site = await startSite();
    open.page = await openPage();
    await open.page.resize(SIZES['окно 1020×650']);
    await open.page.call('Page.navigate', { url: `${open.site.url}#/room/r1` });
    await open.page.run(async () => {
      while (document.readyState !== 'complete' || !location.href.startsWith('http')) {
        await new Promise((resolve) => {
          setTimeout(resolve, 10);
        });
      }
      localStorage.setItem('svoyak:room:r1', 'token');
      dispatchEvent(new Event('hashchange'));
    });
    open.videoUrl = await open.page.run(recordVideo);
    await show(SCREENS.question('player', []));
    // К вопросу на странице всегда уже был жест: звук включён, а не ждёт нажатия.
    for (const type of ['mousePressed', 'mouseReleased']) {
      await open.page.call('Input.dispatchMouseEvent', { type, x: 200, y: 100, button: 'left', clickCount: 1 });
    }
  },
  { timeout: 30_000 },
);

after(async () => {
  await open.page?.close();
  open.site?.close();
});

for (const [size, metrics] of Object.entries(SIZES)) {
  test(`вопрос и ответ помещаются: ${size}`, { ...options, timeout: 60_000 }, async () => {
    await open.page.resize(metrics);
    const failed = [];
    for (const { title, name, view, role, screen } of cases()) {
      await show(view(role, contentOf(name)));
      const problems = await findAll(isScrollable(size, screen, name));
      if (problems.length > 0) failed.push(`${title}: ${problems.join('; ')}`);
    }
    assert.deepEqual(failed, []);
  });
}

test('самый длинный ответ игрока ведущий читает целиком рядом с вопросом и кнопками', options, async () => {
  for (const size of ['окно 1020×650', 'окно 1280×720', 'окно 1440×900', 'узкое окно 900×650']) {
    await open.page.resize(SIZES[size]);
    const view = SCREENS.judging('host', CONTENT['text+picture']);
    view.question.spoken = 'Ответ на двести букв '.repeat(10).slice(0, 200);
    await show(view);
    assert.deepEqual(await findAll(false), [], size);
  }
});

test('карточки игроков у ведущего вмещают имя, счёт и кнопки', options, async () => {
  const failed = [];
  for (const [size, metrics] of Object.entries(SIZES)) {
    await open.page.resize(metrics);
    for (const count of [1, 2, 3, 6]) {
      const view = SCREENS.judging('host', CONTENT['text+picture']);
      await show({ ...view, seats: crowd(count) });
      const problems = await findAll(false);
      const isPhone = metrics.isPhone ?? false;
      const isWide = await open.page.run(() => {
        const row = document.querySelector('#r-players');
        return row.scrollWidth > row.clientWidth;
      });
      if (isPhone && isWide) problems.push('карточки шире экрана');
      if (problems.length > 0) failed.push(`${size}, игроков ${count}: ${problems.join('; ')}`);
    }
  }
  assert.deepEqual(failed, []);
});

/** Сколько от низа «Ответить» до низа панели. */
const underBuzz = () => {
  const buzz = document.querySelector('#buzz');
  const panel = document.querySelector('#r-panel');
  return buzz ? panel.getBoundingClientRect().bottom - buzz.getBoundingClientRect().bottom : undefined;
};

/** Видно ли голосование целиком и не закрывает ли оно «Ответить». Выполняется на странице. */
function findVoteProblems() {
  const areas = [...document.querySelectorAll('.vote')].filter((area) => area.offsetHeight > 0);
  if (areas.length !== 1) return [`голосований на экране: ${areas.length}`];
  const problems = [];
  const { left, right, top, bottom } = areas[0].getBoundingClientRect();
  const frame = areas[0].closest('.actions, .side').getBoundingClientRect();
  if (left < frame.left || right > frame.right || top < frame.top || bottom > Math.min(frame.bottom, innerHeight)) {
    problems.push('голосование вышло за панель');
  }
  const button = areas[0].querySelector('button');
  if (button && button.scrollWidth > button.clientWidth) problems.push('надпись на кнопке не помещается');
  const buzz = document.querySelector('#buzz')?.getBoundingClientRect();
  if (buzz && buzz.left < right && buzz.right > left && buzz.top < bottom && buzz.bottom > top) {
    problems.push('голосование закрывает «Ответить»');
  }
  return problems;
}

const VOTE_SCREENS = { ...SCREENS, ...LOADING_SCREENS };

for (const [size, metrics] of Object.entries(SIZES)) {
  test(`голосование за смену ведущего не мешает играть: ${size}`, { ...options, timeout: 60_000 }, async () => {
    await open.page.resize(metrics);
    const failed = [];
    for (const [screen, view] of Object.entries(VOTE_SCREENS)) {
      for (const role of ['player', 'viewer']) {
        const shown = view(role, CONTENT['text+picture']);
        await show(shown);
        const space = await open.page.run(underBuzz);
        for (const isVoted of [false, true]) {
          await show(voting(shown, { voted: isVoted }));
          // Кнопка занимает строку, и на телефоне картинку с подписью приходится листать.
          const isLong = metrics.isPhone || isScrollable(size, screen, 'text+picture');
          const problems = [...(await findAll(isLong)), ...(await open.page.run(findVoteProblems))];
          if ((await open.page.run(underBuzz)) !== space) problems.push('«Ответить» сдвинулась');
          if (problems.length > 0) failed.push(`${screen}, ${role}: ${problems.join('; ')}`);
        }
      }
    }
    assert.deepEqual(failed, []);
  });
}

test('короткий вопрос на телефоне не отодвигает игроков за экран', options, async () => {
  await open.page.resize(SIZES['телефон 375×667']);
  await show(SCREENS.question('player', CONTENT.small));
  const { bottom, panel } = await open.page.run(() => ({
    bottom: document.querySelector('.player').getBoundingClientRect().bottom,
    panel: document.querySelector('#r-panel').getBoundingClientRect().top,
  }));
  assert.ok(bottom <= panel, `низ карточки ${bottom}, панель с ${panel}`);
});

/** Файл, который не загрузится, — один или рядом с хорошей картинкой. */
const BROKEN = [{ kind: 'image', url: '/no-such-picture' }];
const FAILED = { 'один файл': BROKEN, 'два файла': [...BROKEN, ...CONTENT.wide] };

for (const [name, content] of Object.entries(FAILED)) {
  test(
    `«Загружаем вопрос…» и «Повторить» помещаются на всех экранах: ${name}`,
    { ...options, timeout: 60_000 },
    async () => {
      // Сначала страница несколько секунд пробует сама; дальше файлы те же, и ждать больше не нужно.
      await show(LOADING_SCREENS['ожидание вопроса']('player', content));
      await open.page.run(async () => {
        for (const started = Date.now(); !document.querySelector('#retryFiles');) {
          if (Date.now() - started > 15_000) throw new Error('кнопки «Повторить» нет');
          await new Promise((resolve) => {
            setTimeout(resolve, 50);
          });
        }
      });
      const failed = [];
      for (const [size, metrics] of Object.entries(SIZES)) {
        await open.page.resize(metrics);
        for (const [screen, view] of Object.entries(LOADING_SCREENS)) {
          // Вторая картинка, ответ игрока и «Повторить» разом на телефоне листаются, как и длинный ответ.
          if (screen === 'судейство' && metrics.isPhone && content.length > 1) continue;
          for (const role of ROLES) {
            await show(view(role, content));
            const problems = await findAll(false);
            const isRetryVisible = await open.page.run(() => {
              const { bottom, height } = document.querySelector('#retryFiles').getBoundingClientRect();
              return height > 0 && bottom <= document.querySelector('#r-stage').getBoundingClientRect().bottom;
            });
            if (!isRetryVisible) problems.push('не видно «Повторить»');
            if (problems.length > 0) failed.push(`${size}, ${screen}, ${role}: ${problems.join('; ')}`);
          }
        }
      }
      assert.deepEqual(failed, []);
    },
  );
}

const scrollTop = () => open.page.run(() => document.querySelector('.q-body').scrollTop);

test('длинный вопрос листается с клавиатуры до последней строки', options, async () => {
  await open.page.resize(SIZES['окно 1020×650']);
  await show(SCREENS.final('host', CONTENT.text));
  await open.page.run(() => document.querySelector('.q-body').focus());
  for (const type of ['rawKeyDown', 'keyUp']) {
    await open.page.call('Input.dispatchKeyEvent', { type, key: 'End', code: 'End', windowsVirtualKeyCode: 35 });
  }
  await open.page.run(async () => {
    const body = document.querySelector('.q-body');
    for (const started = Date.now(); body.scrollTop + body.clientHeight < body.scrollHeight - 1;) {
      if (Date.now() - started > 3000) throw new Error('не долистали до конца');
      await new Promise((resolve) => {
        requestAnimationFrame(resolve);
      });
    }
  });
});

test('перерисовка не сбивает прокрутку, а следующий экран начинается сверху', options, async () => {
  await open.page.resize(SIZES['окно 1020×650']);
  await show(finalJudge('host'));
  await open.page.run(() => {
    document.querySelector('.q-body').scrollTop = 90;
  });
  await show(finalJudge('host', [1]));
  assert.equal(await open.page.run(() => document.querySelectorAll('.v-ok').length), 1, 'экран перерисован');
  assert.equal(await scrollTop(), 90);
  await show(SCREENS['long answer']('host', CONTENT.text));
  assert.equal(await scrollTop(), 0);
});

/* ---------- табло раунда ---------- */

/** Окна, в которых табло видно целиком; два последних — 1280×720 и 1440×900 при масштабе 125 %. */
const BOARD_SIZES = {
  '1020×650': { width: 1020, height: 650 },
  '1280×720': { width: 1280, height: 720 },
  '1440×900': { width: 1440, height: 900 },
  '1280×720 при 125 %': { width: 1024, height: 576 },
  '1440×900 при 125 %': { width: 1152, height: 720 },
};
const PHONES = Object.entries(SIZES).filter(([, { isPhone }]) => isPhone);

const TALK = Array.from({ length: 40 }, (_, index) => ({
  id: index + 1,
  kind: 'chat',
  author: 'Аня',
  text: `Сообщение ${index}`,
}));
/** Что может появиться рядом с табло. */
const NEIGHBOURS = {
  'обычная игра': {},
  пауза: { paused: true },
  'шесть игроков': { seats: crowd(6) },
  чат: { feed: TALK },
  'всё сразу': { paused: true, seats: crowd(6), feed: TALK },
};

/** Самые мелкие размеры, которые мы себе разрешаем, px. */
const LIMITS = { name: 12, price: 14, mouse: 28, finger: 44 };

/**
 * Что не так с табло; пустой список — всё хорошо. Смотрит на текст и на то, что его обрезает, а не на разметку.
 * Выполняется на странице.
 * @param expected names — темы, которые должны быть видны; prices — сколько цен; target — наименьшая высота клетки;
 *   isScrolled — табло не помещается, и видно должно быть не всё
 */
function findBoardProblems({ names, prices, target, limits, isScrolled = false }) {
  const problems = [];
  const check = (isFine, problem) => {
    if (!isFine) problems.push(problem);
  };
  const stage = document.querySelector('#r-stage');
  const panel = document.querySelector('#r-panel').getBoundingClientRect();
  const texts = [];
  const walker = document.createTreeWalker(stage, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) if (walker.currentNode.data.trim()) texts.push(walker.currentNode);
  const boxOf = (node) => {
    const range = document.createRange();
    range.selectNodeContents(node);
    return range.getBoundingClientRect();
  };
  const isOnScreen = ({ left, right, top, bottom }) => {
    const frame = stage.getBoundingClientRect();
    const edge = panel.left < frame.right ? panel.top : innerHeight;
    const isInFrame = left >= frame.left && right <= frame.right && top >= frame.top && bottom <= frame.bottom;
    return isInFrame && top >= 0 && bottom <= edge;
  };
  // eslint-disable-next-line unicorn/consistent-function-scoping -- функцию передают в браузер целиком
  const sizeOf = (node) => Number(getComputedStyle(node.parentElement).fontSize.slice(0, -2));

  for (const name of names) {
    const node = texts.find(({ data }) => data.trim() === name);
    if (!node) {
      check(false, `нет темы «${name}»`);
      continue;
    }
    check(isScrolled || isOnScreen(node.parentElement.getBoundingClientRect()), `тему «${name}» не видно`);
    check(sizeOf(node) >= limits.name, `название «${name}» мелкое: ${sizeOf(node)}`);
  }
  const cells = texts.filter(({ data }) => /^[\d\s]+$/u.test(data));
  check(cells.length === prices, `цен ${cells.length}, а не ${prices}`);
  const boxes = cells.map((node) => node.parentElement.getBoundingClientRect());
  for (const [index, node] of cells.entries()) {
    const text = boxOf(node);
    const cell = boxes[index];
    const isInside =
      text.left >= cell.left && text.right <= cell.right && text.top >= cell.top && text.bottom <= cell.bottom;
    check(isInside, `цена ${node.data} шире клетки: ${text.width} из ${cell.width}`);
    check(isScrolled || isOnScreen(cell), `цену ${node.data} не видно`);
    check(sizeOf(node) >= limits.price, `цена ${node.data} мелкая: ${sizeOf(node)}`);
    check(cell.height >= target - 0.5, `клетка ${node.data} низкая: ${cell.height}`);
    const isOverlapped = boxes.some(
      (other, at) =>
        at > index &&
        other.left < cell.right - 1 &&
        other.right > cell.left + 1 &&
        other.top < cell.bottom - 1 &&
        other.bottom > cell.top + 1,
    );
    check(!isOverlapped, `клетка ${node.data} перекрыта`);
  }
  return problems;
}

/** Видна ли подсказка, что табло листается. Выполняется на странице. */
const isHintShown = () =>
  [...document.querySelectorAll('button')].some(
    (button) => button.offsetHeight > 0 && /ещё|к началу/u.test(button.textContent),
  );

/** Проверяет табло, на котором видны темы themes. */
async function checkBoard(themes, { isPhone = false, isScrolled = false, ...rest } = {}) {
  const problems = await open.page.run(findBoardProblems, {
    names: themes.map(({ name }) => name),
    prices: themes.flatMap(({ questions }) => questions.filter(({ played }) => !played)).length,
    target: isPhone ? LIMITS.finger : LIMITS.mouse,
    limits: LIMITS,
    isScrolled,
    ...rest,
  });
  if ((await open.page.run(isHintShown)) !== isScrolled) {
    problems.push(isScrolled ? 'не сказано, что табло листается' : 'лишняя подсказка о прокрутке');
  }
  return problems;
}

for (const [size, metrics] of Object.entries(BOARD_SIZES)) {
  test(`7 тем и 8 цен видны без прокрутки: ${size}`, options, async () => {
    await open.page.resize(metrics);
    const themes = themesOf(7);
    const failed = [];
    for (const role of ROLES) {
      for (const [name, changes] of Object.entries(NEIGHBOURS)) {
        const shown = board(role, themes, changes);
        // Голосуют за смену ведущего, которого нет, поэтому у него самого такого экрана не бывает.
        const views = role === 'host' ? [shown] : [shown, voting(shown)];
        for (const view of views) {
          await show(view);
          const problems = await checkBoard(themes);
          if (problems.length > 0)
            failed.push(`${role}, ${name}, голосование ${view !== shown}: ${problems.join('; ')}`);
        }
      }
    }
    assert.deepEqual(failed, []);
  });
}

test('раунды любого размера: одна тема, двенадцать, разное число вопросов, вопрос без цены', options, async () => {
  const unpriced = themesOf(7, { questions: [5] });
  // Вопрос без цены сервер отдаёт сыгранным: цены на табло у него нет.
  unpriced[2].questions[1] = { price: -1, played: true };
  const rounds = {
    'одна тема': themesOf(1),
    'двенадцать тем': themesOf(12),
    'разное число вопросов': themesOf(7, { questions: [8, 3, 5, 1] }),
    'вопрос без цены': unpriced,
  };
  const failed = [];
  for (const [size, metrics] of Object.entries(BOARD_SIZES)) {
    await open.page.resize(metrics);
    for (const [name, themes] of Object.entries(rounds)) {
      if (themes.length > 7 && metrics.height < 650) continue; // здесь 12 тем уже листаются
      await show(board('player', themes));
      const problems = await checkBoard(themes);
      if (problems.length > 0) failed.push(`${size}, ${name}: ${problems.join('; ')}`);
    }
  }
  assert.deepEqual(failed, []);
});

test('окно меняют во время игры: табло каждый раз помещается', options, async () => {
  const themes = themesOf(7);
  await show(board('player', themes));
  const failed = [];
  const widths = [1440, 1020, 961, 960, 816, 1280];
  for (const width of widths) {
    await open.page.resize({ width, height: width === 816 ? 520 : 700 });
    await show(board('player', themes));
    const problems = await checkBoard(themes);
    if (problems.length > 0) failed.push(`${width}: ${problems.join('; ')}`);
  }
  assert.deepEqual(failed, []);
});

test('на телефоне цены под названием темы, клетки под палец, а о прокрутке сказано', options, async () => {
  const failed = [];
  for (const [size, metrics] of PHONES) {
    await open.page.resize(metrics);
    for (const [count, isScrolled] of [
      [1, false],
      [7, true],
      [12, true],
    ]) {
      const themes = themesOf(count);
      await show(board('player', themes));
      const problems = await checkBoard(themes, { isPhone: true, isScrolled });
      const isWide = await open.page.run(() => document.documentElement.scrollWidth > innerWidth);
      if (isWide) problems.push('страница шире экрана');
      if (problems.length > 0) failed.push(`${size}, тем ${count}: ${problems.join('; ')}`);
    }
  }
  assert.deepEqual(failed, []);
});

/** Настоящий щелчок мышью. */
async function clickAt({ x, y }) {
  for (const type of ['mouseMoved', 'mousePressed', 'mouseReleased']) {
    await open.page.call('Input.dispatchMouseEvent', { type, x, y, button: 'left', clickCount: 1 });
  }
}

/** Середина кнопки с такой подписью (или одной из подписей через |); undefined — её нет. */
/** Подсказка о прокрутке, что бы она ни предлагала. */
const HINT = 'ещё|к началу';
const twoFrames = () =>
  open.page.run(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
const buttonAt = (label) =>
  open.page.run((text) => {
    const button = [...document.querySelectorAll('button')].find(
      (item) =>
        item.offsetHeight > 0 && text.split('|').some((part) => (item.ariaLabel ?? item.textContent).includes(part)),
    );
    if (!button) return;
    const { left, top, width, height } = button.getBoundingClientRect();
    return { x: left + width / 2, y: top + height / 2 };
  }, label);

/** Переводит часы страницы на ms вперёд от остановленного времени: проверка не зависит от скорости машины. */
const setClock = (ms) =>
  open.page.run((shift) => {
    globalThis.realNow ??= Date.now;
    globalThis.stoppedAt ??= globalThis.realNow.call(Date);
    Date.now = () => globalThis.stoppedAt + shift;
  }, ms);
const startClock = () =>
  open.page.run(() => {
    Date.now = globalThis.realNow;
    delete globalThis.stoppedAt;
  });

/** Действия, которые страница отправила за время task. Запрос записан уже к концу щелчка, ждать сеть не нужно. */
async function actionsOf(task) {
  await open.page.run(() => {
    const sent = [];
    const { fetch } = globalThis;
    globalThis.fetch = async (url, { body }) => {
      sent.push(JSON.parse(body));
      return Response.json({});
    };
    globalThis.stopRecording = () => {
      globalThis.fetch = fetch;
      return sent;
    };
  });
  try {
    await task();
  } finally {
    open.sent = await open.page.run(() => globalThis.stopRecording());
  }
  return open.sent;
}

test('сыгранные темы сворачиваются в строку под табло, остальные поднимаются', options, async () => {
  await open.page.resize(BOARD_SIZES['1020×650']);
  const themes = themesOf(7, { finished: [0, 2, 5] });
  const left = themes.filter((theme) => theme.questions.some(({ played }) => !played));
  await setClock(0);
  try {
    await show(board('player', themes));
    assert.deepEqual(await checkBoard(left), []);
    const done = await open.page.run(() => document.querySelector('.board-done').textContent);
    for (const index of [0, 2, 5]) assert.ok(done.includes(themes[index].name), `нет темы «${themes[index].name}»`);
    // Строка первая, а тема в раунде вторая: выбрать надо именно её.
    await setClock(1000);
    const target = await buttonAt(`${themes[1].name} за 24800`);
    assert.deepEqual(await actionsOf(() => clickAt(target)), [{ type: 'pick', theme: 1, question: 1 }]);
  } finally {
    await startClock();
  }
});

test('щелчок сразу после того, как табло сдвинулось, ничего не выбирает', options, async () => {
  const themes = themesOf(7);
  const label = `${themes[3].name} за 37200`;
  const moves = {
    'табло появилось': async () => {
      await show(SCREENS.answer('player', []));
      await setClock(0);
      await show(board('player', themes));
    },
    'пауза кончилась': async () => {
      await show(board('player', themes, { paused: true }));
      await setClock(0);
      await show(board('player', themes));
    },
    'карточки игроков стали выше': async () => {
      await show(board('player', themes));
      await setClock(0);
      await show(board('player', themes, { seats: crowd(6) }));
    },
    'окно изменили': async () => {
      await show(board('player', themes));
      await setClock(0);
      await open.page.resize(BOARD_SIZES['1280×720']);
      await open.page.run(() => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))));
    },
  };
  for (const [name, move] of Object.entries(moves)) {
    await open.page.resize(BOARD_SIZES['1020×650']);
    await setClock(-5000);
    try {
      await show(SCREENS.answer('player', [])); // прежний выбор закончился: его вопрос открылся
      await move();
      const target = await buttonAt(label);
      assert.deepEqual(await actionsOf(() => clickAt(target)), [], name);
      await setClock(1000);
      assert.deepEqual(await actionsOf(() => clickAt(target)), [{ type: 'pick', theme: 3, question: 2 }], name);
    } finally {
      await startClock();
    }
  }
});

test('обновление, от которого табло не сдвинулось, выбирать не мешает', options, async () => {
  await open.page.resize(BOARD_SIZES['1020×650']);
  const themes = themesOf(7);
  await setClock(0);
  try {
    await show(SCREENS.answer('player', [])); // прежний выбор закончился: его вопрос открылся
    await show(board('player', themes));
    await setClock(1000);
    await show(board('player', themes, { feed: TALK }));
    const target = await buttonAt(`${themes[0].name} за 12400`);
    assert.deepEqual(await actionsOf(() => clickAt(target)), [{ type: 'pick', theme: 0, question: 0 }]);
  } finally {
    await startClock();
  }
});

test('длинное название темы раскрывается целиком, а цены стоят на месте', options, async () => {
  await open.page.resize(BOARD_SIZES['1020×650']);
  const themes = themesOf(7);
  await show(board('viewer', themes));
  const look = (name) =>
    open.page.run((wanted) => {
      const label = [...document.querySelectorAll('#r-stage span')].find((item) => item.textContent === wanted);
      const { left, top, bottom, width, height } = label.getBoundingClientRect();
      const frame = document.querySelector('#r-stage').getBoundingClientRect();
      return {
        x: left + width / 2,
        y: top + height / 2,
        isWhole: label.scrollHeight <= label.clientHeight + 1 && top >= frame.top && bottom <= frame.bottom,
        prices: [...document.querySelectorAll('.cell')].map((cell) => cell.getBoundingClientRect().top).join(' '),
      };
    }, name);
  for (const { name } of [themes[2], themes[3]]) {
    await open.page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: 1, y: 1 });
    const closed = await look(name);
    assert.equal(closed.isWhole, false, `«${name}» и так помещается`);
    await open.page.call('Input.dispatchMouseEvent', { type: 'mouseMoved', x: closed.x, y: closed.y });
    const opened = await look(name);
    assert.equal(opened.isWhole, true, name);
    assert.equal(opened.prices, closed.prices);
  }
});

/** Что видно целиком (номера клеток и тем финала) и прокручено ли что-нибудь. Выполняется на странице. */
function lookAround() {
  const stage = document.querySelector('#r-stage');
  const frame = stage.getBoundingClientRect();
  const bottom = Math.min(frame.bottom, document.querySelector('#r-more').getBoundingClientRect().top);
  // Названия тем при прокрутке вправо стоят на месте и закрывают левые цены.
  const name = stage.scrollLeft > 0 && stage.querySelector('.theme');
  const left = name ? name.getBoundingClientRect().right : frame.left;
  const items = [...stage.querySelectorAll('.cell, .final-theme')].filter((item) => item.textContent);
  const isWhole = (item) => {
    const box = item.getBoundingClientRect();
    const isAcross = box.left >= left - 1 && box.right <= frame.right + 1;
    return isAcross && box.top >= Math.max(frame.top, 0) - 1 && box.bottom <= bottom + 1;
  };
  return {
    count: items.length,
    seen: items.flatMap((item, index) => (isWhole(item) ? [index] : [])),
    isAtStart: scrollY + stage.scrollTop + stage.scrollLeft < 1,
  };
}

test('одной подсказкой можно обойти всё табло и вернуться к началу', options, async () => {
  const low = BOARD_SIZES['1020×650'];
  const rounds = {
    вниз: [low, board('viewer', themesOf(20))],
    вправо: [low, board('viewer', themesOf(5, { questions: [14, 6] }))],
    'вниз и вправо, 12 × 12': [low, board('viewer', themesOf(12, { questions: [12] }))],
    'вниз и вправо, 20 × 14': [low, board('viewer', themesOf(20, { questions: [14] }))],
    'вниз и вправо в узком окне': [{ width: 816, height: 520 }, board('host', themesOf(12, { questions: [14] }))],
    'по телефону': [SIZES['телефон 375×667'], board('host', themesOf(7))],
    'по телефону набок': [SIZES['телефон набок 844×390'], board('host', themesOf(7))],
    финал: [low, finalThemes('player', 20)],
    'финал на телефоне': [SIZES['телефон 375×667'], finalThemes('player', 7)],
  };
  const failed = [];
  for (const [name, [metrics, view]] of Object.entries(rounds)) {
    await open.page.resize(metrics);
    await scrollBoard(0);
    await show(view);
    let look = await open.page.run(lookAround);
    const seen = new Set(look.seen);
    assert.ok(look.isAtStart && seen.size < look.count, `${name}: табло и так видно целиком`);
    let presses = 0;
    do {
      presses += 1;
      await clickAt(await buttonAt(HINT));
      await twoFrames();
      look = await open.page.run(lookAround);
      for (const index of look.seen) seen.add(index);
    } while (!look.isAtStart && presses < 40);
    if (!look.isAtStart) failed.push(`${name}: за ${presses} нажатий к началу не вернулись`);
    if (seen.size < look.count) failed.push(`${name}: показано ${seen.size} из ${look.count}`);
    await scrollBoard(0);
  }
  assert.deepEqual(failed, []);
});

test('темы финала видны все: и когда убирают, и на паузе', options, async () => {
  const failed = [];
  for (const [size, metrics] of Object.entries(BOARD_SIZES)) {
    await open.page.resize(metrics);
    for (const [count, changes] of [
      [3, {}],
      [7, {}],
      [7, NEIGHBOURS['всё сразу']],
      [12, {}],
    ]) {
      const isLow = metrics.height < 650;
      if (isLow && (count > 7 || changes.paused)) continue; // здесь список уже листается
      for (const role of ['host', 'player']) {
        const view = finalThemes(role, count, changes);
        await show(view);
        const problems = await checkBoard(view.round.themes, { prices: 0 });
        if (problems.length > 0) failed.push(`${size}, ${role}, тем ${count}: ${problems.join('; ')}`);
      }
    }
  }
  assert.deepEqual(failed, []);
});

/**
 * Попадает ли нажатие туда, куда целятся: в каждой видимой клетке и кнопке темы пробует середину и точки у краёв.
 * Край видимого — то, что закрывает табло во всю ширину (панель, полоса-подсказка) или высоту (названия тем);
 * всё, что лежит поверх только части, — помеха. Выполняется на странице.
 */
function findCovered() {
  const stage = document.querySelector('#r-stage');
  const findEdge = () => {
    const panel = document.querySelector('#r-panel').getBoundingClientRect();
    const frame = stage.getBoundingClientRect();
    // У края, вдоль которого листают, лежит полоса прокрутки самого браузера.
    const right = frame.right - (stage.scrollHeight > stage.clientHeight ? 18 : 1);
    const end = frame.bottom - (stage.scrollWidth > stage.clientWidth ? 18 : 1);
    const ends = [end, innerHeight, panel.left < frame.right ? panel.top : innerHeight];
    for (const button of document.querySelectorAll('button')) {
      const { left, right: to, top } = button.getBoundingClientRect();
      const isAcross = left <= frame.left + 1 && to >= frame.right - 1;
      if (isAcross && /ещё|к началу/u.test(button.textContent)) ends.push(top);
    }
    const name = stage.scrollLeft > 0 && stage.querySelector('.theme');
    const left = name ? name.getBoundingClientRect().right : frame.left;
    return { left, right, top: Math.max(frame.top, 0) + 1, bottom: Math.min(...ends) };
  };
  const edge = findEdge();
  const problems = [];
  let tried = 0;
  for (const button of stage.querySelectorAll('button')) {
    const { left, right, top, bottom } = button.getBoundingClientRect();
    const [x, y] = [(left + right) / 2, (top + bottom) / 2];
    const points = [
      [x, y],
      [left + 4, y],
      [right - 4, y],
      [x, top + 4],
      [x, (y + bottom) / 2],
      [x, bottom - 4],
    ];
    for (const [atX, atY] of points) {
      if (atX <= edge.left || atX >= edge.right || atY <= edge.top || atY >= edge.bottom) continue;
      tried += 1;
      const hit = document.elementFromPoint(atX, atY);
      if (hit !== button)
        problems.push(`${button.ariaLabel}: в точке ${atX},${atY} лежит «${hit?.textContent.slice(0, 30)}»`);
    }
  }
  return tried > 0 ? problems : ['нажимать нечего'];
}

/** Листает табло и страницу: 0 — начало, 1 — конец табло. */
const scrollBoard = (part) =>
  open.page.run((share) => {
    const stage = document.querySelector('#r-stage');
    stage.scrollTo((stage.scrollWidth - stage.clientWidth) * share, (stage.scrollHeight - stage.clientHeight) * share);
    const end = stage.getBoundingClientRect().bottom + scrollY - innerHeight + 200;
    scrollTo(0, Math.max(0, end) * share);
  }, part);

test('подсказка о прокрутке не закрывает ни одной клетки и темы', options, async () => {
  const low = BOARD_SIZES['1020×650'];
  const phone = SIZES['телефон 375×667'];
  const side = SIZES['телефон набок 844×390'];
  const boards = {
    '20 тем': [low, board('player', themesOf(20))],
    '12 тем при 125 %': [BOARD_SIZES['1280×720 при 125 %'], board('host', themesOf(12), { seats: crowd(6) })],
    '14 вопросов': [low, board('player', themesOf(5, { questions: [14, 6] }))],
    '20 тем и 14 вопросов': [low, board('player', themesOf(20, { questions: [14] }))],
    'узкое окно': [{ width: 816, height: 520 }, board('player', themesOf(12))],
    телефон: [phone, board('player', themesOf(7))],
    'телефон набок': [side, board('player', themesOf(7))],
    'финал на телефоне': [phone, finalThemes('player', 7)],
    'финал на телефоне набок': [side, finalThemes('player', 7)],
    'финал в низком окне': [low, finalThemes('player', 20)],
  };
  const failed = [];
  for (const [name, [metrics, view]] of Object.entries(boards)) {
    await open.page.resize(metrics);
    await scrollBoard(0);
    await show(view);
    if (!(await open.page.run(isHintShown))) failed.push(`${name}: подсказки нет`);
    for (const part of [0, 0.5, 1]) {
      await scrollBoard(part);
      await twoFrames();
      const problems = await open.page.run(findCovered);
      if (problems.length > 0) failed.push(`${name}, прокрутка ${part}: ${problems.join('; ')}`);
    }
    await scrollBoard(0);
  }
  assert.deepEqual(failed, []);
});

test('подсказка не мигает и не заставляет листать табло, которое помещается', options, async () => {
  const heights = new Set();
  for (let height = 560; height <= 700; height += 4) {
    await open.page.resize({ width: 1020, height });
    await show(board('player', themesOf(12)));
    const states = [];
    for (let frame = 0; frame < 4; frame += 1) {
      states.push(await open.page.run(isHintShown));
      await twoFrames();
    }
    assert.equal(new Set(states).size, 1, `${height}: подсказка мигает`);
    const { over, strip } = await open.page.run(() => {
      const stage = document.querySelector('#r-stage');
      const { bottom } = stage.lastElementChild.getBoundingClientRect();
      return {
        over: bottom + stage.scrollTop - stage.getBoundingClientRect().bottom,
        strip: document.querySelector('#r-more').offsetHeight,
      };
    });
    // Без полосы табло было бы выше на неё: звать листать можно, только если темы не поместились бы и тогда.
    assert.equal(over > strip + 1, states[0], `${height}: не помещается ${over}, полоса ${strip}`);
    heights.add(states[0]);
  }
  assert.equal(heights.size, 2, 'проверены оба случая');
});

test('предупреждения о месте видны рядом с табло, и оно помещается', options, async () => {
  const themes = themesOf(7);
  const noHost = board('player', themes, { showman: undefined });
  const noSeat = board('viewer', themes);
  noSeat.me = { ...noSeat.me, left: { role: 'player', reason: 'away', score: 99_900 } };
  const warnings = { 'Место игрока и счёт вы потеряете': noHost, 'Свободных мест сейчас нет': noSeat };
  const failed = [];
  for (const [size, metrics] of Object.entries(BOARD_SIZES)) {
    await open.page.resize(metrics);
    for (const [warning, view] of Object.entries(warnings)) {
      await show(view);
      const problems = await checkBoard(themes);
      const isShown = await open.page.run((text) => {
        const hint = [...document.querySelectorAll('#r-panel .hint')].find((item) => item.textContent === text);
        const { bottom = 0, height = 0 } = hint?.getBoundingClientRect() ?? {};
        return height > 0 && bottom <= innerHeight;
      }, warning);
      if (!isShown) problems.push('предупреждения не видно');
      if (problems.length > 0) failed.push(`${size}, ${warning}: ${problems.join('; ')}`);
    }
  }
  assert.deepEqual(failed, []);
});

test('пока щелчки не считаются, клетки тусклые, а потом яркие, и стоят на месте', options, async () => {
  await open.page.resize(BOARD_SIZES['1020×650']);
  const look = () =>
    open.page.run(() => {
      const cells = [...document.querySelectorAll('button')].filter((button) => button.ariaLabel?.includes(' за '));
      for (const cell of cells) for (const animation of cell.getAnimations()) animation.finish();
      return {
        opacity: [...new Set(cells.map((cell) => Number(getComputedStyle(cell).opacity)))],
        places: cells.map((cell) => Object.values(cell.getBoundingClientRect().toJSON()).join(' ')),
      };
    });
  await show(SCREENS.answer('player', []));
  // Придерживаем таймеры страницы: проверка не должна зависеть от скорости машины.
  await open.page.run(() => {
    const { setTimeout } = globalThis;
    const held = [];
    globalThis.setTimeout = (task) => {
      held.push(task);
    };
    globalThis.releaseTimers = () => {
      globalThis.setTimeout = setTimeout;
      for (const task of held) task();
    };
  });
  await show(board('player', themesOf(7)));
  const early = await look();
  await open.page.run(() => globalThis.releaseTimers());
  const ready = await look();
  assert.deepEqual([early.opacity, ready.opacity], [[0.6], [1]]);
  assert.deepEqual(ready.places, early.places);
});

/* ---------- переключатель звука ---------- */

/** Что не так с переключателем звука в шапке; пустой список — всё хорошо. Выполняется на странице. */
function findSoundProblems() {
  const problems = [];
  const check = (isFine, problem) => {
    if (!isFine) problems.push(problem);
  };
  const button = document.querySelector('#soundBtn');
  const { left, right, top, bottom, width, height } = button.getBoundingClientRect();
  check(width >= 44 && height >= 44, `мал для пальца: ${width}×${height}`);
  check(left >= 0 && right <= innerWidth && top >= 0 && bottom <= innerHeight, 'не на экране');
  const range = document.createRange();
  range.selectNodeContents(button);
  const text = range.getBoundingClientRect();
  check(text.left >= left && text.right <= right && text.top >= top && text.bottom <= bottom, 'надпись обрезана');
  for (const [x, y] of [
    [left + 3, top + height / 2],
    [right - 3, top + height / 2],
    [left + width / 2, top + 1],
    [left + width / 2, bottom - 1],
  ]) {
    check(button.contains(document.elementFromPoint(x, y)), 'чем-то закрыт');
  }
  const bar = button.parentElement;
  for (const item of bar.children) {
    if (item === button || item.offsetWidth === 0) continue;
    const other = item.getBoundingClientRect();
    check(other.right <= left || other.left >= right, `налезает на «${item.textContent.trim()}»`);
  }
  check(document.querySelector('#r-top .info').clientWidth >= 60, 'названию комнаты не осталось места');
  check(document.documentElement.scrollWidth <= innerWidth, 'страница шире экрана');
  // Сама шапка без переключателя не ниже: он не отнимает высоту у табло.
  const withSound = bar.offsetHeight;
  button.style.display = 'none';
  const without = bar.offsetHeight;
  button.style.display = '';
  check(withSound <= without, `шапка выросла с ${without} до ${withSound}`);
  return problems;
}

const SOUND_SIZES = {
  '1020×650': SIZES['окно 1020×650'],
  '1280×720': SIZES['окно 1280×720'],
  'узкое окно 600×700': { width: 600, height: 700 },
  'телефон 360×740': { width: 360, height: 740, isPhone: true },
  'телефон набок 740×360': { width: 740, height: 360, isPhone: true },
};

for (const [size, metrics] of Object.entries(SOUND_SIZES)) {
  test(`переключатель звука виден и никому не мешает: ${size}`, options, async () => {
    await open.page.resize(metrics);
    const themes = themesOf(7);
    const failed = [];
    for (const role of ROLES) {
      await show(board(role, themes));
      for (const text of [' включён', ' выключен', '&nbsp;ждёт нажатия']) {
        await open.page.run((word) => {
          document.querySelector('#soundBtn').innerHTML = `Звук${word}`;
        }, text);
        await twoFrames();
        const problems = await open.page.run(findSoundProblems);
        if (metrics.width > 960) problems.push(...(await checkBoard(themes)));
        if (problems.length > 0) failed.push(`${role},${text}: ${problems.join('; ')}`);
      }
    }
    assert.deepEqual(failed, []);
  });
}

/* ---------- сообщения ---------- */

const PHONE = { width: 360, height: 740, isPhone: true };
const TOAST_SIZES = {
  ...SOUND_SIZES,
  'телефон 360×740, клавиатура': { ...PHONE, height: 440 },
  'телефон набок 740×360, клавиатура': { width: 740, height: 200, isPhone: true },
};

const FREE_SEAT = { ...crowd(1)[0], index: 2, name: '', empty: true };

/** Ошибки разной длины: так выглядят несколько сообщений сразу. */
const MESSAGES = [
  'Сейчас это действие недоступно',
  'Кнопки ещё не открыты',
  'Слишком много запросов. Попробуйте чуть позже',
];

/** Показывает настоящие сообщения: сервер отказывает на сообщение в чат. */
const complain = (messages) =>
  open.page.run(async (errors) => {
    for (const toast of document.querySelectorAll('.toast')) toast.remove();
    const { fetch } = globalThis;
    const form = document.querySelector('.chat-form');
    for (const error of errors) {
      globalThis.fetch = async () => Response.json({ error }, { status: 409 });
      form.querySelector('input').value = 'привет';
      form.requestSubmit();
      for (let wait = 0; wait < 100 && !document.querySelector('#toasts').textContent.includes(error); wait += 1) {
        await new Promise((resolve) => {
          setTimeout(resolve, 5);
        });
      }
    }
    globalThis.fetch = fetch;
    // Новое сообщение всплывает снизу и на занятой машине не встаёт на место даже через два кадра.
    for (const toast of document.querySelectorAll('.toast')) {
      for (const animation of toast.getAnimations()) animation.finish();
    }
  }, messages);

/** Что сообщения закрывают и видно ли последнее целиком. Выполняется на странице. */
function findToastProblems(isCrowded, isWide) {
  const problems = [];
  const list = document.querySelector('#toasts').getBoundingClientRect();
  const toasts = [...document.querySelectorAll('.toast')];
  const shown = toasts.map((toast) => {
    const { left, right, top, bottom } = toast.getBoundingClientRect();
    return { left, right, top: Math.max(top, list.top), bottom: Math.min(bottom, list.bottom) };
  });
  const text = document.createRange();
  text.selectNodeContents(toasts.at(-1));
  const last = text.getBoundingClientRect();
  if (last.top < Math.max(0, list.top) || last.bottom > Math.min(innerHeight, list.bottom) || last.right > innerWidth) {
    problems.push('последнее сообщение видно не целиком');
  }
  if (!isCrowded && toasts.some((toast, index) => shown[index].bottom - shown[index].top < toast.offsetHeight - 1)) {
    problems.push('видны не все сообщения');
  }
  const needed = '#chatInput, .chat-form button, #r-panel :is(button, input), #r-top button, #r-more';
  const elements = document.querySelectorAll(isWide ? `${needed}, .side-head button` : needed);
  for (const element of elements) {
    const box = element.getBoundingClientRect();
    const isCovered = shown.some(
      (toast) =>
        box.height > 0 &&
        toast.bottom > toast.top &&
        toast.left < box.right &&
        toast.right > box.left &&
        toast.top < box.bottom &&
        toast.bottom > box.top,
    );
    if (isCovered) problems.push(`закрыто «${element.textContent.trim() || element.id}»`);
  }
  return problems;
}

for (const [size, metrics] of Object.entries(TOAST_SIZES)) {
  test(`сообщения ничего нужного не закрывают и читаются: ${size}`, options, async () => {
    await open.page.resize(metrics);
    const isKeyboard = size.includes('клавиатура');
    const failed = [];
    const views = {
      табло: (role) => board(role, themesOf(7), { feed: TALK }),
      вопрос: (role) => SCREENS.question(role, CONTENT['text+picture']),
      судейство: (role) => SCREENS.judging(role, CONTENT['text+picture']),
      голосование: (role) => (role === 'host' ? finalJudge(role) : voting(SCREENS.question(role, CONTENT.small))),
      'у зрителя кнопки над чатом': () => ({
        ...board('viewer', themesOf(7)),
        showman: undefined,
        seats: [...crowd(2), FREE_SEAT],
      }),
      пауза: (role) => ({ ...SCREENS.question(role, CONTENT.small), paused: true }),
    };
    for (const [name, view] of Object.entries(views)) {
      for (const role of ['host', 'player']) {
        await show(view(role));
        for (const messages of [MESSAGES.slice(0, 1), MESSAGES]) {
          await complain(messages);
          for (const place of ['начало', 'чат']) {
            await open.page.run((isChat) => {
              document.activeElement?.blur();
              scrollTo({ top: 0 });
              if (!isChat) return;
              const input = document.querySelector('#chatInput');
              input.focus();
              input.scrollIntoView({ block: 'nearest' });
            }, place === 'чат');
            await twoFrames();
            const problems = await open.page.run(findToastProblems, isKeyboard, metrics.width > 960);
            if (problems.length > 0)
              failed.push(`${name}, ${role}, ${messages.length}, ${place}: ${problems.join('; ')}`);
          }
        }
      }
    }
    await open.page.run(() => scrollTo({ top: 0 }));
    assert.deepEqual(failed, []);
  });
}

test('одинаковые сообщения не копятся, а новое объявляется снова', options, async () => {
  await open.page.resize(SIZES['окно 1020×650']);
  await show(SCREENS.question('player', []));
  await complain(MESSAGES.slice(0, 1));
  const added = await open.page.run(async () => {
    const list = document.querySelector('#toasts');
    const first = list.firstElementChild;
    const { fetch } = globalThis;
    globalThis.fetch = async () => Response.json({ error: first.textContent }, { status: 409 });
    document.querySelector('#chatInput').value = 'ещё';
    document.querySelector('.chat-form').requestSubmit();
    await new Promise((resolve) => {
      setTimeout(resolve, 50);
    });
    globalThis.fetch = fetch;
    return {
      count: list.children.length,
      isNew: list.firstElementChild !== first,
      live: list.ariaLive,
      role: list.role,
    };
  });
  assert.deepEqual(added, { count: 1, isNew: true, live: 'assertive', role: 'status' });
});
