#!/usr/bin/env node
// Proves the Code page is one fixed viewport (nav, tab strips and composer stay put, only the chat column
// scrolls) in a real Chrome, and that Today and Timeline still scroll as pages. Run: make check-layout-web
// Renders fixtures with `go test -run TestWriteLayoutFixtures`; drives Chrome with the design-taste skill's
// zero-dependency CDP client. Skips (exit 0) when Chrome or that client is missing.
import { existsSync, mkdirSync, statSync, createReadStream } from 'node:fs';
import { createServer } from 'node:http';
import { resolve, join, extname } from 'node:path';
import { homedir } from 'node:os';
import { spawnSync } from 'node:child_process';

const lib = join(homedir(), '.claude/skills/design-taste-frontend/scripts/lib/cdp.mjs');
if (!existsSync(lib)) { console.log('check-layout-web: skipped (no CDP client at ' + lib + ')'); process.exit(0); }
const { Browser, findChrome, sleep } = await import(lib);
if (!findChrome()) { console.log('check-layout-web: skipped (no Chrome)'); process.exit(0); }

const dir = resolve(process.env.CURIA_LAYOUT_DIR || '.scratch/design');
mkdirSync(dir, { recursive: true });
const gen = spawnSync('go', ['test', './cmd/curia/', '-run', 'TestWriteLayoutFixtures', '-count=1'], { env: { ...process.env, CURIA_LAYOUT_DIR: dir }, stdio: 'inherit' });
if (gen.status !== 0) process.exit(1);

const MIME = { '.html': 'text/html', '.css': 'text/css', '.js': 'text/javascript' };
const server = createServer((req, res) => {
  const f = join(dir, new URL(req.url, 'http://x').pathname);
  try { statSync(f); res.writeHead(200, { 'content-type': MIME[extname(f)] || 'text/plain', 'content-security-policy': "default-src 'none'; script-src 'self'; connect-src 'self'; style-src 'self'" }); createReadStream(f).pipe(res); } catch { res.writeHead(404); res.end(); }
});
await new Promise((r) => server.listen(0, '127.0.0.1', r));
const base = `http://127.0.0.1:${server.address().port}/`;

const probe = () => {
  const r = (s) => { const e = document.querySelector(s); if (!e) return null; const b = e.getBoundingClientRect(); return { t: b.top, b: b.bottom, l: b.left, r: b.right, h: b.height }; };
  const chat = document.querySelector('.chat');
  return {
    doc: document.scrollingElement.scrollHeight, inner: innerHeight, docTop: document.scrollingElement.scrollTop,
    overflow: getComputedStyle(document.scrollingElement).overflowY,
    nav: r('.top'), left: r('.strip[aria-label="Conversation tabs"]'), right: r('.strip[aria-label="Terminal tabs"]'), composer: r('#sendform'),
    chat: chat && { sh: chat.scrollHeight, ch: chat.clientHeight, top: chat.scrollTop, rect: r('.chat') },
  };
};
const inView = (b, h) => b && b.t >= -0.5 && b.b <= h + 1 && b.h > 0;
const fails = [];
const check = (ok, msg) => { if (!ok) { fails.push(msg); console.log('FAIL ' + msg); } };

