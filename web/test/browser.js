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
export const chromePath = [
  process.env.CHROME_PATH,
  '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
  '/usr/bin/google-chrome',
  '/usr/bin/chromium',
  String.raw`C:\Program Files\Google\Chrome\Application\chrome.exe`,
].find((file) => file && existsSync(file));

const picture = (width, height) =>
  `<svg xmlns="http://www.w3.org/2000/svg" width="${width}" height="${height}" viewBox="0 0 ${width} ${height}">
    <rect width="100%" height="100%" fill="#2e7d6b"/>
    <rect x="1%" y="1%" width="98%" height="98%" fill="none" stroke="#fff" stroke-width="${Math.min(width, height) / 40}"/>
    <path d="M0 0L${width} ${height}M${width} 0L0 ${height}" stroke="#ffffff80" stroke-width="2"/>
  </svg>`;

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
    chrome.on('error', reject);
    chrome.on('exit', (code) => reject(new Error(`Chrome закрылся (${code}): ${log}`)));
  });
}

/** Подключается к Chrome и возвращает сокет и функцию, которая шлёт команды первой вкладке. */
async function connect(url) {
  const socket = new WebSocket(url);
  await new Promise((resolve, reject) => {
    socket.addEventListener('open', resolve);
    socket.addEventListener('error', reject);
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
  const send = (method, values, sessionId) =>
    new Promise((resolve, reject) => {
      lastId += 1;
      waiting.set(lastId, { resolve, reject });
      socket.send(JSON.stringify({ id: lastId, sessionId, method, params: values }));
    });
  const { targetInfos } = await send('Target.getTargets');
  const { targetId } = targetInfos.find(({ type }) => type === 'page');
  const { sessionId } = await send('Target.attachToTarget', { targetId, flatten: true });
  return { socket, call: (method, values) => send(method, values, sessionId) };
}

/** Открывает вкладку. */
export async function openPage() {
  const profile = await mkdtemp(path.join(tmpdir(), 'svoyak-chrome-'));
  const chrome = spawn(
    chromePath,
    [
      '--headless=new',
      '--remote-debugging-port=0',
      `--user-data-dir=${profile}`,
      '--no-first-run',
      '--disable-extensions',
      '--mute-audio',
      '--autoplay-policy=no-user-gesture-required',
      'about:blank',
    ],
    { stdio: ['ignore', 'ignore', 'pipe'] },
  );
  const { socket, call } = await connect(await devtoolsUrl(chrome));
  await call('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-reduced-motion', value: 'reduce' }] });

  return {
    call,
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
    async close() {
      const exited = new Promise((resolve) => {
        chrome.on('exit', resolve);
      });
      chrome.kill();
      await exited;
      // Без этого сокет и труба к вспомогательным процессам Chrome не дают Node закончить работу.
      socket.close();
      chrome.stderr.destroy();
      await rm(profile, { recursive: true, force: true, maxRetries: 5 });
    },
  };
}
