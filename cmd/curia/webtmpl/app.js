// Optional: every page works without it (forms, and a refresh in <noscript>).
// It only swaps in HTML the server rendered, into elements marked data-panel.
(function () {
  var timer = null;
  // Header: badges on the nav tabs, the body's needs attributes, and (in the Mac app) a message with the count.
  function needs(n, title, path) {
    document.body.dataset.needs = n;
    document.body.dataset.needsTitle = title;
    document.body.dataset.needsPath = path || '';
    var m = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.curia;
    if (m) m.postMessage(path ? { needs: +n || 0, title: title, path: path } : { needs: +n || 0, title: title });
  }
  function header(el) {
    var h = el.querySelector('[data-needs]');
    if (!h) return;
    document.querySelectorAll('nav [data-badge]').forEach(function (b) {
      var i = el.querySelector('[data-badge-for="' + b.dataset.badge + '"]'), n = i ? i.textContent : '';
      b.textContent = n; b.hidden = !n;
    });
    needs(h.dataset.needs, h.dataset.title, h.dataset.path);
  }
  // The sessions list in the Code rail remembers open/closed per viewer; the panel swap rebuilds it, so reapply.
  function rail() {
    var d = document.querySelector('details.sessions');
    try { if (d && localStorage.getItem('curia.sessions') === 'closed') d.open = false; } catch (e) {}
  }
  document.addEventListener('toggle', function (e) {
    if (!e.target.matches || !e.target.matches('details.sessions')) return;
    try { localStorage.setItem('curia.sessions', e.target.open ? 'open' : 'closed'); } catch (x) {}
  }, true);
  rail();
  // The conversation scrolls inside its column on wide screens (code.css), else the page does.
  function scroller() { var c = document.querySelector('.chat'); return c && c.scrollHeight > c.clientHeight + 1 ? c : document.scrollingElement; }
  function atEnd(s) { return s.scrollTop + s.clientHeight >= s.scrollHeight - 40; }
  function toEnd() { var s = scroller(); s.scrollTop = s.scrollHeight; }
  // vm: after a View-menu command (MIT-552) the redraw keeps the page's ?view= and the menu open, which a poll never does.
  function refetch(name, vm) {
    return Promise.all([].map.call(document.querySelectorAll('[data-panel]'), function (el) {
      var p = el.getAttribute('data-panel');
      var a = document.activeElement;
      if ((name !== '*' && name !== p) || (!vm && el.querySelector('[data-vm][open]')) || (a && el.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName))) return;
      return fetch('/p/' + p + (vm ? location.search : ''), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : null; })
        .then(function (t) {
          if (t === null || el.innerHTML === t) return;
          var down = el.querySelector('.chat') && atEnd(scroller());
          // Ticked sessions and the Run skill form survive the swap (by session id, skill and text).
          var ticks = [].map.call(el.querySelectorAll('input[form="skills-form"]:checked'), function (c) { return c.value; });
          var pick = el.querySelector('form.skill select'), extra = el.querySelector('form.skill [name=extra]');
          var skill = pick && pick.value, text = extra && extra.value;
          var notes = [].map.call(el.querySelectorAll('details.notes[open]'), function (d) { return d.dataset.task; });
          var calls = [].map.call(el.querySelectorAll('details.call[open]'), function (d) { return d.dataset.id; });
          var fin = !!el.querySelector('details.fin[open]'), ended = !!el.querySelector('details.ended[open]'), vmOpen = !!el.querySelector('[data-vm][open]');
          el.innerHTML = t;
          if (vmOpen && el.querySelector('[data-vm]')) el.querySelector('[data-vm]').open = true;
          el.querySelectorAll('details.fin').forEach(function (d) { d.open = fin; });
          el.querySelectorAll('details.ended').forEach(function (d) { d.open = ended; });
          el.querySelectorAll('details.call').forEach(function (d) { if (calls.indexOf(d.dataset.id) >= 0) d.open = true; });
          el.querySelectorAll('details.notes').forEach(function (d) { if (notes.indexOf(d.dataset.task) >= 0) d.open = true; });
          ticks.forEach(function (v) { var c = [].find.call(el.querySelectorAll('input[form="skills-form"]'), function (x) { return x.value === v; }); if (c) c.checked = true; });
          pick = el.querySelector('form.skill select'); extra = el.querySelector('form.skill [name=extra]');
          if (pick && skill) pick.value = skill;
          if (extra && text) extra.value = text;
          header(el);
          keep();
          rail();
          viewApply();
          // The big status pill lives outside the panel so its colors can ease; copy the new state onto it.
          var pill = document.getElementById('pill'), n = el.querySelector('[data-pill]');
          if (pill && n) {
            pill.dataset.state = n.dataset.pill;
            heat(pill, n.dataset.heat, n.dataset.tip);
            pill.querySelector('.lbl').textContent = n.dataset.label;
            pill.querySelector('small').textContent = n.dataset.elapsed;
            var stop = document.querySelector('.bar form.work');
            if (stop) stop.hidden = n.dataset.working !== 'true'; // Stop interrupts the main agent: hidden while only sub-agents work
            // The strip's call-out and the model picker sit outside the panel too: a resume or /model shows without a reload.
            var co = document.querySelector('.strip .callout'), ms = document.querySelector('.bar select[aria-label=Model]');
            if (co && n.dataset.callout) co.textContent = n.dataset.callout;
            if (ms && n.dataset.model && document.activeElement !== ms) ms.value = n.dataset.model;
          }
          if (down) toEnd();
        });
    }));
  }
  // The grid's speed and colour follow --heat; a registered property, so it eases (code.css).
  function heat(p, h, tip) { p.dataset.heat = h; p.title = tip || ''; p.style.setProperty('--heat', h); }
  var big = document.getElementById('pill');
  if (big) heat(big, big.dataset.heat, big.title);
  function poll() {
    if (!timer) timer = setInterval(function () { refetch('*'); }, 10000);
  }
  // Code screen: start at the bottom; Enter sends, Shift+Enter is a new line.
  var box = document.querySelector('.bar textarea');
  if (box) {
    toEnd();
    box.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (box.value.trim()) box.form.requestSubmit(); }
    });
  }
  // Code send: post in the background so a refused message keeps its text and says why beside the box (the page's
  // flash is at the top, out of sight, and a reload would empty the box). Any other result clears the box and shows it.
  if (box && box.form && box.form.action.indexOf('/code/send') > 0) {
    var note = document.querySelector('.sendnote');
    box.form.addEventListener('submit', function (e) {
      e.preventDefault();
      if (!box.value.trim()) return;
      // "Send at…": the same box posts to /code/schedule (the submitter's formaction); nothing is sent now.
      var sub = e.submitter, sched = !!sub && /\/code\/schedule$/.test(sub.formAction);
      // Optimistic bubble at once and an emptied box; a refusal removes the bubble and puts the text back.
      var text = box.value, chat = document.querySelector('.chat'), bub = null, t0 = performance.now();
      if (chat && !sched) {
        bub = document.createElement('div'); bub.className = 'user pending';
        var p = document.createElement('p'); p.textContent = text;
        var d = document.createElement('div'); d.className = 'dim'; d.textContent = 'Sending…';
        var md = document.createElement('div'); md.className = 'md'; md.appendChild(p);
        bub.appendChild(md); bub.appendChild(d); chat.appendChild(bub); toEnd();
      }
      var data = new URLSearchParams(new FormData(box.form, sub));
      if (!sched) box.value = '';
      var fail = function (m) {
        if (bub) bub.remove();
        if (!box.value) box.value = text;
        if (note) { note.textContent = m; note.hidden = false; }
      };
      fetch(sched ? sub.formAction : box.form.action, { method: 'POST', credentials: 'same-origin', headers: { Accept: 'application/json' }, body: data })
        .then(function (r) { return r.ok ? r.json() : { result: 'not sent: Curia refused it (' + r.status + ')' }; })
        .then(function (j) {
          var msg = j.result || '';
          if (/^not (sent|scheduled)/.test(msg)) return fail(msg);
          if (note) note.hidden = true;
          if (sched) { box.value = ''; box.form.replace.value = ''; var dt = document.querySelector('details.when'); if (dt) dt.open = false; }
          if (window.console) console.log('curia: send to reply ' + Math.round(performance.now() - t0) + ' ms');
          refetch('*');
        })
        .catch(function () { fail('not sent: could not reach Curia'); });
    });
  }
  // Edit a scheduled message: its text goes back in the box and the next "Send at…" replaces it.
  document.addEventListener('click', function (e) {
    var b = e.target.closest('[data-edit]');
    if (!b || !box) return;
    box.value = b.dataset.text; box.form.replace.value = b.dataset.edit; box.focus();
    var dt = document.querySelector('details.when'); if (dt) dt.open = true;
  });
  // Code "/" menu: a slash at the start of the box lists the commands, filtered as you type; a click fills the box.
  var menu = document.querySelector('.slash');
  if (menu && box) {
    var show = function () {
      var v = box.value, any = false;
      menu.querySelectorAll('li').forEach(function (li) {
        var ok = /^\/\S*$/.test(v) && li.dataset.cmd.indexOf(v) === 0;
        li.hidden = !ok; any = any || ok;
      });
      menu.hidden = !any;
    };
    box.addEventListener('input', show);
    menu.addEventListener('click', function (e) {
      var li = e.target.closest('li');
      if (li) { box.value = li.dataset.cmd + ' '; menu.hidden = true; box.focus(); }
    });
  }
  // Code split (MIT-532): the conversation is the left pane, terminals the right. A terminal tab refetches its pane about
  // once a second while shown and the page is visible, and stays at the bottom unless the reader scrolled up.
  // termPane is the one interface the right pane talks to (show a terminal, hide it, redraw): D-34's tmux mirror
  // implements it today, a real terminal could replace this object later.
  var code = document.querySelector('.code[data-split]'), term = document.querySelector('.term'), views = document.querySelector('.views');
  if (code && term && views) {
    var screen = term.querySelector('.screen'), tick = null, base = term.dataset.term, none = code.querySelector('.empty'), focus = 'left';
    var id = new URLSearchParams(base.split('?')[1]).get('id') || '', store = 'curia.codeview.' + id, wkey = 'curia.split.' + id, mkey = 'curia.max.' + id;
    var save = function (k, v) { try { if (v) localStorage.setItem(k, v); else localStorage.removeItem(k); } catch (e) {} };
    var load = function (k) { try { return localStorage.getItem(k); } catch (e) { return null; } };
    // The real terminal (MIT-549, D-42): xterm.js in .xt over a WebSocket to a PTY attached to the tab's tmux window.
    // The text mirror above stays the fallback when the setting is off or the socket never opens.
    var xt = { el: term.querySelector('.xt'), t: null, fit: null, ws: null, pane: '', tries: 0, timer: null, opened: false };
    var tnote = term.querySelector('.termnote');
    var say = function (m) { tnote.textContent = m; tnote.hidden = !m; };
    var mode = function (m) { term.dataset.mode = m; };
    // xterm injects <style> elements, which the CSP blocks; their rules are adopted as constructed sheets instead.
    var adopt = function () {
      var css = [].map.call(xt.el.querySelectorAll('style'), function (e) { return e.textContent; });
      if (!document.adoptedStyleSheets || css.join() === xt.css) return;
      xt.css = css.join();
      document.adoptedStyleSheets = (xt.base || (xt.base = document.adoptedStyleSheets.slice())).concat(css.map(function (c) { var sh = new CSSStyleSheet(); sh.replaceSync(c); return sh; }));
    };
    var loadX = function (cb) {
      if (window.Terminal && window.FitAddon) return cb(true);
      var n = 0, failed = false, add = function (src) {
        var e = document.createElement('script'); e.src = src;
        e.onload = function () { if (++n === 2 && !failed) cb(true); };
        e.onerror = function () { if (!failed) { failed = true; cb(false); } };
        document.head.appendChild(e);
      };
      var l = document.createElement('link'); l.rel = 'stylesheet'; l.href = '/static/vendor/xterm.css'; document.head.appendChild(l);
      add('/static/vendor/xterm.js'); add('/static/vendor/addon-fit.js');
    };
    var tok = function (n) { return getComputedStyle(document.documentElement).getPropertyValue(n).trim(); };
    var xtInit = function () {
      xt.t = new window.Terminal({ fontFamily: '"SF Mono", Menlo, monospace', fontSize: 13, scrollback: 5000, cursorBlink: true,
        theme: { background: tok('--surface'), foreground: tok('--text'), cursor: tok('--accent'), selectionBackground: tok('--active') } });
      xt.fit = new window.FitAddon.FitAddon();
      xt.t.loadAddon(xt.fit);
      new MutationObserver(adopt).observe(xt.el, { childList: true, subtree: true, characterData: true });
      xt.t.open(xt.el);
      adopt();
      var send = function (d) { if (xt.ws && xt.ws.readyState === 1) xt.ws.send(d); };
      xt.t.onData(function (d) { send(new TextEncoder().encode(d)); });
      xt.t.onBinary(function (d) { send(Uint8Array.from(d, function (c) { return c.charCodeAt(0); })); });
      xt.t.onResize(function (z) { send(JSON.stringify({ cols: z.cols, rows: z.rows })); });
      xt.t.onSelectionChange(function () { if (xt.t.hasSelection() && navigator.clipboard) navigator.clipboard.writeText(xt.t.getSelection()).catch(function () {}); });
      xt.el.addEventListener('pointerdown', function () { xt.t.focus(); });
      new ResizeObserver(function () { if (xt.el.offsetWidth > 0) xt.fit.fit(); }).observe(xt.el);
    };
    var xtConnect = function () {
      clearTimeout(xt.timer);
      var ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/code/pty?session=' + encodeURIComponent(id) + '&pane=' + encodeURIComponent(xt.pane));
      ws.binaryType = 'arraybuffer';
      xt.ws = ws;
      ws.onopen = function () { xt.opened = true; xt.tries = 0; say(''); xt.fit.fit(); ws.send(JSON.stringify({ cols: xt.t.cols, rows: xt.t.rows })); xt.t.focus(); };
      ws.onmessage = function (e) { xt.t.write(new Uint8Array(e.data)); };
      ws.onclose = function () {
        if (xt.ws !== ws) return;
        if (!xt.opened && ++xt.tries >= 3) { mirrorOn('The terminal could not connect; showing its text view.'); return; }
        say('Reconnecting...');
        xt.timer = setTimeout(xtConnect, Math.min(1000 * Math.pow(2, xt.tries++), 10000));
      };
    };
    var xtStop = function () { clearTimeout(xt.timer); var w = xt.ws; xt.ws = null; if (w) w.close(); };
    var mirrorOn = function (why) {
      xtStop(); mode('mirror'); say(why || '');
      clearInterval(tick); screen.textContent = ''; termPane.draw(); tick = setInterval(termPane.draw, 1000);
    };
    var termPane = {
      draw: function () {
        if (term.hidden || document.hidden || term.dataset.mode !== 'mirror') return;
        fetch(term.dataset.term, { credentials: 'same-origin' }).then(function (r) { return r.ok ? r.text() : null; }).then(function (t) {
          if (t === null || screen.innerHTML === t) return;
          var down = screen.scrollTop + screen.clientHeight >= screen.scrollHeight - 8;
          screen.innerHTML = t;
          if (down) screen.scrollTop = screen.scrollHeight;
        });
      },
      show: function (pane) {
        term.hidden = false; none.hidden = true;
        term.dataset.term = base + '&pane=' + encodeURIComponent(pane);
        term.querySelectorAll('input[name=pane]').forEach(function (i) { i.value = pane; });
        var line = term.querySelector('.line');
        if (line) line.action = '/code/term-send';
        xtStop(); clearInterval(tick); say('');
        if (!term.dataset.pty || xt.broken) return mirrorOn();
        mode('xterm'); xt.pane = pane; xt.tries = 0; xt.opened = false;
        loadX(function (ok) {
          if (!ok) { xt.broken = true; return mirrorOn('The terminal did not load; showing its text view.'); }
          if (!xt.t) xtInit(); else xt.t.reset();
          if (xt.pane === pane && !term.hidden) xtConnect();
        });
      },
      hide: function () { xtStop(); clearInterval(tick); term.hidden = true; none.hidden = false; }
    };
    var tabs = function (side) { return [].slice.call(code.querySelectorAll('.pane.' + side + ' .tab>button')); };
    var pick = function (b) {
      tabs('right').forEach(function (x) { x.setAttribute('aria-pressed', x === b); });
      if (b) { termPane.show(b.dataset.pane); save(store, b.dataset.view); } else { termPane.hide(); save(store); }
    };
    views.addEventListener('click', function (e) { if (e.target.dataset.pane) pick(e.target); });
    var newform = views.querySelector('.newterm');
    if (newform) newform.addEventListener('submit', function () { save(store, 'new'); });
    document.addEventListener('visibilitychange', termPane.draw);
    // Keys, a typed line and + Terminal post in the background: the screen shows the result, a refusal appears under it.
    // Without script the forms post and reload as before.
    code.addEventListener('submit', function (e) {
      var f = e.target, act = f.getAttribute('action') || '';
      if (!/^\/code\/(key|term-send|term-new)$/.test(act)) return;
      e.preventDefault();
      fetch(act, { method: 'POST', credentials: 'same-origin', body: new URLSearchParams(new FormData(f, e.submitter)) })
        .then(function (r) { return r.text(); })
        .then(function (t) {
          var fl = new DOMParser().parseFromString(t, 'text/html').querySelector('.flash'), m = fl ? fl.textContent : '';
          say(/^not /.test(m) ? m : '');
          if (/^not /.test(m)) return;
          if (act === '/code/term-new') { location.reload(); return; }
          var line = f.querySelector('input[name=text]');
          if (line) line.value = '';
          termPane.draw();
        })
        .catch(function () { say('not sent: could not reach Curia'); });
    });
    // Expand: one pane takes the full width (the other is hidden); the same button restores. Remembered per session.
    var expand = function (side) {
      if (side) code.dataset.max = side; else delete code.dataset.max;
      code.querySelectorAll('button[data-max]').forEach(function (b) { b.setAttribute('aria-pressed', b.dataset.max === side); });
      save(mkey, side);
    };
    code.addEventListener('click', function (e) {
      var b = e.target.closest('button[data-max]'), i = e.target.closest('button[data-info]');
      if (b) expand(code.dataset.max === b.dataset.max ? '' : b.dataset.max);
      if (i) { var on = code.toggleAttribute('data-info'); code.querySelectorAll('button[data-info]').forEach(function (x) { x.setAttribute('aria-pressed', on); }); }
    });
    // Divider: drag (or arrow keys) sets the left pane's width in px; remembered per session.
    var div = code.querySelector('.divider'), setW = function (w) {
      w = Math.max(240, Math.min(w, code.clientWidth - 240));
      code.style.setProperty('--left', w + 'px'); save(wkey, String(w));
    };
    div.addEventListener('pointerdown', function (e) {
      div.setPointerCapture(e.pointerId);
      var move = function (m) { setW(m.clientX - code.getBoundingClientRect().left); };
      div.addEventListener('pointermove', move);
      div.addEventListener('pointerup', function () { div.removeEventListener('pointermove', move); }, { once: true });
    });
    div.addEventListener('keydown', function (e) {
      var d = e.key === 'ArrowLeft' ? -24 : e.key === 'ArrowRight' ? 24 : 0;
      if (d) { e.preventDefault(); setW(code.querySelector('.pane.left').offsetWidth + d); }
    });
    var track = function (e) { var p = e.target.closest('[data-pane-side]'); if (p) focus = p.dataset.paneSide; };
    code.addEventListener('focusin', track);
    code.addEventListener('pointerdown', track);
    // Ctrl+Tab and Ctrl+Shift+Tab cycle the focused pane's tabs, Ctrl+1..9 jump to one; ignored while typing. (Ctrl, not Cmd: the Mac app keeps Cmd+number.)
    // The left pane has one tab for now; only the right pane's terminals switch.
    document.addEventListener('keydown', function (e) {
      var t = e.target, bs = tabs(focus);
      if (!e.ctrlKey || e.metaKey || e.altKey || !bs.length || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) || t.isContentEditable) return;
      var cur = bs.findIndex(function (b) { return b.getAttribute('aria-pressed') === 'true'; }), n = bs.length, to = -1;
      if (e.key === 'Tab') to = (cur + (e.shiftKey ? n - 1 : 1)) % n;
      else if (/^[1-9]$/.test(e.key) && !e.shiftKey && +e.key <= n) to = +e.key - 1;
      if (to < 0) return;
      e.preventDefault();
      if (focus === 'right') pick(bs[to]);
    });
    var w = parseInt(load(wkey), 10);
    if (w > 0) setW(w);
    var m = load(mkey);
    if (m) expand(m);
    var saved = load(store), rt = tabs('right'), want = saved === 'new' ? rt[rt.length - 1] : rt.find(function (b) { return b.dataset.view === saved; });
    if (want) pick(want);
  }
  // Code pickers: choosing an option sends it.
  document.querySelectorAll('select[data-submit]').forEach(function (sel) {
    sel.addEventListener('change', function () { if (sel.value) sel.form.requestSubmit(); });
  });
  // A row with a rowlink opens on a click anywhere in it, except on its own controls. Not a CSS overlay:
  // WebKit (Curia.app) does not position an overlay against a <tr>, so every overlay covered the whole table (MIT-474).
  document.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    if (e.target.closest('a, button, input, select, textarea, summary, details, form, label')) return;
    var tr = e.target.closest('tr'), a = tr && tr.querySelector('a.rowlink');
    if (a && !(window.getSelection && String(window.getSelection()))) a.click();
  });
  // Keyboard: j/k move a selection over table rows, Enter follows the row's first link, 1-9 follow the nav,
  // Esc clears the selection (or goes back), ? toggles the key list. Fields and modified keys are never taken.
  var picked = null, keys = document.getElementById('keys');
  function rows() {
    return Array.prototype.filter.call(document.querySelectorAll('table tr'), function (r) { return r.querySelector('td') && !r.closest('table.subs'); });
  }
  function select(r) {
    document.querySelectorAll('tr.kbd').forEach(function (x) { x.classList.remove('kbd'); });
    picked = null;
    if (!r) return;
    r.classList.add('kbd'); picked = r.id || null;
    r.scrollIntoView({ block: 'nearest' });
  }
  function keep() {
    var r = picked && document.getElementById(picked);
    if (r) r.classList.add('kbd');
  }
  function toggleKeys() { if (keys) keys.hidden = !keys.hidden; }
  var hint = document.getElementById('keyhint');
  if (hint) hint.addEventListener('click', toggleKeys);
  document.addEventListener('keydown', function (e) {
    var t = e.target;
    if (e.ctrlKey || e.metaKey || e.altKey || (/^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName) && t.type !== 'radio') || t.isContentEditable) return;
    var radios = document.querySelectorAll('.ans-form input[name=key]');
    if (radios.length && /^[1-4]$/.test(e.key)) { // decision page: 1-4 pick an option, not the nav
      var r = radios[+e.key - 1];
      if (r) { r.checked = true; r.focus(); r.dispatchEvent(new Event('change', { bubbles: true })); e.preventDefault(); }
      return;
    }
    var cur = document.querySelector('tr.kbd'), list = rows(), i = list.indexOf(cur);
    if (e.key === 'j' || e.key === 'k') {
      if (!list.length) return;
      var n = e.key === 'j' ? (i < 0 ? 0 : i + 1) : (i < 0 ? list.length - 1 : i - 1);
      select(list[Math.max(0, Math.min(n, list.length - 1))]);
    } else if (e.key === 'Enter') {
      var a = cur && cur.querySelector('a');
      if (!a || /^(BUTTON|A|SUMMARY)$/.test(t.tagName)) return;
      a.click();
    } else if (e.key === 'Escape') {
      if (keys && !keys.hidden) toggleKeys(); else if (cur) select(null); else history.back();
    } else if (e.key === '?') toggleKeys();
    else if (/^[1-9]$/.test(e.key)) { var l = document.querySelectorAll('nav a')[+e.key - 1]; if (l) l.click(); }
    else if (e.key === 's') { var q = document.querySelector('a.speak'); if (q) q.click(); else return; }
    else return;
    e.preventDefault();
  });
  // Decision answer form: the button says "Confirm the assumption" while the recommended option is picked.
  var af = document.querySelector('.ans-form'), go = af && af.querySelector('button.primary');
  if (go && go.dataset.assume) af.addEventListener('change', function () {
    var r = af.querySelector('input[name=key]:checked');
    go.textContent = r && r.value === go.dataset.rec ? go.dataset.assume : 'Answer';
  });
  // View menu (MIT-550): the view lives on the server (views.toml) and the page is drawn from it. The script only sets the
  // colors a page names in data-colors, as rules through the CSSOM (the CSP allows that, not a style attribute), and
  // hides the event kinds switched off (MIT-544, remembered here).
  var evHidden = [], viewDone = {};
  try { evHidden = (localStorage.getItem('curia.events') || '').split(' ').filter(Boolean); } catch (e) { evHidden = []; }
  function evApply() {
    document.querySelectorAll('.split').forEach(function (el) { el.dataset.hide = evHidden.join(' '); });
    document.querySelectorAll('input[data-ev]').forEach(function (c) { c.checked = evHidden.indexOf(c.dataset.ev) < 0; });
  }
  function viewApply() {
    var sheet = [].find.call(document.styleSheets, function (x) { return /web\.css/.test(x.href || ''); });
    document.querySelectorAll('[data-colors]').forEach(function (el) {
      var cs;
      try { cs = JSON.parse(el.dataset.colors); } catch (e) { return; }
      Object.keys(cs).forEach(function (k) {
        if (!sheet || viewDone[k] === cs[k] || !/^[a-z][a-z0-9-]*$/.test(k) || !/^#[0-9a-f]{6}$/.test(cs[k])) return;
        viewDone[k] = cs[k];
        sheet.insertRule(':root .k-' + k + '{--k:' + cs[k] + '}', sheet.cssRules.length);
      });
    });
  }
  // Every command leaves the view it ran on as the current one (a built-in is copied first, a deleted one falls back), so the
  // redraw drops ?view=: keeping it showed the old view, and the next command copied the built-in again (MIT-553).
  function vmRedraw() {
    var u = new URL(location.href);
    u.searchParams.delete('view');
    history.replaceState(null, '', u);
    return refetch('*', true);
  }
  // A View-menu command applies at once (MIT-552): post it in the background, then redraw the panels with the menu still open.
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f.closest || !f.closest('[data-vm]') || f.getAttribute('action') !== '/timeline/view') return;
    e.preventDefault();
    var body = new URLSearchParams(new FormData(f, e.submitter)), name = f.querySelector('input[name=name]');
    // Save as view: clear and leave the field now, else its focus holds the redraw back (MIT-571).
    if (e.submitter && e.submitter.value === 'saveas' && name) { name.value = ''; name.blur(); }
    fetch(f.action, { method: 'POST', credentials: 'same-origin', body: body })
      .then(vmRedraw)
      .then(function () {
        if (!e.submitter || e.submitter.value !== 'saveas') return;
        var cur = document.querySelector('.vm-views [aria-current]');
        if (cur) cur.scrollIntoView({ block: 'nearest' });
      });
  });
  // A row's checkbox switches its state or group off or on (MIT-552), the same hide command as its Edit list.
  document.addEventListener('change', function (e) {
    var c = e.target.closest && e.target.closest('input.vm-on');
    if (!c) return;
    var body = new FormData(c.form);
    body.set('op', 'hide');
    fetch(c.form.action, { method: 'POST', credentials: 'same-origin', body: new URLSearchParams(body) })
      .then(vmRedraw);
  });
  document.addEventListener('click', function (e) {
    var menu = e.target.closest && e.target.closest('[data-vm]');
    document.querySelectorAll('[data-vm][open]').forEach(function (m) { if (m !== menu) m.open = false; });
    if (e.target.closest && e.target.closest('.vm-reopen')) document.querySelector('[data-vm]').open = true;
  });
  document.addEventListener('change', function (e) {
    var ev = e.target.closest && e.target.closest('input[data-ev]');
    if (!ev) return;
    evHidden = [].filter.call(document.querySelectorAll('input[data-ev]'), function (c) { return !c.checked; }).map(function (c) { return c.dataset.ev; });
    try { localStorage.setItem('curia.events', evHidden.join(' ')); } catch (x) {}
    evApply();
  });
  // Esc closes the open color palette or edit list (back to its summary), then the menu (back to its trigger); the arrows move through the menu's controls.
  document.addEventListener('keydown', function (e) {
    var menu = e.target.closest && e.target.closest('[data-vm]');
    if (!menu) return;
    if (e.key === 'Escape') {
      e.stopPropagation();
      var col = menu.querySelector('.vm-col[open], .vm-more[open]');
      if (col) { col.open = false; col.querySelector('summary').focus(); }
      else if (menu.open) { menu.open = false; menu.querySelector('summary').focus(); }
      return;
    }
    var step = { ArrowDown: 1, ArrowUp: -1 }[e.key];
    if (!step || !menu.open || /^(INPUT|SELECT)$/.test(e.target.tagName)) return;
    var items = [].filter.call(menu.querySelectorAll('summary, a[href], button, input, select'), function (x) { return x.offsetParent !== null; });
    var i = items.indexOf(e.target);
    if (i < 0) return;
    e.preventDefault();
    items[(i + step + items.length) % items.length].focus();
  }, true);
  viewApply(); evApply();
  needs(document.body.dataset.needs, document.body.dataset.needsTitle, document.body.dataset.needsPath);
  if (!document.querySelector('[data-panel]')) return;
  if (!window.EventSource) { poll(); return; }
  var es = new EventSource('/events');
  es.addEventListener('panel', function (e) { refetch(e.data); });
  es.onerror = function () { es.close(); poll(); };
})();
