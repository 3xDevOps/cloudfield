import test from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { mkdtemp, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { BrowserSession, limits } from './session.mjs';
import { encodeFrame, frameGap } from './stream.mjs';
import { renderTerminal } from './terminal.mjs';
import { startServer } from './server.mjs';

// Without Chromium: node --test --test-name-pattern='^pure boundaries:' companion.test.mjs
// The complete suite intentionally requires a working non-root Chromium sandbox.
test('pure boundaries: transport and terminal reject oversized or unsupported captures', async () => {
  assert.throws(() => encodeFrame({}, Buffer.alloc(limits.frame + 1)), { code: 'resource_limit' });
  assert.throws(() => encodeFrame({ title: 'x'.repeat(16385) }, Buffer.from('image')), { code: 'resource_limit' });
  const snapshot = { session_id: 'terminal', screen_revision: 1, output_position: 0, captured_at: new Date().toISOString(), cols: 80, rows: 24, vt: '\x1b_Ga=T;payload\x1b\\' };
  await assert.rejects(renderTerminal(null, snapshot), { code: 'unsupported_graphics' });
  await assert.rejects(renderTerminal(null, { ...snapshot, vt: '', cols: 321 }), { code: 'invalid_request' });
  await assert.rejects(renderTerminal(null, { ...snapshot, vt: '', output_position: 2 ** 53 }), { code: 'invalid_request' });
});

test('detached DOM targets, navigation, popups and reset preserve session boundaries', { timeout: 120000 }, async (t) => {
  const app = http.createServer((request, response) => {
    if (request.url === '/failure') { response.writeHead(503); response.end('failure'); return; }
    response.setHeader('Content-Type', 'text/html');
    response.end('<!doctype html><title>Boundary fixture</title><button id="target" onclick="window.clicks=(window.clicks||0)+1">Target</button><input id="value" aria-label="Value"><a href="/popup" target="_blank">Popup</a>');
  });
  await new Promise((resolve, reject) => { app.once('error', reject); app.listen(0, '127.0.0.1', resolve); });
  t.after(async () => { app.closeAllConnections(); await new Promise((resolve) => app.close(resolve)); });
  const session = await BrowserSession.launch();
  t.after(() => session.close());
  const origin = `http://127.0.0.1:${app.address().port}`;
  let { page } = await session.execute({ operation: 'open', url: origin, width: 800, height: 600 });
  assert.deepEqual([page.width, page.height], [800, 600]);
  const longWait = await session.execute({ ...page, operation: 'wait', condition: 'url', text: origin, timeout_ms: 30000 });
  assert.equal(longWait.matched, true);
  const state = session.pages.get(page.page_id);
  const first = await session.execute({ ...page, operation: 'snapshot' });
  const target = first.snapshot.nodes.find((node) => node.name === 'Target' && node.role === 'button');
  assert.ok(target);
  await state.page.evaluate(() => document.getElementById('target').replaceWith(document.getElementById('target').cloneNode(true)));
  await assert.rejects(session.execute({ ...page, operation: 'click', node_id: target.node_id }), { code: 'stale_target' });
  assert.equal(await state.page.evaluate(() => window.clicks || 0), 0, 'replacement must not receive the stale action');
  const second = await session.execute({ ...page, operation: 'snapshot' });
  const current = second.snapshot.nodes.find((node) => node.name === 'Target' && node.role === 'button');
  await session.execute({ ...page, operation: 'click', node_id: current.node_id });
  assert.equal(await state.page.evaluate(() => window.clicks), 1);
  const input = second.snapshot.nodes.find((node) => node.role === 'textbox' && node.name === 'Value');
  await session.execute({ ...page, operation: 'fill', node_id: input.node_id, text: 'typed' });
  await session.execute({ ...page, operation: 'fill', node_id: input.node_id, text: '' });
  assert.equal(await state.page.locator('#value').inputValue(), '');
  await state.page.evaluate(() => {
    document.getElementById('target').addEventListener('click', (event) => { window.shiftClicked = event.shiftKey; });
    document.getElementById('value').addEventListener('keydown', (event) => { window.controlPressed = event.ctrlKey; });
  });
  await session.execute({ ...page, operation: 'click', node_id: current.node_id, modifiers: ['Shift'] });
  assert.equal(await state.page.evaluate(() => window.shiftClicked), true);
  await session.execute({ ...page, operation: 'key', node_id: input.node_id, key: 'a', modifiers: ['Control'] });
  assert.equal(await state.page.evaluate(() => window.controlPressed), true);
  await assert.rejects(session.execute({ ...page, operation: 'pointer', action: 'click', x: 1, y: 1, modifiers: ['Shift'] }), { code: 'invalid_request' });
  await state.page.evaluate(() => { document.body.style.height = '2000px'; });
  const full = await session.capture({ ...page, full_page: true });
  assert.ok(full.metadata.height >= 2000 && full.metadata.height > page.height);
  assert.equal(full.bytes.readUInt32BE(20), full.metadata.height);
  assert.equal(full.metadata.viewport_id, '', 'document-coordinate evidence is not a viewport input frame');
  await state.page.evaluate(() => { document.body.style.height = '9000px'; });
  await assert.rejects(session.capture({ ...page, full_page: true }), { code: 'resource_limit' });
  await state.page.evaluate(() => { document.body.style.height = ''; });
  const oldViewport = page.viewport_id;
  ({ page } = await session.execute({ ...page, operation: 'viewport', width: 640, height: 480 }));
  await assert.rejects(session.execute({ ...page, operation: 'pointer', viewport_id: oldViewport, action: 'click', x: 1, y: 1 }), { code: 'stale_viewport' });
  const oldPage = page;
  ({ page } = await session.execute({ ...page, operation: 'navigate', url: `${origin}/next` }));
  await assert.rejects(session.execute({ ...oldPage, operation: 'click', node_id: current.node_id }), { code: 'stale_target' });
  const popupReady = state.page.waitForEvent('popup');
  await state.page.getByText('Popup', { exact: true }).click();
  const popup = await popupReady;
  await popup.waitForLoadState('domcontentloaded');
  const pages = await session.execute({ operation: 'pages' });
  assert.ok(pages.pages.some((entry) => entry.url === `${origin}/popup`));
  await state.page.evaluate(async () => {
    localStorage.setItem('session-secret', 'present');
    document.cookie = 'session-cookie=present';
    for (let index = 0; index < 110; index++) console.error(`error-${index}`);
    await fetch('/failure');
  });
  const logs = await session.execute({ ...page, operation: 'console', after: 0 });
  assert.equal(logs.truncated, true);
  assert.equal(logs.logs.length, limits.logs);
  assert.ok(logs.logs.some((entry) => entry.text === 'error-109'));
  const network = await session.execute({ ...page, operation: 'network', after: 0 });
  assert.ok(network.logs.some((entry) => entry.status === 503));
  const process = session.processID;
  const listed = (await session.execute({ operation: 'pages' })).pages.find((entry) => entry.page_id === page.page_id);
  const bound = { operation: 'reset_page', session_id: page.session_id, page_id: listed.page_id, page_revision: listed.page_revision, host: new URL(listed.url).host };
  await assert.rejects(session.execute({ ...bound, page_revision: listed.page_revision + 1 }), { code: 'stale_target' });
  await assert.rejects(session.execute({ ...bound, host: 'elsewhere.test' }), { code: 'stale_target' });
  for (const field of ['page_id', 'page_revision', 'host']) {
    await assert.rejects(session.execute({ operation: 'reset', session_id: page.session_id, [field]: bound[field] }), { code: 'invalid_request' });
  }
  assert.equal(session.sessionID, page.session_id);
  const reset = await session.execute(bound);
  assert.equal(reset.pages.length, 0);
  assert.equal(session.processID, process);
  await assert.rejects(session.execute({ ...page, operation: 'snapshot' }), { code: 'stale_target' });
  ({ page } = await session.execute({ operation: 'open', session_id: reset.session_id, url: origin }));
  const clean = session.pages.get(page.page_id).page;
  assert.deepEqual(await clean.evaluate(() => [localStorage.getItem('session-secret'), document.cookie]), [null, '']);
  await clean.evaluate(() => {
    const hidden = document.createElement('div');
    hidden.style.display = 'none';
    hidden.innerHTML = '<span>hidden</span>'.repeat(10001);
    document.body.prepend(hidden);
  });
  const bounded = await session.execute({ ...page, operation: 'snapshot' });
  assert.equal(bounded.snapshot.truncated, true, 'DOM scan cap must not claim a complete observation');
});

test('a card run reads an unmatched wait as its timeout and scrolls at a viewport point', { timeout: 120000 }, async (t) => {
  const app = http.createServer((request, response) => {
    response.setHeader('Content-Type', 'text/html');
    response.end('<!doctype html><title>Card fixture</title><div style="height:3000px"></div>');
  });
  await new Promise((resolve, reject) => { app.once('error', reject); app.listen(0, '127.0.0.1', resolve); });
  t.after(async () => { app.closeAllConnections(); await new Promise((resolve) => app.close(resolve)); });
  const session = await BrowserSession.launch();
  t.after(() => session.close());
  const { page } = await session.execute({ operation: 'open', url: `http://127.0.0.1:${app.address().port}`, width: 800, height: 600 });
  const state = session.pages.get(page.page_id);
  const waited = await session.execute({ ...page, operation: 'wait', condition: 'text', text: 'Never shown', timeout_ms: 500 });
  assert.equal(waited.matched, false);
  assert.equal(waited.timed_out, true);
  await session.execute({ ...page, operation: 'scroll', viewport_id: page.viewport_id, x: page.width / 2, y: page.height / 2, delta_x: 0, delta_y: 400 });
  await state.page.waitForFunction(() => window.scrollY > 0);
});

test('a wait whose page does not answer before its deadline reads as timed out', { timeout: 120000 }, async (t) => {
  const { call, origin, session } = await liveCompanion(t, '<!doctype html><title>Busy</title>busy');
  const { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const native = session.pages.get(page.page_id).page;
  await native.evaluate(() => {
    Object.defineProperty(document, 'readyState', { get() { throw new Error('load check failed'); } });
    window.reads = 0;
    Object.defineProperty(document.body, 'innerText', { get() {
      window.reads++;
      const start = performance.now();
      while (performance.now() - start < 2000);
      return this.textContent;
    } });
  });
  await assert.rejects(call('/command', { ...page, operation: 'wait', condition: 'load', timeout_ms: 500 }), /load check failed/);
  // Keep the companion wall clock behind the deadline while real timers and Chromium run.
  const now = Date.now();
  t.mock.method(Date, 'now', () => now);
  const waited = await call('/command', { ...page, operation: 'wait', condition: 'text', text: 'Never shown', timeout_ms: 500 });
  assert.deepEqual([waited.matched, waited.timed_out], [false, true]);
  assert.equal(await native.evaluate(() => window.reads), 1);
});

test('physical input keeps live identity and the last observed title until observation refreshes it', { timeout: 120000 }, async (t) => {
  const fixture = await liveCompanion(t, '<!doctype html><title>Observed title</title><button style="position:absolute;left:20px;top:10px;width:120px;height:40px" onpointerdown="document.title=\'Pressed title\';window.presses=(window.presses||0)+1">Press</button><input aria-label="Value" style="position:absolute;left:20px;top:80px" onkeydown="document.title=\'Typed title\'">');
  const { session, origin, call } = fixture;
  let { page } = await call('/command', { operation: 'open', url: origin, width: 640, height: 480 });
  const state = session.pages.get(page.page_id);
  await state.page.waitForLoadState('load');
  ({ page } = await call('/command', { ...page, operation: 'snapshot' }));
  assert.equal(page.title, 'Observed title');
  const pressed = await call('/command', { ...page, operation: 'pointer', action: 'down', x: 80, y: 25 });
  assert.equal(await state.page.evaluate(() => window.presses), 1);
  assert.equal(await state.page.title(), 'Pressed title');
  assert.deepEqual(pressed.page, page, 'input keeps authoritative geometry and identity without replacing the observed title');
  await call('/command', { ...pressed.page, operation: 'pointer', action: 'up', x: 80, y: 25 });
  ({ page } = await call('/command', { ...page, operation: 'snapshot' }));
  assert.equal(page.title, 'Pressed title');
  await state.page.getByLabel('Value').focus();
  const typed = await call('/command', { ...page, operation: 'key', key: 'K' });
  assert.equal(await state.page.getByLabel('Value').inputValue(), 'K');
  assert.equal(await state.page.title(), 'Typed title');
  assert.deepEqual(typed.page, page);
  ({ page } = await call('/command', { ...page, operation: 'snapshot' }));
  assert.equal(page.title, 'Typed title');
  const navigated = await call('/command', { ...page, operation: 'navigate', url: `${origin}/next` });
  assert.equal(navigated.page.url, `${origin}/next`);
  assert.notEqual(navigated.page.page_revision, page.page_revision);
  assert.equal(navigated.page.title, 'Observed title', 'navigation must not retain the previous document title');
  await assert.rejects(session.execute({ ...page, operation: 'snapshot' }), { code: 'stale_target', message: 'Page navigated; list pages again for the current revision' });
});

test('physical pointer targeting survives an intervening DOM click elsewhere', { timeout: 120000 }, async (t) => {
  const { session, origin, call } = await liveCompanion(t, '<!doctype html><script>window.hits=[]</script><button style="position:absolute;left:20px;top:20px;width:100px;height:40px" onclick="window.hits.push(this.textContent)">A</button><button style="position:absolute;left:200px;top:20px;width:100px;height:40px" onclick="window.hits.push(this.textContent)">B</button>');
  const { page } = await call('/command', { operation: 'open', url: origin, width: 640, height: 480 });
  const state = session.pages.get(page.page_id);
  await state.page.waitForLoadState('load');
  const observed = await call('/command', { ...page, operation: 'snapshot' });
  const other = observed.snapshot.nodes.find((node) => node.role === 'button' && node.name === 'B');
  assert.ok(other);
  await call('/command', { ...page, operation: 'pointer', action: 'move', x: 60, y: 40 });
  await call('/command', { ...page, operation: 'pointer', action: 'down', x: 60, y: 40 });
  await call('/command', { ...page, operation: 'pointer', action: 'up', x: 60, y: 40 });
  await call('/command', { ...page, operation: 'click', node_id: other.node_id });
  // No preceding physical move: the DOM click moved Playwright's pointer to B.
  await call('/command', { ...page, operation: 'pointer', action: 'down', x: 60, y: 40 });
  await call('/command', { ...page, operation: 'pointer', action: 'up', x: 60, y: 40 });
  assert.deepEqual(await state.page.evaluate(() => window.hits), ['A', 'B', 'A']);
});

async function liveCompanion(t, html) {
  const app = http.createServer(typeof html === 'function' ? html : (request, response) => {
    response.setHeader('Content-Type', 'text/html');
    response.end(html);
  });
  await new Promise((resolve, reject) => { app.once('error', reject); app.listen(0, '127.0.0.1', resolve); });
  t.after(async () => { app.closeAllConnections(); await new Promise((resolve) => app.close(resolve)); });
  const directory = await mkdtemp(join(tmpdir(), 'cloudfield-browser-test-'));
  t.after(() => rm(directory, { recursive: true, force: true }));
  const socketPath = join(directory, 'browser.sock');
  let session;
  const companion = await startServer({ socketPath, creationKey: 'companion-test', launch: async () => { session = await BrowserSession.launch(); return session; } });
  t.after(() => companion.close());
  await companion.ready;
  const call = (path, value) => new Promise((resolve, reject) => {
    const request = http.request({ socketPath, path, method: 'POST' }, (response) => {
      const chunks = [];
      response.on('data', (chunk) => chunks.push(chunk));
      response.on('error', reject);
      response.on('end', () => {
        const result = JSON.parse(Buffer.concat(chunks));
        if (response.statusCode !== 200) reject(Object.assign(new Error(result.error.message), result.error));
        else resolve(result);
      });
    });
    request.on('error', reject);
    request.setTimeout(15000, () => request.destroy(new Error('Companion request timed out')));
    request.end(JSON.stringify(value));
  });
  const watch = (page, phase) => {
    const records = [];
    let received = 0;
    let stream;
    const first = new Promise((resolve, reject) => {
      stream = http.request({ socketPath, path: '/stream', method: 'POST' }, (response) => {
        if (response.statusCode !== 200) { reject(new Error(`Stream HTTP ${response.statusCode}`)); response.resume(); return; }
        let buffered = Buffer.alloc(0);
        response.on('error', reject);
        response.on('data', (chunk) => {
          buffered = Buffer.concat([buffered, chunk]);
          while (buffered.length >= 8) {
            const metadataSize = buffered.readUInt32BE(0);
            const imageSize = buffered.readUInt32BE(4);
            if (buffered.length < 8 + metadataSize + imageSize) break;
            const record = { metadata: JSON.parse(buffered.subarray(8, 8 + metadataSize)), bytes: buffered.subarray(8 + metadataSize, 8 + metadataSize + imageSize) };
            buffered = buffered.subarray(8 + metadataSize + imageSize);
            records.push(record);
            received++;
            if (records.length > 32) records.shift();
            resolve(record);
          }
        });
      });
      stream.on('error', reject);
      stream.setTimeout(45000, () => stream.destroy(new Error(`Current frame timed out: ${phase}`)));
      stream.end(JSON.stringify(page));
    });
    t.after(() => stream.destroy());
    return { first, records, received: () => received, close: () => stream.destroy() };
  };
  return { session, call, watch, socketPath, origin: `http://127.0.0.1:${app.address().port}` };
}

test('late static viewers receive original current pixels and invalidated frames never cross page geometry', { timeout: 120000 }, async (t) => {
  const { session, call, watch, origin } = await liveCompanion(t, '<!doctype html><title>Static observers</title><style>body{background:#14532d;color:white}</style><h1>Unchanged current content</h1><script>window.boot=crypto.randomUUID()</script>');
  let { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const native = session.pages.get(page.page_id).page;
  const boot = await native.evaluate(() => window.boot);
  const first = watch(page, 'initial viewer');
  await first.first;
  await delay(250); // Let the initial compositor updates settle, without changing the app.
  const second = watch(page, 'late static viewer');
  const replay = await second.first;
  let original;
  const deadline = Date.now() + 2000;
  do {
    original = first.records.find((record) => record.metadata.sequence === replay.metadata.sequence);
    if (!original) await delay(10);
  } while (!original && Date.now() < deadline);
  assert.ok(original, 'late viewer receives a frame already observed by the first viewer');
  assert.deepEqual(replay, original, 'pixels, actual timestamp, revision and viewport must remain unchanged');
  assert.equal(replay.metadata.viewport_id, page.viewport_id);
  assert.equal(await native.evaluate(() => window.boot), boot, 'attaching must not reload the app');
  second.close();
  ({ page } = await call('/command', { ...page, operation: 'viewport', width: 640, height: 480 }));
  const resized = watch(page, 'resized static page');
  const resizedFrame = await resized.first;
  assert.equal(resizedFrame.metadata.viewport_id, page.viewport_id);
  assert.deepEqual([resizedFrame.metadata.width, resizedFrame.metadata.height], [640, 480]);
  assert.ok(resizedFrame.metadata.sequence > replay.metadata.sequence);
  resized.close();
  const viewport = page.viewport_id;
  ({ page } = await call('/command', { ...page, operation: 'viewport', width: 640, height: 480 }));
  assert.equal(page.viewport_id, viewport, 'unchanged geometry keeps its frame identity');
  const unchanged = watch(page, 'unchanged viewport');
  const unchangedFrame = await unchanged.first;
  assert.equal(unchangedFrame.metadata.viewport_id, viewport);
  assert.deepEqual([unchangedFrame.metadata.width, unchangedFrame.metadata.height], [640, 480]);
  unchanged.close();
  ({ page } = await call('/command', { ...page, operation: 'navigate', url: `${origin}/next` }));
  const navigated = watch(page, 'navigation');
  const nextFrame = await navigated.first;
  assert.equal(nextFrame.metadata.page_revision, page.page_revision);
  assert.equal(nextFrame.metadata.viewport_id, page.viewport_id);
  assert.ok(nextFrame.metadata.sequence > resizedFrame.metadata.sequence);
  first.close();
  navigated.close();
  await delay(100);
  const reattached = await watch(page, 'stream restart').first;
  assert.ok(reattached.metadata.sequence > nextFrame.metadata.sequence, 'stream restart cannot reuse its old cache');
});

test('viewers get paced frames at twice the page size, also after a resize, and the last change of a burst', { timeout: 120000 }, async (t) => {
  const { session, call, watch, origin } = await liveCompanion(t, `<!doctype html><title>Animation</title><style>body{margin:0;background:#111}#box{position:absolute;width:120px;height:120px;background:#fff}</style><div id="box"></div><script>
    let tick = 0;
    window.spinning = true;
    (function spin() { if (window.spinning) box.style.left = (tick++ * 4) % 500 + 'px'; requestAnimationFrame(spin); })();
    window.burst = (final) => new Promise((resolve) => {
      let steps = 30;
      (function step() {
        document.body.style.background = --steps ? 'rgb(' + steps * 8 + ',0,' + (255 - steps * 8) + ')' : final;
        if (steps) requestAnimationFrame(step); else resolve();
      })();
    });
  </script>`);
  let { page } = await call('/command', { operation: 'open', url: origin, width: 640, height: 480 });
  const native = session.pages.get(page.page_id).page;
  const capture = await session.capture(page);
  assert.deepEqual([capture.bytes.readUInt32BE(16), capture.bytes.readUInt32BE(20)], [640, 480], 'agent screenshots keep CSS pixels');
  const decode = (bytes) => native.evaluate(async (data) => {
    const image = await createImageBitmap(new Blob([Uint8Array.from(atob(data), (char) => char.charCodeAt(0))], { type: 'image/jpeg' }));
    const context = new OffscreenCanvas(image.width, image.height).getContext('2d');
    context.drawImage(image, 0, 0);
    return { size: [image.width, image.height], center: [...context.getImageData(image.width >> 1, image.height >> 1, 1, 1).data.slice(0, 3)] };
  }, bytes.toString('base64'));
  const rates = async (viewer) => {
    const received = viewer.received();
    const sequence = viewer.records.at(-1).metadata.sequence;
    await delay(2000);
    return { viewer: (viewer.received() - received) / 2, chromium: (viewer.records.at(-1).metadata.sequence - sequence) / 2 };
  };
  const viewer = watch(page, 'animating page');
  const first = await viewer.first;
  assert.deepEqual([first.metadata.width, first.metadata.height], [640, 480]);
  assert.deepEqual((await decode(first.bytes)).size, [1280, 960]);
  let rate = await rates(viewer);
  assert.ok(rate.viewer > 10 && rate.viewer <= 25, `viewer gets ${rate.viewer} frames a second`);
  assert.ok(rate.chromium <= 25, `Chromium encodes ${rate.chromium} frames a second`);
  ({ page } = await call('/command', { ...page, operation: 'viewport', width: 800, height: 600 }));
  rate = await rates(viewer);
  assert.ok(rate.viewer > 10 && rate.viewer <= 25, `viewer gets ${rate.viewer} frames a second after a resize`);
  const resized = viewer.records.at(-1);
  assert.deepEqual([resized.metadata.viewport_id, resized.metadata.width, resized.metadata.height], [page.viewport_id, 800, 600]);
  assert.deepEqual((await decode(resized.bytes)).size, [1600, 1200]);
  await native.evaluate(() => { window.spinning = false; });
  const near = (center, rgb) => center.every((value, index) => Math.abs(value - rgb[index]) <= 24);
  for (const final of [[0, 200, 0], [200, 200, 0], [0, 200, 200]]) {
    await native.evaluate((rgb) => window.burst(`rgb(${rgb})`), final);
    const deadline = Date.now() + 3000;
    let center;
    do {
      await delay(100);
      ({ center } = await decode(viewer.records.at(-1).bytes));
    } while (!near(center, final) && Date.now() < deadline);
    assert.ok(near(center, final), `viewer shows the burst's last color ${final}, not ${center}`);
  }
});

test('a page whose dense frame exceeds the transport limit streams at page-size pixels', { timeout: 120000 }, async (t) => {
  const { session, call, watch, origin } = await liveCompanion(t, `<!doctype html><title>Noise</title><style>body{margin:0}canvas{display:block;width:100vw;height:100vh}</style><canvas id="noise"></canvas><script>
    noise.width = innerWidth * devicePixelRatio;
    noise.height = innerHeight * devicePixelRatio;
    const context = noise.getContext('2d'), image = context.createImageData(noise.width, noise.height), pixels = new Uint32Array(image.data.buffer);
    for (let i = 0; i < pixels.length; i++) pixels[i] = Math.random() * 0x1000000 | 0xff000000;
    context.putImageData(image, 0, 0);
  </script>`);
  const { page } = await call('/command', { operation: 'open', url: origin, width: 1280, height: 800 });
  const frame = await Promise.race([watch(page, 'noise page').first, delay(15000, null, { ref: false }).then(() => assert.fail('no frame reached the viewer'))]);
  const size = await session.pages.get(page.page_id).page.evaluate(async (data) => {
    const image = await createImageBitmap(new Blob([Uint8Array.from(atob(data), (char) => char.charCodeAt(0))], { type: 'image/jpeg' }));
    return [image.width, image.height];
  }, frame.bytes.toString('base64'));
  assert.deepEqual([frame.metadata.width, frame.metadata.height, ...size], [1280, 800, 1280, 800]);
});

test('a large page streams at most 2560x1600 image pixels and its large frames at most 10 a second', { timeout: 120000 }, async (t) => {
  const { session, call, watch, origin } = await liveCompanion(t, `<!doctype html><title>Moving noise</title><style>body{margin:0}canvas{display:block;width:40vw;height:40vh}</style><canvas id="noise"></canvas><script>
    noise.width = innerWidth * 0.4 * devicePixelRatio;
    noise.height = innerHeight * 0.4 * devicePixelRatio;
    const context = noise.getContext('2d'), image = context.createImageData(noise.width, noise.height), pixels = new Uint32Array(image.data.buffer);
    for (let i = 0; i < pixels.length; i++) pixels[i] = Math.random() * 0x1000000 | 0xff000000;
    context.putImageData(image, 0, 0);
    let tick = 0;
    (function move() { noise.style.transform = 'translateX(' + tick++ % 400 + 'px)'; requestAnimationFrame(move); })();
  </script>`);
  const { page } = await call('/command', { operation: 'open', url: origin, width: 1600, height: 1000 });
  const viewer = watch(page, 'large page');
  const first = await viewer.first;
  const size = await session.pages.get(page.page_id).page.evaluate(async (data) => {
    const image = await createImageBitmap(new Blob([Uint8Array.from(atob(data), (char) => char.charCodeAt(0))], { type: 'image/jpeg' }));
    return [image.width, image.height];
  }, first.bytes.toString('base64'));
  assert.deepEqual([first.metadata.width, first.metadata.height, ...size], [1600, 1000, 2560, 1600]);
  const [frames, started] = [viewer.received(), Date.now()];
  await delay(3000);
  const seconds = (Date.now() - started) / 1000;
  assert.ok(viewer.received() - frames >= 3, `viewer got ${viewer.received() - frames} frames`);
  assert.ok(first.bytes.length > limits.viewerBytesPerSecond / 10 && (viewer.received() - frames) / seconds <= 11, `viewer got ${viewer.received() - frames} frames of about ${first.bytes.length} bytes in ${seconds} s`);
  assert.deepEqual([50 * 1024, 200 * 1024, 490 * 1024, limits.frame].map(frameGap), [50, 200 / 3072 * 1000, 100, 100]);
});

test('a scrolling page of large canvases keeps rendering at density 2', { timeout: 120000 }, async (t) => {
  const { session, call, watch, origin } = await liveCompanion(t, `<!doctype html><title>Canvases</title><style>body{margin:0;display:grid;grid-template-columns:1fr 1fr;gap:20px;padding:20px}canvas{width:100%;height:770px}</style><body><script>
    for (let n = 0; n < 4; n++) {
      const canvas = document.body.appendChild(document.createElement('canvas'));
      canvas.width = 1250 * devicePixelRatio;
      canvas.height = 770 * devicePixelRatio;
      const context = canvas.getContext('2d'), image = context.createImageData(canvas.width, canvas.height), pixels = new Uint32Array(image.data.buffer);
      for (let i = 0; i < pixels.length; i++) pixels[i] = Math.random() * 0x1000000 | 0xff000000;
      context.putImageData(image, 0, 0);
    }
    (function scroll() { scrollTo(0, (scrollY + 7) % innerHeight); requestAnimationFrame(scroll); })();
  </script>`);
  const { page } = await call('/command', { operation: 'open', url: origin, width: 1280, height: 800 });
  await watch(page, 'canvas page').first;
  await delay(4000);
  assert.equal(await session.pages.get(page.page_id).page.evaluate(() => document.title), 'Canvases');
});

test('host authority cleanup releases native held input without clearing another session or app state', { timeout: 120000 }, async (t) => {
  const { session, call, origin } = await liveCompanion(t, `<!doctype html><title>Native input</title><style>body{height:500px;touch-action:none}input{width:150px}</style><input id="value"><script>
    window.events=[];
    for(const type of ['keydown','keyup','mousemove','mouseup','touchstart','touchmove','touchend','touchcancel'])
      document.addEventListener(type,e=>events.push({type,key:e.key,ctrl:e.ctrlKey,shift:e.shiftKey,repeat:e.repeat,buttons:e.buttons,touches:e.touches?.length}));
    document.cookie='held-test=present';localStorage.setItem('held-test','present');
  </script>`);
  const { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const native = session.pages.get(page.page_id).page;
  const input = (value) => call('/command', { ...page, ...value });
  await native.locator('#value').focus();
  await input({ operation: 'key', action: 'down', key: 'Control' });
  await input({ operation: 'key', action: 'down', key: 'Shift' });
  await input({ operation: 'key', action: 'down', key: 'ArrowLeft' });
  await input({ operation: 'pointer', action: 'down', button: 'left', x: 250, y: 180 });
  const ignored = await call('/release-input', { session_id: 'not-the-current-session' });
  assert.equal(ignored.released, false);
  await native.locator('#value').focus();
  await input({ operation: 'key', key: 'a' });
  const deniedKey = await native.evaluate(() => events.findLast((event) => event.type === 'keydown'));
  assert.equal(deniedKey.ctrl, true);
  assert.equal(deniedKey.shift, true);
  await input({ operation: 'pointer', action: 'move', x: 260, y: 180 });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'mousemove').buttons), 1);
  await input({ operation: 'touch', action: 'start', touch_id: 1, x: 300, y: 250 });
  await input({ operation: 'touch', action: 'start', touch_id: 2, x: 350, y: 250 });
  await call('/release-input', { session_id: 'not-the-current-session' });
  await input({ operation: 'touch', action: 'move', touch_id: 1, x: 330, y: 250 });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'touchmove').touches), 2);
  await assert.rejects(input({ operation: 'release_input' }), { code: 'invalid_request' });
  const released = await call('/release-input', { session_id: page.session_id });
  assert.equal(released.released, true);
  assert.equal(released.session_id, page.session_id);
  // Chromium hands the page a touchcancel, which nothing can cancel, at its
  // next frame, after the dispatch that sent it returned.
  await native.waitForFunction(() => events.some((event) => event.type === 'touchcancel'), null, { timeout: 5000 });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'touchcancel').touches), 0);
  await native.locator('#value').focus();
  await input({ operation: 'key', key: 'x' });
  assert.equal(await native.locator('#value').inputValue(), 'x');
  const cleanKey = await native.evaluate(() => events.findLast((event) => event.type === 'keydown'));
  assert.deepEqual([cleanKey.ctrl, cleanKey.shift, cleanKey.repeat], [false, false, false]);
  await input({ operation: 'key', key: 'ArrowLeft' });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'keydown').repeat), false);
  await input({ operation: 'pointer', action: 'move', x: 270, y: 190 });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'mousemove').buttons), 0);
  await input({ operation: 'touch', action: 'start', touch_id: 1, x: 300, y: 250 });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'touchstart').touches), 1);
  await input({ operation: 'touch', action: 'end', touch_id: 1, x: 300, y: 250 });
  assert.equal(await native.evaluate(() => events.findLast((event) => event.type === 'touchend').touches), 0);
  assert.deepEqual(await native.evaluate(() => [document.cookie, localStorage.getItem('held-test')]), ['held-test=present', 'present']);
});

