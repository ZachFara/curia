// Renders five real composer pills (the real web.css and code.css) at heat 0, .25, .5, .76 and 1,
// records about 4 s with headless Chrome and builds a GIF with ffmpeg.
//   node docs/demos/heat/heat.mjs <out.gif>     (run from the repository root)
// Needs Node 22+, Chrome and /opt/homebrew/bin/ffmpeg. The page lands in .scratch/heat-demo/ (not committed).
import { copyFileSync, mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { homedir, tmpdir } from 'node:os';
import { join, resolve } from 'node:path';
import { spawnSync } from 'node:child_process';
import { pathToFileURL } from 'node:url';

const { Browser } = await import(pathToFileURL(join(homedir(), '.claude/skills/design-taste-frontend/scripts/lib/cdp.mjs')).href);
const out = resolve(process.argv[2] || 'heat-levels.gif');
const web = resolve('cmd/curia/webtmpl');
const dir = resolve('.scratch/heat-demo');
mkdirSync(dir, { recursive: true });
for (const f of ['web.css', 'code.css']) copyFileSync(join(web, f), join(dir, f));

// The owner's measured 7-day percentiles of the 10-minute spend rate ($/h): rank -> rate by interpolation.
const P = [[0.10, 0.13], [0.25, 0.36], [0.50, 4.84], [0.75, 22.64], [0.90, 40.18], [0.99, 63.10]];
const rate = (heat) => {
  const r = 0.10 + 0.80 * heat;
  for (let i = 1; i < P.length; i++) if (r <= P[i][0]) return P[i - 1][1] + (P[i][1] - P[i - 1][1]) * (r - P[i - 1][0]) / (P[i][0] - P[i - 1][0]);
  return P.at(-1)[1];
};
const levels = [0, 0.25, 0.5, 0.76, 1];
const cell = (h) => `<div class="c"><span class="pill" data-state="working" data-heat="${h}"><span class="dots">${'<i></i>'.repeat(49)}</span><span class="lbl">Thinking</span><small>0:42</small></span><b>heat ${h}</b><span>$${rate(h).toFixed(2)}/h</span></div>`;
writeFileSync(join(dir, 'index.html'), `<!doctype html><meta charset=utf-8><link rel=stylesheet href=web.css><link rel=stylesheet href=code.css>
<style>body{margin:0;background:var(--ground);display:flex;align-items:center;justify-content:center;height:100vh}
.row{display:flex;gap:56px;zoom:2.6}.c{display:flex;flex-direction:column;align-items:center;gap:8px;font-size:12px;color:var(--muted)}.c b{color:var(--text)}</style>
<div class=row>${levels.map(cell).join('')}</div>
<script>document.querySelectorAll('.pill').forEach(function(p){p.style.setProperty('--heat',p.dataset.heat)})</script>`);

const b = await Browser.launch({ width: 2400, height: 420 });
const page = await b.newPage();
await page.setViewport({ width: 2400, height: 420, dsf: 1 });
await page.send('Emulation.setEmulatedMedia', { features: [{ name: 'prefers-color-scheme', value: 'dark' }] });
await page.goto(pathToFileURL(join(dir, 'index.html')).href, { settleMs: 1500 });
const frames = mkdtempSync(join(tmpdir(), 'heat-frames-'));
const t0 = Date.now();
let n = 0;
while (Date.now() - t0 < 4000) await page.screenshot({ path: join(frames, `f${String(n++).padStart(4, '0')}.png`), format: 'png' });
const fps = (n / ((Date.now() - t0) / 1000)).toFixed(2);
const ff = (args) => spawnSync('/opt/homebrew/bin/ffmpeg', ['-y', '-loglevel', 'error', ...args], { stdio: 'inherit' });
const pal = join(frames, 'pal.png');
ff(['-framerate', fps, '-i', join(frames, 'f%04d.png'), '-vf', 'scale=1200:-1:flags=lanczos,palettegen', pal]);
ff(['-framerate', fps, '-i', join(frames, 'f%04d.png'), '-i', pal, '-lavfi', 'scale=1200:-1:flags=lanczos[x];[x][1:v]paletteuse', out]);
console.log(out, n, 'frames at', fps, 'fps');
process.exit(0);
