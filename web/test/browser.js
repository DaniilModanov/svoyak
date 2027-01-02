// Настоящий Chrome без экрана для проверок вёрстки: управляем им по DevTools-протоколу
// средствами самого Node, поэтому новых зависимостей нет.

import { spawn } from 'node:child_process';
import { existsSync } from 'node:fs';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { createServer } from 'node:http';
import { tmpdir } from 'node:os';
import path from 'node:path';

const STATIC = path.join(import.meta.dirname, '../static');
const TYPES = { '.html': 'text/html', '.css': 'text/css', '.js': 'text/javascript' };

/** Путь к Chrome: CHROME_PATH или обычные места; undefined — браузера нет. */
export const chromePath =
  process.env.CHROME_PATH ||
  [
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/google-chrome',
    '/usr/bin/chromium',
    String.raw`C:\Program Files\Google\Chrome\Application\chrome.exe`,
  ].find((file) => existsSync(file));

const HINT = 'Путь к Chrome можно задать в CHROME_PATH';

const picture = (width, height) =>
  `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}">
    <rect width="100%" height="100%" fill="#2e7d6b"/>
    <rect x="1%" y="1%" width="98%" height="98%" fill="none" stroke="#fff" stroke-width="${Math.min(width, height) / 40}"/>
    <path d="M0 0L${width} ${height}M${width} 0L0 ${height}" stroke="#ffffff80" stroke-width="2"/>
  </svg>`;

/** Полминуты тихого гудка в WAV: 8 бит, 8000 отсчётов в секунду. */
function tone() {
  const rate = 8000;
  const samples = Buffer.from({ length: rate * 30 }, (_, index) => 128 + Math.round(20 * Math.sin(index / 3)));
  const head = Buffer.alloc(44);
  head.write('RIFF', 0);
  head.writeUInt32LE(36 + samples.length, 4);
  head.write('WAVEfmt ', 8);
  head.writeUInt32LE(16, 16);
  head.writeUInt16LE(1, 20); // PCM
  head.writeUInt16LE(1, 22); // один канал
  head.writeUInt32LE(rate, 24);
  head.writeUInt32LE(rate, 28);
  head.writeUInt16LE(1, 32);
  head.writeUInt16LE(8, 34);
  head.write('data', 36);
  head.writeUInt32LE(samples.length, 40);
  return Buffer.concat([head, samples]);
}

/** Раздаёт настоящий клиент, а вместо игры — состояния, которые велел показать тест. */
export async function startSite() {
  const streams = new Set();
  let view;
  const server = createServer(async (request, response) => {
    const { pathname } = new URL(request.url, 'http://localhost');
    const send = (type, body, code = 200) => response.writeHead(code, { 'Content-Type': type }).end(body);
    const size = /^\/picture\/(\d+)x(\d+)$/.exec(pathname);
    if (size) {
      send('image/svg+xml', picture(Number(size[1]), Number(size[2])));
      return;
    }
    switch (pathname) {
      case '/insert': {
        send('text/html', '<body style="background:#fda">HTML');
        break;
      }
      case '/tone.wav': {
        send('audio/wav', tone());
        break;
      }
      case '/api/rooms/r1': {
        send('application/json', JSON.stringify({ room: { id: 'r1' }, clientId: 'c' }));
        break;
      }
      case '/api/rooms/r1/events': {
        response.writeHead(200, { 'Content-Type': 'text/event-stream' }).flushHeaders();
        streams.add(response);
        request.on('close', () => streams.delete(response));
        if (view) response.write(`data: ${JSON.stringify(view)}\n\n`);
        break;
      }
      default: {
        const file = path.join(STATIC, pathname === '/' ? 'index.html' : path.basename(pathname));
        if (existsSync(file)) send(TYPES[path.extname(file)], await readFile(file));
        else send('text/plain', '', 404);
      }
    }
  });
  await new Promise((resolve) => {
    server.listen(0, '127.0.0.1', resolve);
  });
  return {
    url: `http://127.0.0.1:${server.address().port}/`,
    show(next) {
      view = next;
      for (const stream of streams) stream.write(`data: ${JSON.stringify(view)}\n\n`);
    },
    close() {
      server.closeAllConnections();
      server.close();
    },
  };
}

/** Chrome печатает адрес для управления в stderr. */
function devtoolsUrl(chrome) {
  return new Promise((resolve, reject) => {
    let log = '';
    chrome.stderr.on('data', (chunk) => {
      log += chunk;
      const url = /ws:\/\/\S+/.exec(log)?.[0];
      if (url) resolve(url);
    });
    chrome.on('error', (cause) => {
      reject(new Error(`Chrome не запустился: ${cause.message}. ${HINT}`, { cause }));
    });
    chrome.on('exit', (code, signal) => {
      reject(new Error(`Chrome закрылся при запуске (${code ?? signal}). ${HINT}\n${log}`));
    });
  });
}

