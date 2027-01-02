// Переключатель звука в настоящем Chrome: вопрос с аудио, обновление страницы и запрет звука без жеста.

import assert from 'node:assert/strict';
import { after, before, test } from 'node:test';
import { chromePath, openPage, startSite } from './browser.js';
import { board, SCREENS } from './layout-views.js';

const options = { skip: !chromePath && !process.env.CI && 'нет Chrome: укажите его в CHROME_PATH', timeout: 60_000 };
const open = {};
const AUDIO = [{ kind: 'audio', url: '/tone.wav' }];

before(
  async () => {
    if (options.skip) return;
    open.site = await startSite();
    open.page = await openPage({ isSoundFree: false });
    await open.page.resize({ width: 1280, height: 720 });
    open.site.show(SCREENS.question('player', AUDIO));
    await open.page.call('Page.navigate', { url: `${open.site.url}#/room/r1` });
    await waitFor(() => location.href.startsWith('http') && document.readyState === 'complete');
    await open.page.run(() => localStorage.setItem('svoyak:room:r1', 'token'));
  },
  { timeout: 30_000 },
);

after(async () => {
  await open.page?.close();
  open.site?.close();
});

/** Ждёт, пока условие на странице станет верным. */
async function waitFor(check, ...values) {
  for (const started = Date.now(); !(await open.page.run(check, ...values));) {
    if (Date.now() - started > 5000) throw new Error(`не дождались: ${check}`);
    await new Promise((resolve) => {
      setTimeout(resolve, 20);
    });
  }
}

/** Обновляет страницу и ждёт комнату. */
async function reload() {
  await open.page.run(() => {
    globalThis.isOld = true;
  });
  await open.page.call('Page.reload');
  await waitFor(() => !globalThis.isOld && !!document.querySelector('#soundBtn')?.textContent);
}

/** Ждёт надпись на переключателе. */
const waitSound = (text) =>
  waitFor((want) => document.querySelector('#soundBtn')?.innerHTML.replace('&nbsp;', ' ') === want, text);

const player = () =>
  open.page.run(() => {
    const { paused, muted, currentTime } = document.querySelector('#r-stage audio');
    return { paused, muted, currentTime };
  });

const waitPlaying = (from = 0) =>
  waitFor((time) => {
    const audio = document.querySelector('#r-stage audio');
    return !audio.paused && audio.currentTime > time;
  }, from);

/** Настоящее нажатие мышью или пальцем в середину элемента. */
async function pressSound(isTouch) {
  const point = await open.page.run(() => {
    const { left, top, width, height } = document.querySelector('#soundBtn').getBoundingClientRect();
    return { x: left + width / 2, y: top + height / 2 };
  });
  if (isTouch) {
    await open.page.call('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [point] });
    await open.page.call('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] });
    return;
  }
  for (const type of ['mousePressed', 'mouseReleased']) {
    await open.page.call('Input.dispatchMouseEvent', { type, ...point, button: 'left', clickCount: 1 });
  }
}

const DEVICES = {
  компьютер: { width: 1280, height: 720 },
  телефон: { width: 360, height: 740, isPhone: true },
};

for (const [device, metrics] of Object.entries(DEVICES)) {
  test(`звук ждёт нажатия, выключается и помнит выбор: ${device}`, options, async () => {
    const isTouch = metrics.isPhone ?? false;
    await open.page.resize(metrics);
    await open.page.run(() => localStorage.removeItem('svoyak:sound'));
    open.site.show(SCREENS.question('player', AUDIO));
    // Второе обновление: после первого Chrome ещё помнит жест прежней страницы.
    await reload();
    await reload();
    await waitSound('Звук ждёт нажатия');
    const blocked = await player();
    assert.deepEqual([blocked.muted, blocked.paused], [false, true]);

    await pressSound(isTouch);
    await waitSound('Звук включён');
    await waitPlaying();

    await pressSound(isTouch);
    await waitSound('Звук выключен');
    const off = await player();
    assert.deepEqual([off.muted, off.paused], [true, false]);
    await waitPlaying(off.currentTime); // без звука вопрос идёт дальше

    await reload();
    await waitSound('Звук выключен');
    const reloaded = await player();
    assert.equal(reloaded.muted, true);

    await pressSound(isTouch);
    await waitSound('Звук включён');
    await waitPlaying();
    const on = await player();
    assert.equal(on.muted, false);
  });
}

test('звук переключают с клавиатуры, и фокус остаётся на месте', options, async () => {
  await open.page.resize({ width: 1020, height: 650 });
  await open.page.run(() => localStorage.setItem('svoyak:sound', 'off'));
  open.site.show(board('host'));
  await reload();
  await open.page.run(() => document.querySelector('#soundBtn').focus());
  for (const want of ['Звук включён', 'Звук выключен']) {
    const key = { key: 'Enter', code: 'Enter', windowsVirtualKeyCode: 13 };
    await open.page.call('Input.dispatchKeyEvent', { type: 'keyDown', text: '\r', ...key });
    await open.page.call('Input.dispatchKeyEvent', { type: 'keyUp', ...key });
    await waitSound(want);
    assert.equal(await open.page.run(() => document.activeElement.id), 'soundBtn');
  }
});