test('a navigation stops loading when its caller stops waiting, its time limit passes or its holder\'s input is released', { timeout: 120000 }, async (t) => {
  const { session, call, socketPath, origin } = await liveCompanion(t, async (request, response) => {
    response.setHeader('Content-Type', 'text/html');
    if (request.url.startsWith('/slow')) await delay(3000);
    response.end(`<!doctype html><title>${request.url.startsWith('/slow') ? 'Slow page' : 'Start'}</title>page`);
  });
  const { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const shown = async () => (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id === page.page_id);
  const before = await shown();
  const abandoned = http.request({ socketPath, path: '/command', method: 'POST' });
  abandoned.on('error', () => {});
  abandoned.end(JSON.stringify({ ...page, operation: 'navigate', url: `${origin}/slow?n=1`, timeout_ms: 30000 }));
  await delay(300);
  abandoned.destroy();
  await delay(4000);
  const stopped = await shown();
  assert.deepEqual([stopped.url, stopped.page_revision], [before.url, before.page_revision], 'a navigation whose caller stopped waiting still loaded');

  const released = call('/command', { ...page, page_revision: stopped.page_revision, operation: 'navigate', url: `${origin}/slow?n=2`, timeout_ms: 30000 });
  released.catch(() => {});
  let loading = await shown();
  for (const deadline = Date.now() + 5000; !loading.loading && loading.page_revision === stopped.page_revision && Date.now() < deadline; loading = await shown()) await delay(50);
  const listed = Date.now();
  loading = await shown();
  assert.ok(Date.now() - listed < 1000, 'the page list waited for the navigation to load');
  assert.deepEqual([loading.loading, loading.page_revision], [true, stopped.page_revision], 'a page loading another document read as loaded');
  const started = Date.now();
  await call('/release-input', { session_id: session.sessionID });
  assert.ok(Date.now() - started < 2000, 'releasing input waited for the navigation to load');
  await assert.rejects(released);
  await delay(4000);
  const after = await shown();
  assert.deepEqual([after.url, after.page_revision], [before.url, before.page_revision], 'a navigation whose holder\'s input was released still loaded');

  await assert.rejects(call('/command', { ...page, page_revision: after.page_revision, operation: 'navigate', url: `${origin}/slow?n=3`, timeout_ms: 1000 }));
  await delay(4000);
  const late = await shown();
  assert.deepEqual([late.url, late.page_revision], [before.url, before.page_revision], 'a navigation past its time limit still loaded');

  await assert.rejects(call('/command', { operation: 'open', session_id: page.session_id, url: `${origin}/slow?n=4`, width: 800, height: 600, timeout_ms: 1000 }));
  await delay(4000);
  const opened = (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id !== page.page_id);
  assert.equal(opened.url, 'about:blank', 'a page opened past its time limit still loaded');
});

test('the page revision moves when the main frame loads another document or changes its address', { timeout: 120000 }, async (t) => {
  const { session, call, origin } = await liveCompanion(t, (request, response) => {
    response.setHeader('Content-Type', 'text/html');
    const pages = {
      '/ad': '<meta http-equiv="refresh" content="0.2">ad',
      '/widget': '<title>Widget</title><iframe src="/ad"></iframe>',
      '/replace': '<title>Replace</title><script>setInterval(() => history.replaceState({}, "", location.href), 200)</script>',
      '/push': '<title>Push</title><script>window.push = () => history.pushState({}, "", "/push?step=2")</script>',
      '/router': '<title>Router</title><script>let n = 0; setInterval(() => history.pushState({}, "", "/router?n=" + (++n)), 500)</script>',
      '/long': '<title>Long</title>long',
      '/button': '<title>Button</title><button onclick="window.clicks++">Go</button><script>window.clicks = 0</script>',
    };
    response.end(`<!doctype html>${pages[request.url.split('?')[0]] ?? '<title>Other</title>other'}`);
  });
  let { page } = await call('/command', { operation: 'open', url: `${origin}/widget`, width: 800, height: 600 });
  const shown = async () => (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id === page.page_id);
  // The address event can follow the script that pushed it.
  const nextRevision = async (revision) => {
    let now = await shown();
    for (let i = 0; i < 20 && now.page_revision === revision; i++) { await delay(50); now = await shown(); }
    return now;
  };
  const go = async (url) => {
    ({ page } = await call('/command', { ...page, page_revision: (await shown()).page_revision, operation: 'navigate', url }));
    await delay(500);
    return shown();
  };
  const still = async (path) => {
    const before = await go(origin + path);
    await delay(2000);
    const after = await shown();
    assert.equal(after.page_revision, before.page_revision, `${path} moved the revision without loading another document or changing its address`);
    return after;
  };
  await still('/widget');
  await still('/replace');
  const pinned = await still('/push');
  const native = session.pages.get(page.page_id).page;
  await native.evaluate(() => window.push());
  const pushed = await nextRevision(pinned.page_revision);
  assert.deepEqual([pushed.url, pushed.page_revision], [`${origin}/push?step=2`, pinned.page_revision + 1], 'a pushed address kept the revision');
  const stale = { ...page, page_revision: pinned.page_revision };
  await assert.rejects(call('/command', { ...stale, operation: 'viewport', width: 640, height: 480 }), { code: 'stale_target' });
  await assert.rejects(call('/command', { ...stale, operation: 'close' }), { code: 'stale_target' });
  await assert.rejects(call('/command', { operation: 'reset_page', session_id: page.session_id, page_id: page.page_id, page_revision: pinned.page_revision, host: new URL(origin).host }), { code: 'stale_target' });
  assert.deepEqual([native.isClosed(), native.url()], [false, `${origin}/push?step=2`], 'a command made on the old address acted');

  const state = session.pages.get(page.page_id);
  const recorded = state.revisionURL;
  state.revisionURL = `${origin}/push?step=1`;
  await assert.rejects(call('/command', { ...page, page_revision: pushed.page_revision, operation: 'viewport', width: 640, height: 480 }), { code: 'stale_target' });
  state.revisionURL = recorded;

  const routed = await go(`${origin}/router`);
  let routing = await shown();
  for (const deadline = Date.now() + 20000; routing.page_revision < routed.page_revision + 3 && Date.now() < deadline; routing = await shown()) await delay(100);
  assert.ok(routing.page_revision >= routed.page_revision + 3, 'a page pushing new addresses kept its revision');

  const long = await go(`${origin}/long?x=${'a'.repeat(2900)}#summary`);
  await native.evaluate(() => { location.hash = 'editor'; });
  const moved = await nextRevision(long.page_revision);
  assert.deepEqual([moved.url, moved.page_revision], [long.url, long.page_revision + 1], 'an address change past the reported cut kept the revision');

  const other = await go(`${origin}/other`);
  assert.equal(other.page_revision, moved.page_revision + 1, 'loading another document kept the revision');

  // The address can change while a step is checked; the step then acts on nothing.
  let button = await go(`${origin}/button`);
  const go2 = (await session.execute({ ...page, page_revision: button.page_revision, operation: 'snapshot' })).snapshot.nodes.find((node) => node.role === 'button');
  const handle = state.nodes.get(go2.node_id);
  const evaluate = handle.evaluate.bind(handle);
  handle.evaluate = async (...args) => { await native.evaluate(() => history.pushState({}, '', '/button?checked')); return evaluate(...args); };
  await assert.rejects(call('/command', { ...page, page_revision: button.page_revision, operation: 'click', node_id: go2.node_id }), { code: 'stale_target' });
  button = await go(`${origin}/button`);
  const move = native.mouse.move.bind(native.mouse);
  native.mouse.move = async (...args) => { await native.evaluate(() => history.pushState({}, '', '/button?moved')); return move(...args); };
  await assert.rejects(call('/command', { ...page, page_revision: button.page_revision, operation: 'pointer', action: 'click', x: 20, y: 15, viewport_id: page.viewport_id }), { code: 'stale_target' });
  button = await go(`${origin}/button`);
  native.mouse.move = async (...args) => { await native.evaluate(() => history.pushState({}, '', '/button?hovered')); return move(...args); };
  await assert.rejects(call('/command', { ...page, page_revision: button.page_revision, operation: 'scroll', x: 20, y: 15, delta_x: 0, delta_y: 100, viewport_id: page.viewport_id }), { code: 'stale_target' });
  native.mouse.move = move;
  assert.equal(await native.evaluate(() => window.clicks), 0, 'a step clicked after the address changed');

  button = await go(`${origin}/button`);
  while (state.titleRead) await delay(20);
  const title = native.title.bind(native);
  native.title = async () => { await native.evaluate(() => history.pushState({}, '', '/edit')); return title(); };
  const waited = call('/command', { ...page, page_revision: button.page_revision, operation: 'wait', condition: 'url', text: '/button' });
  await assert.rejects(waited, { code: 'stale_target' }, 'a wait matched on an address that moved before it answered');
  native.title = title;
});

test('a page takes no command and reads as loading until its address is followed', { timeout: 120000 }, async (t) => {
  const { session, call, origin } = await liveCompanion(t, (request, response) => {
    response.setHeader('Content-Type', 'text/html');
    response.end('<!doctype html><title>Page</title><script>window.pop = (path) => window.open(path)</script>page');
  });
  const { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const native = session.pages.get(page.page_id).page;
  const cdp = session.cdp.bind(session);
  let follow;
  session.cdp = (state) => state.page === native ? cdp(state) : (state.cdp ||= new Promise((resolve, reject) => { follow = { resolve: () => resolve(cdp({ ...state, cdp: null })), reject }; }));
  await native.evaluate(() => window.pop('/popup'));
  let popup;
  for (let i = 0; i < 50 && !popup; i++) {
    await delay(100);
    popup = (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id !== page.page_id);
  }
  assert.ok(popup, 'the popup was not listed');
  await delay(1000);
  popup = (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id === popup.page_id);
  assert.equal(popup.loading, true, 'a page whose address is not yet followed read as loaded');
  const state = session.pages.get(popup.page_id);
  await state.page.evaluate(() => history.pushState({}, '', '/popup?moved'));
  await assert.rejects(call('/command', { ...popup, operation: 'close' }), { code: 'stale_target' });
  follow.resolve();
  await state.tracking;
  await assert.rejects(call('/command', { ...popup, operation: 'close' }), { code: 'stale_target' });
  assert.equal(state.page.isClosed(), false, 'a close read before the page was followed closed it');

  await native.evaluate(() => window.pop('/failed'));
  let failed;
  for (let i = 0; i < 50 && !failed; i++) {
    await delay(100);
    failed = (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id !== page.page_id && entry.page_id !== popup.page_id);
  }
  follow.reject(new Error('setup failed'));
  await session.pages.get(failed.page_id).tracking;
  failed = (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id === failed.page_id);
  assert.equal(failed.loading, true, 'a page that cannot be followed read as loaded');
  await assert.rejects(call('/command', { ...failed, operation: 'close' }), { code: 'unavailable', message: 'The browser cannot follow this page\'s address; reset the browser' });
});

test('a page reads as loading until its new document commits and its title is read', { timeout: 120000 }, async (t) => {
  const { session, call, origin } = await liveCompanion(t, async (request, response) => {
    response.setHeader('Content-Type', 'text/html');
    if (request.url.startsWith('/slow')) await delay(1500);
    response.end(`<!doctype html><title>${request.url.startsWith('/slow') ? 'Slow page' : 'Start'}</title>page`);
  });
  const { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const shown = async () => (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id === page.page_id);
  let start = await shown();
  for (let i = 0; i < 50 && start.loading; i++) { await delay(100); start = await shown(); }
  assert.deepEqual([start.loading, start.title], [false, 'Start']);
  await session.pages.get(page.page_id).page.evaluate(() => { location.href = '/slow'; });
  let committing = await shown();
  for (const deadline = Date.now() + 5000; !committing.loading && committing.page_revision === start.page_revision && Date.now() < deadline; committing = await shown()) await delay(50);
  assert.deepEqual([committing.loading, committing.page_revision], [true, start.page_revision], 'a page whose next document has not committed reads as loaded');
  await delay(1500);
  let loaded = await shown();
  for (let i = 0; i < 50 && loaded.loading; i++) { await delay(100); loaded = await shown(); }
  assert.deepEqual([loaded.loading, loaded.title], [false, 'Slow page'], 'a loaded page reads as loading or without its title');
});

test('the page list read beside a close or a reset shows each page whole, from one browser session', { timeout: 120000 }, async (t) => {
  const { call, origin } = await liveCompanion(t, (request, response) => {
    response.setHeader('Content-Type', 'text/html');
    response.end('<!doctype html><title>Page</title>page');
  });
  const { page: kept } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const whole = (list) => {
    for (const entry of list.pages) {
      assert.equal(entry.session_id, list.session_id, 'a listed page came from another browser session');
      assert.ok(entry.page_id && Number.isSafeInteger(entry.page_revision) && typeof entry.url === 'string', 'a listed page was not whole');
    }
    return list;
  };
  const beside = async (command) => {
    const lists = [];
    let done = false;
    const ended = command().finally(() => { done = true; });
    while (!done) lists.push(whole(await call('/command', { operation: 'pages' })));
    await ended;
    return lists;
  };
  for (let i = 0; i < 5; i++) {
    const { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
    const lists = await beside(() => call('/command', { ...page, operation: 'close' }));
    assert.ok(lists.length > 0);
    assert.ok(lists.every((list) => list.pages.some((entry) => entry.page_id === kept.page_id)), 'a close of another page hid the kept page');
    assert.ok(!whole(await call('/command', { operation: 'pages' })).pages.some((entry) => entry.page_id === page.page_id), 'a closed page was still listed');
  }
  const lists = await beside(() => call('/command', { operation: 'reset', session_id: kept.session_id }));
  const after = whole(await call('/command', { operation: 'pages' }));
  assert.notEqual(after.session_id, kept.session_id, 'the reset kept the browser session');
  for (const list of lists) {
    if (list.session_id === kept.session_id) assert.ok(list.pages.some((entry) => entry.page_id === kept.page_id), 'a list of the old session missed its page');
    else assert.equal(list.session_id, after.session_id, 'a list read during the reset named a third session');
  }
});

test('inspect describes the element under a point without touching the page or returning form values', { timeout: 120000 }, async (t) => {
  const { session, origin, call } = await liveCompanion(t, `<!doctype html><title>Inspect fixture</title>
    <style>body{margin:0;font:14px sans-serif}button,ul,form,iframe,#host,#many{position:absolute;margin:0;padding:0}li{height:20px;list-style:none}</style>
    <button id="save" class="btn primary css-1x2y3z" aria-label="Save changes" style="left:40px;top:30px;width:120px;height:36px;color:rgb(255,255,255);background-color:rgb(37,99,235);border:0" onclick="window.clicks=(window.clicks||0)+1">Save</button>
    <ul style="left:40px;top:100px;width:200px"><li>One</li><li>Two</li><li>Three</li></ul>
    <form id="login" data-api-key="key-abc123" style="left:40px;top:200px;width:300px;height:120px">
      <input type="hidden" name="csrf_token" value="csrf-abc123">
      <input id="pass" type="password" value="hunter2-attribute" style="position:absolute;left:10px;top:10px;width:150px;height:20px">
      <textarea id="notes" style="position:absolute;left:10px;top:50px;width:150px;height:40px">typed-secret-note</textarea>
    </form>
    <iframe style="left:400px;top:50px;width:200px;height:100px;border:4px solid black" srcdoc='<body style="margin:0"><a href="/docs?access_token=tok123" style="position:absolute;left:10px;top:20px;width:80px;height:20px">Docs</a>'></iframe>
    <div id="host" style="left:400px;top:300px;width:100px;height:40px"></div>
    <div id="many" style="left:400px;top:400px;width:100px;height:40px;padding-left:20px;overflow:hidden"></div>
    <div id="wrap" style="position:absolute;left:400px;top:500px;width:200px;height:60px"><iframe srcdoc='<input type="password" value="private-value">' style="width:50px;height:20px"></iframe></div>
    <iframe id="scaled" style="left:400px;top:150px;width:100px;height:50px;border:0;transform:scale(2);transform-origin:0 0" srcdoc='<body style="margin:0"><a href="/x" style="position:absolute;left:10px;top:10px;width:40px;height:20px">Zoomed</a>'></iframe>
    <iframe id="turned" style="left:40px;top:360px;width:100px;height:50px;border:0;rotate:180deg" srcdoc='<body style="margin:0"><a href="/x" style="position:absolute;left:10px;top:10px;width:40px;height:20px">Turned</a>'></iframe>
    <div style="position:absolute;left:40px;top:440px;width:100px;height:50px;transform:scaleX(-1)"><iframe id="mirrored" style="width:100px;height:50px;border:0" srcdoc='<body style="margin:0"><a href="/x" style="position:absolute;left:10px;top:10px;width:40px;height:20px">Mirrored</a>'></iframe></div>
    <script>
      document.getElementById('host').attachShadow({ mode: 'open' }).innerHTML = '<button class="inner" style="width:100px;height:40px;border:0">Shadow</button>';
      document.getElementById('many').innerHTML = '<p>row with some text</p>'.repeat(5000);
      function App() {} function Toolbar() {} function SaveButton() {}
      document.getElementById('save')['__reactFiber$fixture'] = { type: 'button', _debugSource: { fileName: 'webpack-internal:///./src/components/SaveButton.tsx', lineNumber: 12, columnNumber: 5 }, return: { type: SaveButton, return: { type: Toolbar, return: { type: App, return: null } } } };
      window.seen = [];
      for (const type of ['mousemove', 'mouseover', 'pointerdown', 'click', 'focusin', 'scroll']) document.addEventListener(type, () => window.seen.push(type), true);
    </script>`);
  let { page } = await call('/command', { operation: 'open', url: origin, width: 800, height: 600 });
  const native = session.pages.get(page.page_id).page;
  await native.waitForLoadState('load');
  page = (await call('/command', { operation: 'pages' })).pages.find((entry) => entry.page_id === page.page_id);
  await native.locator('#pass').evaluate((input) => { input.value = 'hunter2-typed'; });
  const before = await native.evaluate(() => document.documentElement.outerHTML);
  const inspect = async (x, y) => (await call('/command', { ...page, operation: 'inspect', x, y })).element;

  const save = await inspect(45, 34);
  assert.deepEqual([save.tag, save.role, save.name, save.text, save.selector], ['button', 'button', 'Save changes', 'Save', 'button#save']);
  assert.deepEqual(save.bounds, { x: 40, y: 30, width: 120, height: 36 });
  assert.deepEqual(save.attributes, { id: 'save', class: 'btn primary css-1x2y3z', 'aria-label': 'Save changes' });
  assert.match(save.html, /^<button id="save" class="btn primary css-1x2y3z" aria-label="Save changes" style="[^"]+">Save<\/button>$/);
  assert.equal(save.styles['background-color'], 'rgb(37, 99, 235)');
  assert.equal(save.styles.width, '120px');
  assert.deepEqual([save.component, save.source, save.frame_url], ['App > Toolbar > SaveButton', 'src/components/SaveButton.tsx:12:5', '']);

  const second = await inspect(50, 130);
  assert.equal(second.text, 'Two');
  assert.deepEqual(await native.evaluate((selector) => [...document.querySelectorAll(selector)].map((element) => element.textContent), second.selector), ['Two'], 'the selector names that element alone');

  const form = await inspect(300, 310);
  const password = await inspect(60, 220);
  const notes = await inspect(60, 270);
  assert.deepEqual([form.tag, password.attributes.type, notes.tag], ['form', 'password', 'textarea']);
  assert.match(form.html, /^<form id="login" data-api-key="\[redacted\]" style="[^"]+"><input type="hidden" name="csrf_token"><input id="pass" type="password" style=/);
  for (const secret of ['key-abc123', 'csrf-abc123', 'hunter2', 'typed-secret-note']) assert.ok(!JSON.stringify([form, password, notes]).includes(secret), `${secret} left the page`);

  const wrap = await inspect(590, 550);
  assert.match(wrap.html, /^<div id="wrap" style="[^"]+"><iframe style="[^"]+"><\/iframe><\/div>$/);
  assert.ok(!JSON.stringify(wrap).includes('private-value'), 'a document embedded in srcdoc stays on the page');

  const scaled = await inspect(430, 180);
  assert.deepEqual([scaled.tag, scaled.bounds], ['iframe', { x: 400, y: 150, width: 200, height: 100 }], 'a scaled frame is described, not entered');
  for (const [id, x, y, top] of [['turned', 100, 390, 360], ['mirrored', 110, 460, 440]]) {
    const frame = await inspect(x, y);
    assert.deepEqual([frame.attributes.id, frame.bounds], [id, { x: 40, y: top, width: 100, height: 50 }], `a ${id} frame keeps its size and is still described, not entered`);
  }

  const framed = await inspect(419, 79);
  assert.deepEqual([framed.tag, framed.role, framed.text, framed.frame_url, framed.attributes.href], ['a', 'link', 'Docs', 'about:srcdoc', '[redacted]']);
  assert.deepEqual(framed.bounds, { x: 414, y: 74, width: 80, height: 20 }, 'bounds are in the page viewport, not the frame');
  assert.deepEqual((await inspect(450, 320)).selector, 'button.inner', 'an open shadow root is entered');

  const many = await inspect(405, 420);
  assert.equal(many.selector, 'div#many');
  assert.ok(many.html.length <= 2001 && many.html.endsWith('…') && many.text.length <= 301, 'a large element is described within the budget');

  assert.deepEqual(await native.evaluate(() => [window.seen, document.activeElement.localName, document.documentElement.outerHTML]), [[], 'body', before], 'inspection dispatched nothing and changed nothing');
  await call('/command', { ...page, operation: 'pointer', action: 'move', x: 60, y: 48 });
  await inspect(60, 48);
  await call('/command', { ...page, operation: 'pointer', action: 'down', x: 60, y: 48 });
  await call('/command', { ...page, operation: 'pointer', action: 'up', x: 60, y: 48 });
  assert.equal(await native.evaluate(() => window.seen.filter((type) => type === 'mousemove').length), 1, 'inspection keeps the driver\'s pointer position');

  await assert.rejects(inspect(800, 10), { code: 'invalid_request' });
  await assert.rejects(call('/command', { ...page, operation: 'inspect', viewport_id: 'stale', x: 45, y: 34 }), { code: 'stale_viewport' });
  const old = page;
  ({ page } = await call('/command', { ...page, operation: 'navigate', url: `${origin}/next` }));
  await assert.rejects(call('/command', { ...old, operation: 'inspect', x: 45, y: 34 }), { code: 'stale_target' });
});

async function fakeCompanion(t, options) {
  const dir = await mkdtemp(join(tmpdir(), 'cloudfield-companion-'));
  const socketPath = join(dir, 'browser.sock');
  const session = {
    context: {}, browser: { isConnected: () => true }, processID: 1, sessionID: 'fake',
    initialize: async () => {}, close: async () => {}, releaseInput: async () => ({}),
    execute: (body) => (body.operation === 'hang' ? new Promise(() => {}) : Promise.resolve({ ok: true })),
  };
  const companion = await startServer({ socketPath, creationKey: 'key', launch: () => session, ...options });
  await companion.ready;
  t.after(async () => { await companion.close(); await rm(dir, { recursive: true, force: true }); });
  return (method, path, body, timeout = 3000) => {
    const req = http.request({ socketPath, method, path, signal: AbortSignal.timeout(timeout) });
    const done = new Promise((resolve, reject) => {
      req.once('response', (res) => {
        let text = '';
        res.on('data', (chunk) => { text += chunk; });
        res.on('end', () => resolve({ status: res.statusCode, body: JSON.parse(text) }));
      });
      req.once('error', reject);
    });
    req.end(body && JSON.stringify(body));
    return { req, done };
  };
}

test('pure boundaries: an operation past its deadline wedges the companion as unavailable', async (t) => {
  const wedged = [];
  const send = await fakeCompanion(t, { operationDeadline: 200, onWedged: (message) => wedged.push(message) });
  const hung = send('POST', '/command', { operation: 'hang' }).done;
  await delay(50);
  const queued = Array.from({ length: 3 }, () => send('POST', '/command', { operation: 'noop' }).done);
  for (const reply of await Promise.all([hung, ...queued])) {
    assert.equal(reply.status, 503);
    assert.equal(reply.body.error.code, 'unavailable');
  }
  assert.equal(wedged.length, 1, 'the companion is told to exit once');
  const health = await send('GET', '/health').done;
  assert.deepEqual([health.status, health.body.error.code], [503, 'unavailable']);
  for (const reply of await Promise.all(Array.from({ length: 20 }, () => send('POST', '/command', { operation: 'noop' }).done))) {
    assert.deepEqual([reply.status, reply.body.error.code], [503, 'unavailable'], 'a wedged companion refuses with unavailable, never a full queue');
  }
});

test('pure boundaries: callers that abandon a queued request free its slot', async (t) => {
  const send = await fakeCompanion(t, { operationDeadline: 2000 });
  send('POST', '/command', { operation: 'hang' }).done.catch(() => {});
  await delay(50);
  const abandoned = Array.from({ length: 20 }, () => send('POST', '/command', { operation: 'noop' }));
  for (const { done } of abandoned) done.catch(() => {});
  await delay(100);
  for (const { req } of abandoned) req.destroy();
  await delay(100);
  const next = send('POST', '/command', { operation: 'noop' });
  const reply = await Promise.race([next.done, delay(300)]);
  next.done.catch(() => {});
  next.req.destroy();
  assert.notEqual(reply?.status, 429, `a new request is queued, not refused: ${JSON.stringify(reply?.body)}`);
});