/** Подключается к Chrome и возвращает сокет и функцию, которая шлёт команды первой вкладке. */
async function connect(chrome) {
  const socket = new WebSocket(await devtoolsUrl(chrome));
  await new Promise((resolve, reject) => {
    socket.addEventListener('open', resolve);
    socket.addEventListener('error', () => reject(new Error('Chrome не принял подключение')));
  });
  const waiting = new Map();
  let lastId = 0;
  socket.addEventListener('message', ({ data }) => {
    const { id, result, error } = JSON.parse(data);
    if (!waiting.has(id)) return;
    const { resolve, reject } = waiting.get(id);
    waiting.delete(id);
    if (error) reject(new Error(error.message));
    else resolve(result);
  });
  // Chrome закрылся — ответов больше не будет.
  socket.addEventListener('close', () => {
    for (const { reject } of waiting.values()) reject(new Error('Chrome закрылся'));
    waiting.clear();
  });
  const send = (method, values, sessionId) =>
    new Promise((resolve, reject) => {
      if (socket.readyState !== WebSocket.OPEN) {
        reject(new Error('Chrome закрылся'));
        return;
      }
      lastId += 1;
      waiting.set(lastId, { resolve, reject });
      socket.send(JSON.stringify({ id: lastId, sessionId, method, params: values }));
    });
  const { targetInfos } = await send('Target.getTargets');
  const { targetId } = targetInfos.find(({ type }) => type === 'page');
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  const call = (method, values) => send(method, values, sessionId);
  await call('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] });
  return { socket, call };
}

/** Завершает Chrome, даже если он уже закрылся, не запустился или не слушается, и удаляет его папку. */
async function stop(chrome, profile) {
  if (chrome.pid !== undefined && chrome.exitCode === null && chrome.signalCode === null) {
    const exited = new Promise((resolve) => {
      chrome.on('exit', resolve);
    });
    chrome.kill();
    const force = setTimeout(() => chrome.kill('SIGKILL'), 3000);
    await exited;
    clearTimeout(force);
  }
  // Без этого труба к вспомогательным процессам Chrome не даёт Node закончить работу.
  chrome.stderr?.destroy();
  await rm(profile, { recursive: true, force: true, maxRetries: 5 });
}

/** Ждёт готовности не дольше timeout мс. */
async function within(timeout, ready) {
  let timer;
  const late = new Promise((resolve, reject) => {
    timer = setTimeout(() => reject(new Error(`Chrome не ответил за ${timeout} мс. ${HINT}`)), timeout);
  });
  try {
    return await Promise.race([ready, late]);
  } finally {
    clearTimeout(timer);
  }
}

/** Запускает Chrome и подключается к нему. Не вышло — не оставляет ни процесса, ни папки. */
async function launch(executable, timeout, isSoundFree) {
  if (!executable || !existsSync(executable)) {
    throw new Error(`Chrome не найден${executable ? `: ${executable}` : ''}. ${HINT}`);
  }
  const profile = await mkdtemp(path.join(tmpdir(), 'svoyak-chrome-'));
  const chrome = spawn(
    executable,
    [
      '--headless=new',
      '--remote-debugging-port=0',
      `--user-data-dir=${profile}`,
      '--no-first-run',
      '--disable-extensions',
      '--mute-audio',
      `--autoplay-policy=${isSoundFree ? 'no-user-gesture-required' : 'document-user-activation-required'}`,
      'about:blank',
    ],
    // Убитый Chrome оставляет свой сокет во временной папке: пусть она будет внутри профиля.
    { stdio: ['ignore', 'ignore', 'pipe'], env: { ...process.env, TMPDIR: profile } },
  );
  try {
    const { socket, call } = await within(timeout, connect(chrome));
    return {
      pid: chrome.pid,
      call,
      async close() {
        socket.close();
        await stop(chrome, profile);
      },
    };
  } catch (error) {
    await stop(chrome, profile);
    throw error;
  }
}

/** Открывает вкладку. isSoundFree — звук разрешён без жеста, а не как у обычного пользователя. */
export async function openPage({ executable = chromePath, timeout = 20_000, isSoundFree = true } = {}) {
  const { pid, call, close } = await launch(executable, timeout, isSoundFree);
  return {
    pid,
    call,
    close,
    /** Выполняет функцию на странице и возвращает её результат. */
    async run(task, ...values) {
      const { result, exceptionDetails } = await call('Runtime.evaluate', {
        expression: `(${task})(...${JSON.stringify(values)})`,
        awaitPromise: true,
        returnByValue: true,
      });
      if (exceptionDetails) throw new Error(exceptionDetails.exception?.description ?? exceptionDetails.text);
      return result.value;
    },
    async resize({ width, height, isPhone = false }) {
      await call('Emulation.setDeviceMetricsOverride', { width, height, deviceScaleFactor: 1, mobile: isPhone });
      await call('Emulation.setTouchEmulationEnabled', { enabled: isPhone });
    },
  };
}