const browser = await Browser.launch();
try {
  // The info drawer, open, sits inside the viewport with its close control, and the document does not scroll.
  // MIT-553: a View-menu command redraws without ?view=, so the next command acts on the view the first one left, not the built-in again.
  const vp = await browser.newPage({ width: 1280, height: 800 });
  await vp.goto(base + 'timeline.html?view=Simple', { settleMs: 400 });
  const vm = await vp.eval(async () => {
    const urls = [];
    window.fetch = (u) => { urls.push(String(u)); return Promise.resolve({ ok: true, text: () => Promise.resolve('') }); };
    const c = document.querySelector('input.vm-on:not(:disabled)');
    c.checked = !c.checked; c.dispatchEvent(new Event('change', { bubbles: true }));
    await new Promise((r) => setTimeout(r, 300));
    return { search: location.search, urls };
  });
  check(vm.search === '' && vm.urls.some((u) => u.startsWith('/p/') && !u.includes('view=')), `View-menu redraw keeps ?view= (${JSON.stringify(vm)})`);
  await vp.close();
  for (const [w, h] of [[1502, 936], [1280, 800]]) {
    const dp = await browser.newPage({ width: w, height: h });
    await dp.goto(base + 'code-info.html', { settleMs: 500 });
    const d = await dp.eval(() => { const r = document.querySelector('.side').getBoundingClientRect(); return { b: r.bottom, w: r.width, x: !!document.querySelector('.side .dh button[data-info]'), doc: document.scrollingElement.scrollHeight, inner: innerHeight }; });
    check(d.w > 0 && d.b <= h + 1 && d.x && d.doc <= d.inner + 1, `${w}x${h} info drawer outside the viewport or without a close control (${JSON.stringify(d)})`);
    await dp.screenshot({ path: join(dir, `drawer-${w}x${h}.png`), format: 'png' });
    await dp.close();
  }
  // An expanded pane says the other is hidden and offers the way back.
  const mp = await browser.newPage({ width: 1502, height: 936 });
  await mp.goto(base + 'code-long.html', { settleMs: 400 });
  await mp.eval(() => document.querySelector('.pane.left button.ico[data-max]').click());
  const x = await mp.eval(() => { const b = document.querySelector('.pane.left .restore'); return { w: b.getBoundingClientRect().width, t: b.textContent, right: getComputedStyle(document.querySelector('.pane.right')).display }; });
  check(x.w > 0 && x.t === 'Show terminals' && x.right === 'none', `expanded conversation shows no way back (${JSON.stringify(x)})`);
  await mp.eval(() => document.querySelector('.pane.left .restore').click());
  check(await mp.eval(() => getComputedStyle(document.querySelector('.pane.right')).display !== 'none'), 'Show terminals does not restore the split');
  await mp.close();
  // MIT-545: opening a terminal tab draws the pane's text into the right pane's screen.
  const tp = await browser.newPage({ width: 1502, height: 936 });
  await tp.goto(base + 'code-long.html', { settleMs: 500 });
  await tp.eval(() => document.querySelector('.views [data-pane]').click());
  await sleep(1500);
  const shown = await tp.eval(() => { const e = document.querySelector('.term .screen'); const r = e.getBoundingClientRect(), l = e.firstChild && document.createRange(); if (l) l.selectNodeContents(e); const t = l ? l.getBoundingClientRect().top : -1; return { text: e.textContent, h: r.height, inView: t >= r.top && t < r.bottom }; });
  check(shown.text.includes('hello from the shell') && shown.h > 0 && shown.inView, `terminal screen shows no pane text (${JSON.stringify(shown)})`);
  await tp.screenshot({ path: join(dir, 'term-shot.png'), format: 'png' });
  await tp.close();
  // MIT-549: with the real terminal on, a terminal tab hosts an xterm element that fills the right pane.
  const xp = await browser.newPage({ width: 1502, height: 936 });
  await xp.goto(base + 'code-pty.html', { settleMs: 500 });
  await xp.eval(() => document.querySelector('.views [data-pane]').click());
  await sleep(800);
  const xs = await xp.eval(() => { const x = document.querySelector('.term .xt'), r = x.getBoundingClientRect(), p = document.querySelector('.pane.right').getBoundingClientRect(); return { has: !!x.querySelector('.xterm-screen'), w: r.width, h: r.height, pw: p.width, rows: x.querySelectorAll('.xterm-rows>div').length, sheets: document.adoptedStyleSheets.length }; });
  check(xs.has && xs.w > xs.pw - 40 && xs.h > 200 && xs.rows > 5 && xs.sheets > 0, `xterm element is missing or the wrong size (${JSON.stringify(xs)})`);
  await xp.close();
  for (const [w, h] of [[1502, 936], [1280, 800], [1100, 800], [900, 800], [700, 800]]) {
    const page = await browser.newPage({ width: w, height: h });
    const tag = `${w}x${h}`;
    await page.goto(base + 'code-long.html', { settleMs: 800 });
    const a = await page.eval(probe);
    await page.screenshot({ path: join(dir, `code-before-${tag}.png`), format: 'png' });
    check(a.doc <= a.inner + 1, `${tag} document scrolls (scrollHeight ${a.doc} > ${a.inner})`);
    for (const k of ['nav', 'left', 'right', 'composer']) check(inView(a[k], h), `${tag} ${k} outside the viewport: ${JSON.stringify(a[k])}`);
    check(a.chat && a.chat.sh > a.chat.ch, `${tag} chat does not scroll (${JSON.stringify(a.chat)})`);
    check(a.chat && a.chat.top + a.chat.ch >= a.chat.sh - 2, `${tag} chat not at the bottom (${JSON.stringify(a.chat)})`);
    const c = a.chat.rect;
    for (let i = 0; i < 8; i++) { await page.send('Input.dispatchMouseEvent', { type: 'mouseWheel', x: Math.round((c.l + c.r) / 2), y: Math.round((c.t + c.b) / 2), deltaX: 0, deltaY: -400 }); await sleep(40); }
    await sleep(200);
    const b = await page.eval(probe);
    await page.screenshot({ path: join(dir, `code-after-${tag}.png`), format: 'png' });
    check(b.chat.top < a.chat.top, `${tag} wheel did not scroll the chat`);
    check(b.doc <= b.inner + 1 && b.docTop === 0, `${tag} document moved after wheel`);
    for (const k of ['nav', 'left', 'right', 'composer']) check(JSON.stringify(b[k]) === JSON.stringify(a[k]), `${tag} ${k} moved after wheel`);
    for (const p of ['today.html', 'timeline.html']) {
      await page.goto(base + p, { settleMs: 300 });
      const o = await page.eval(probe);
      check(o.overflow !== 'hidden' && o.nav && o.nav.t === 0, `${tag} ${p} is not a normal page (overflow ${o.overflow})`);
    }
    // The Live table (an app row among them) fits the window: the page never scrolls sideways.
    await page.goto(base + 'sessions.html', { settleMs: 300 });
    const sw = await page.eval(() => ({ w: document.scrollingElement.scrollWidth, i: innerWidth }));
    check(sw.w <= sw.i + 1, `${tag} sessions.html scrolls sideways (${sw.w} > ${sw.i})`);
    await page.close();
  }
} finally { await browser.close(); server.close(); }
console.log(fails.length ? `check-layout-web: ${fails.length} failure(s)` : 'check-layout-web: ok');
process.exit(fails.length ? 1 : 0);
