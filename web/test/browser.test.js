// Запуск Chrome для проверок вёрстки: неудача понятна и ничего после себя не оставляет.

import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { chmod, mkdtemp, readdir, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { after, before, beforeEach, test } from 'node:test';
import { chromePath, openPage } from './browser.js';

const folders = {};
const oldTemporary = process.env.TMPDIR;

/** Программа, которую запускают вместо Chrome. */
async function fakeChrome(script) {
  const file = path.join(folders.programs, 'chrome');
  await writeFile(file, `#!/bin/sh\n${script}\n`);
  await chmod(file, 0o755);
  return file;
}

const assertClean = async () => assert.deepEqual(await readdir(folders.temporary), [], 'папка Chrome удалена');

/** Жив ли процесс, который записал свой номер в файл. */
function isAlive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

before(async () => {
  folders.programs = await mkdtemp(path.join(tmpdir(), 'svoyak-fake-'));
});

beforeEach(async () => {
  process.env.TMPDIR = oldTemporary ?? '';
  folders.temporary = await mkdtemp(path.join(folders.programs, 'tmp-'));
  process.env.TMPDIR = folders.temporary;
});

after(async () => {
  if (oldTemporary === undefined) delete process.env.TMPDIR;
  else process.env.TMPDIR = oldTemporary;
  // Помощники убитого Chrome живут чуть дольше него и ещё могут писать в его папку.
  await rm(folders.programs, { recursive: true, force: true, maxRetries: 5 });
});

// Вместо Chrome здесь сценарии sh, а временную папку задаёт TMPDIR: в Windows нет ни того, ни другого.
const options = { skip: process.platform === 'win32' && 'нужен sh', timeout: 30_000 };

test('нет Chrome: ошибка называет его и CHROME_PATH', options, async () => {
  for (const executable of ['', '/нет/такого/chrome']) {
    await assert.rejects(openPage({ executable }), /Chrome не найден[^]*CHROME_PATH/);
  }
  await assertClean();
});

test('нет Chrome в CI: проверки вёрстки падают с понятной ошибкой', options, async () => {
  const environment = { ...process.env, CI: '1', CHROME_PATH: '/нет/такого/chrome' };
  delete environment.NODE_TEST_CONTEXT; // иначе вложенный запуск считает себя частью этого
  const file = path.join(import.meta.dirname, 'layout.test.js');
  const { code, output } = await new Promise((resolve) => {
    execFile(process.execPath, ['--test', file], { env: environment }, (error, stdout) => {
      resolve({ code: error?.code, output: stdout });
    });
  });
  assert.equal(code, 1);
  assert.match(output, /Chrome не найден[^]*CHROME_PATH/);
  await assertClean();
});

test('файл Chrome не запускается', options, async () => {
  const executable = await fakeChrome('exit 0');
  await chmod(executable, 0o644);
  await assert.rejects(openPage({ executable }), /Chrome не запустился[^]*CHROME_PATH/);
  await assertClean();
});

test('Chrome закрылся при запуске: видно, что он напечатал', options, async () => {
  const executable = await fakeChrome('echo "нет библиотеки" >&2; exit 7');
  await assert.rejects(openPage({ executable }), /закрылся при запуске \(7\)[^]*CHROME_PATH[^]*нет библиотеки/);
  await assertClean();
});

test('Chrome не сообщил адрес и не слушается: его ждут недолго и завершают', options, async () => {
  const pidFile = path.join(folders.programs, 'pid');
  const executable = await fakeChrome(`trap '' TERM; echo $$ > '${pidFile}'; while :; do sleep 0.1; done`);
  await assert.rejects(openPage({ executable, timeout: 500 }), /не ответил за 500 мс[^]*CHROME_PATH/);
  const pid = Number(await readFile(pidFile, 'utf8'));
  assert.equal(isAlive(pid), false, 'процесс завершён');
  await assertClean();
});

const withChrome = { ...options, skip: options.skip || (!chromePath && !process.env.CI && 'нет Chrome') };

test('Chrome закрылся сам: команды не зависают, а close() убирает за ним', withChrome, async () => {
  const page = await openPage();
  process.kill(page.pid, 'SIGKILL');
  while (isAlive(page.pid)) await new Promise((resolve) => setTimeout(resolve, 10));
  await assert.rejects(
    page.run(() => 1),
    /Chrome закрылся/,
  );
  await page.close();
  await page.close();
  await assertClean();
});
