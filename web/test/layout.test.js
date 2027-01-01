// Вёрстка окна вопроса в настоящем Chrome: всё ли видно ведущему, игроку и зрителю.
// Нет Chrome — локально проверки пропускаются, а в CI это ошибка.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';
import { chromePath, openPage, startSite } from './browser.js';
import { CONTENT, finalJudge, SCREENS } from './layout-views.js';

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
    [...document.querySelectorAll('#r-stage :is(img, video)')].every((item) => item.naturalWidth || item.videoWidth);
  for (const started = Date.now(); !isReady();) {
    if (Date.now() - started > 5000) throw new Error('страница не показала состояние или его медиа');
    await new Promise((resolve) => {
      requestAnimationFrame(resolve);
    });
  }
  await new Promise((resolve) => {
    requestAnimationFrame(resolve);
  });
  await new Promise((resolve) => {
    requestAnimationFrame(resolve);
  });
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
  check(body.scrollTop === 0 && box(body.firstElementChild).top >= area.top - 1, 'начало вопроса срезано');
  check(area.bottom <= (isPanelBelow ? panel.top : innerHeight) + 1, 'окно вопроса уходит под панель');
  check(area.height >= 140, `окно вопроса слишком низкое: ${area.height}`);
  check(body.scrollWidth <= body.clientWidth, 'вопрос шире окна');
  check(isLong || body.scrollHeight <= body.clientHeight + 1, 'содержимое не поместилось');
  for (const media of body.querySelectorAll('.q-media, .q-frame')) {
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
    // Первый жест убирает кнопку «Включить звук»: к вопросу он всегда уже был.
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
      const problems = await open.page.run(findProblems, isScrollable(size, screen, name));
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
    assert.deepEqual(await open.page.run(findProblems, false), [], size);
  }
});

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
