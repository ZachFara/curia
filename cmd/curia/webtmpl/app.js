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
  // Enter sends a composer's text, Shift+Enter is a new line; an IME composition or an empty box does nothing.
  function enterSends(e) {
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (e.target.value.trim()) e.target.form.requestSubmit(); }
  }
  // The Code composer, once sent, is empty but still focused: a refresh may replace it (and gives it focus back), or
  // a queued message would never appear while the cursor sits in the box.
  function emptyBox(a) { return a.matches('.bar textarea') && !a.value; }
  // vm: after a View-menu command (MIT-552) the redraw keeps the page's ?view= and the menu open, which a poll never does.
  // It also ignores focus: WebKit leaves focus in the View name field when a button is clicked, which held every redraw
  // back, so Delete seemed to do nothing and the stale menu kept copying the built-in view.
  function refetch(name, vm) {
    return Promise.all([].map.call(document.querySelectorAll('[data-panel]'), function (el) {
      var p = el.getAttribute('data-panel');
      var a = document.activeElement;
      if ((name !== '*' && name !== p) || (!vm && el.querySelector('[data-vm][open]')) || (!vm && a && el.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName) && !emptyBox(a))) return;
      var qs = vm ? location.search : ''; // p may carry its own query already
      return fetch('/p/' + p + (qs && p.indexOf('?') >= 0 ? '&' + qs.slice(1) : qs), { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : null; })
        .then(function (t) {
          var cur = document.activeElement;
          if (t === null || el.innerHTML === t || (cur && el.contains(cur) && cur.matches('.bar textarea') && cur.value)) return;
          var down = el.querySelector('.chat') && atEnd(scroller());
          // The swap makes a new .chat (scrollTop 0): keep the reader's place, or, after Load earlier, the same messages.
          var sc = el.querySelector('.chat') && scroller(), top = sc && sc.scrollTop, gap = sc && sc.scrollHeight - sc.scrollTop, older = loadingEarlier;
          loadingEarlier = false;
          // Ticked sessions and the Run skill form survive the swap (by session id, skill and text).
          var ticks = [].map.call(el.querySelectorAll('input[form="skills-form"]:checked'), function (c) { return c.value; });
          var pick = el.querySelector('form.skill select'), extra = el.querySelector('form.skill [name=extra]');
          var skill = pick && pick.value, text = extra && extra.value;
          var notes = [].map.call(el.querySelectorAll('details.notes[open]'), function (d) { return d.dataset.task; });
          var calls = [].map.call(el.querySelectorAll('details.call[open]'), function (d) { return d.dataset.id; });
          var fin = !!el.querySelector('details.fin[open]'), ended = !!el.querySelector('details.ended[open]'), vmOpen = !!el.querySelector('[data-vm][open]');
          var refocus = cur && cur.matches('.bar textarea');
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
          if (refocus) { var tb = el.querySelector('.bar textarea'); if (tb) tb.focus(); }
          if (down && !older) toEnd();
          else if (sc) { var ns = scroller(); ns.scrollTop = older ? ns.scrollHeight - gap : top; }
        });
    }));
  }
  var loadingEarlier = false;
  // Load earlier swaps the panel in place (no page load, which jumped to the bottom) and keeps the message at the top.
  document.addEventListener('click', function (e) {
    var a = e.target.closest && e.target.closest('.chat .more a'), el = a && a.closest('[data-panel]');
    if (!el || e.metaKey || e.ctrlKey || e.shiftKey) return;
    e.preventDefault();
    var u = new URL(a.href);
    el.setAttribute('data-panel', 'code-one/chat?id=' + encodeURIComponent(u.pathname.split('/').pop()) + u.search.replace('?', '&'));
    loadingEarlier = true;
    refetch('*');
  });
  // Live settings search (MIT-603): typing in the filter form swaps everything below it, so the field keeps focus and caret.
  // This is its own fetch, not refetch(), so a poll still never touches a focused field.
  var liveTimer, liveSeq = 0;
  document.addEventListener('input', function (e) {
    var i = e.target, f = i.matches && i.matches('input[name=q]') && i.closest('form.filter[action="/settings"]');
    var el = f && f.closest('[data-panel]');
    if (!el) return;
    clearTimeout(liveTimer);
    liveTimer = setTimeout(function () {
      var q = i.value.trim(), seq = ++liveSeq, p = 'settings/main' + (q ? '?q=' + encodeURIComponent(q) : '');
      fetch('/p/' + p, { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : null; })
        .then(function (t) {
          if (t === null || seq !== liveSeq || !el.contains(i)) return;
          var tpl = document.createElement('template'); tpl.innerHTML = t;
          var nf = tpl.content.querySelector('form.filter');
          if (!nf) return;
          while (f.nextSibling) f.nextSibling.remove();
          f.querySelector('.count').textContent = nf.querySelector('.count').textContent;
          while (nf.nextSibling) el.appendChild(nf.nextSibling);
          el.setAttribute('data-panel', p);
          try { history.replaceState(null, '', q ? '?q=' + encodeURIComponent(q) : location.pathname); } catch (x) {}
        });
    }, 150);
  });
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
    box.addEventListener('keydown', enterSends);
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
          // Queued: say why at once; the refetch below swaps in the server's own queued bubble (with Cancel).
          var q = /^(queued|waiting to run)[^(]*\(([^)]*)\)/.exec(msg);
          if (bub && q) bub.querySelector('.dim').textContent = (q[1] === 'queued' ? 'Queued · ' : 'Waiting to run · ') + q[2];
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
    var id = new URLSearchParams(base.split('?')[1]).get('id') || '', store = 'curia.codeview.' + id, wkey = 'curia.split.' + id, mkey = 'curia.max.' + id, hkey = 'curia.termpane.' + id;
    var save = function (k, v) { try { if (v) localStorage.setItem(k, v); else localStorage.removeItem(k); } catch (e) {} };
    var load = function (k) { try { return localStorage.getItem(k); } catch (e) { return null; } };
    // The real terminal (MIT-549, D-42): xterm.js in .xt over a WebSocket to a PTY attached to the tab's tmux window.
    // The text mirror above stays the fallback when the setting is off or the socket never opens.
    // Each terminal tab owns an xterm and a socket (xts, by pane): switching tabs or hiding the pane only hides them, so
    // shells keep running. A socket closes on the tab's x, when it gives up reconnecting, or when the page goes away.
    var xt = { broken: false }, xts = {}, cur = null, shown = '', XMAX = 4; // XMAX is the server's per-device limit
    var CAP = 'Four terminals are open, the most this page can hold. Close one to open another.';
    var tnote = term.querySelector('.termnote'), noneTxt = none.textContent;
    var say = function (m) { tnote.textContent = m; tnote.hidden = !m; };
    var mode = function (m) { term.dataset.mode = m; };
    var full = function () { return Object.keys(xts).length >= XMAX; };
    var xt0 = term.querySelector('.xt'); if (xt0) xt0.remove(); // each tab makes its own
    // xterm injects <style> elements, which the CSP blocks; their rules are adopted as constructed sheets instead.
    var seen = {};
    var adopt = function (el) {
      if (!document.adoptedStyleSheets) return;
      var add = [].map.call(el.querySelectorAll('style'), function (e) { return e.textContent; }).filter(function (c) { return !seen[c] && (seen[c] = 1); });
      if (add.length) document.adoptedStyleSheets = document.adoptedStyleSheets.concat(add.map(function (c) { var sh = new CSSStyleSheet(); sh.replaceSync(c); return sh; }));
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
    var xtInit = function (pane) {
      var x = xts[pane] = { pane: pane, el: document.createElement('div'), ws: null, tries: 0, timer: null, opened: false };
      x.el.className = 'xt'; x.el.setAttribute('aria-label', 'Terminal'); tnote.before(x.el);
      x.t = new window.Terminal({ fontFamily: '"SF Mono", Menlo, monospace', fontSize: 13, scrollback: 5000, cursorBlink: true,
        theme: { background: tok('--surface'), foreground: tok('--text'), cursor: tok('--accent'), selectionBackground: tok('--active') } });
      x.fit = new window.FitAddon.FitAddon();
      x.t.loadAddon(x.fit);
      new MutationObserver(function () { adopt(x.el); }).observe(x.el, { childList: true, subtree: true, characterData: true });
      x.t.open(x.el);
      adopt(x.el);
      var send = function (d) { if (x.ws && x.ws.readyState === 1) x.ws.send(d); };
      x.t.onData(function (d) { send(new TextEncoder().encode(d)); });
      x.t.onBinary(function (d) { send(Uint8Array.from(d, function (c) { return c.charCodeAt(0); })); });
      x.t.onResize(function (z) { send(JSON.stringify({ cols: z.cols, rows: z.rows })); });
      x.t.onSelectionChange(function () { if (x.t.hasSelection() && navigator.clipboard) navigator.clipboard.writeText(x.t.getSelection()).catch(function () {}); });
      x.el.addEventListener('pointerdown', function () { x.t.focus(); });
      new ResizeObserver(function () { if (x.el.offsetWidth > 0) x.fit.fit(); }).observe(x.el);
      return x;
    };
    var xtConnect = function (x) {
      clearTimeout(x.timer);
      var ws = new WebSocket((location.protocol === 'https:' ? 'wss://' : 'ws://') + location.host + '/code/pty?session=' + encodeURIComponent(id) + '&pane=' + encodeURIComponent(x.pane));
      ws.binaryType = 'arraybuffer';
      x.ws = ws;
      ws.onopen = function () { x.opened = true; x.tries = 0; if (cur === x) { say(''); x.fit.fit(); x.t.focus(); } ws.send(JSON.stringify({ cols: x.t.cols, rows: x.t.rows })); };
      ws.onmessage = function (e) { x.t.write(new Uint8Array(e.data)); };
      ws.onclose = function () {
        if (x.ws !== ws) return;
        var was = cur === x;
        if (!x.opened && ++x.tries >= 3) { xtClose(x); if (was) mirrorOn('The terminal could not connect; showing its text view.'); return; }
        if (x.tries >= 6) { xtClose(x); if (was) say('The terminal closed.'); return; } // gone for good: free its slot
        if (was) say('Reconnecting...');
        x.timer = setTimeout(function () { xtConnect(x); }, Math.min(1000 * Math.pow(2, x.tries++), 10000));
      };
    };
    var xtClose = function (x) {
      if (!x) return;
      clearTimeout(x.timer); var w = x.ws; x.ws = null; if (w) w.close();
      x.t.dispose(); x.el.remove(); delete xts[x.pane];
      if (cur === x) cur = null;
    };
    var mirrorOn = function (why) {
      mode('mirror'); say(why || '');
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
        term.hidden = false; none.hidden = true; none.textContent = noneTxt; shown = pane;
        term.dataset.term = base + '&pane=' + encodeURIComponent(pane);
        term.querySelectorAll('input[name=pane]').forEach(function (i) { i.value = pane; });
        var line = term.querySelector('.line');
        if (line) line.action = '/code/term-send';
        if (cur) cur.el.hidden = true; // hidden, not closed: the shell keeps running
        cur = null; clearInterval(tick); say('');
        if (!term.dataset.pty || xt.broken) return mirrorOn();
        mode('xterm');
        loadX(function (ok) {
          if (!ok) { xt.broken = true; return mirrorOn('The terminal did not load; showing its text view.'); }
          if (shown !== pane || term.hidden) return;
          var x = xts[pane];
          if (!x && full()) return say(CAP);
          if (x) x.el.hidden = false; else x = xtInit(pane);
          cur = x; x.fit.fit(); x.t.focus();
          if (!x.ws) xtConnect(x);
        });
      },
      hide: function () { if (cur) cur.el.hidden = true; cur = null; shown = ''; clearInterval(tick); term.hidden = true; none.hidden = false; }
    };
    var tabs = function (side) { return [].slice.call(code.querySelectorAll('.pane.' + side + ' .tab>button')); };
    var pick = function (b) {
      tabs('right').forEach(function (x) { x.setAttribute('aria-pressed', x === b); });
      if (b) { termPane.show(b.dataset.pane); save(store, b.dataset.view); } else { termPane.hide(); save(store); }
    };
    views.addEventListener('click', function (e) { if (e.target.dataset.pane) pick(e.target); });
    // An app session has no tmux pane: + Terminal adds a tab for a shell that keeps running while its tab is open (MIT-625).
    // The open tabs are remembered per session; after a reload they come back as new shells (nothing is restored inside).
    var newshell = views.querySelector('[data-newshell]'), shells = 0, skey = 'curia.shells.' + id, kept = [];
    var remember = function () { try { sessionStorage.setItem(skey, JSON.stringify(kept)); } catch (e) {} };
    var addShell = function (k) {
      var n = +k.slice(6), t = document.createElement('span'), b = document.createElement('button'), x = document.createElement('button');
      shells = Math.max(shells, n); kept.push(k); remember();
      t.className = 'tab'; b.type = 'button'; b.setAttribute('role', 'tab'); b.dataset.view = k; b.dataset.pane = k; b.textContent = 'Terminal ' + n;
      x.type = 'button'; x.className = 'x'; x.textContent = '×'; x.setAttribute('aria-label', 'Close ' + b.textContent);
      x.addEventListener('click', function () {
        var on = b.getAttribute('aria-pressed') === 'true'; xtClose(xts[k]); t.remove();
        kept = kept.filter(function (o) { return o !== k; }); remember(); if (on) pick(null);
      });
      t.append(b, x); newshell.closest('.newterm').before(t);
      return b;
    };
    if (newshell) {
      try { JSON.parse(sessionStorage.getItem(skey) || '[]').forEach(function (k) { if (/^shell-\d{1,3}$/.test(k)) addShell(k); }); } catch (e) {}
      newshell.addEventListener('click', function () {
        if (full()) { if (term.hidden) none.textContent = CAP; else say(CAP); return; }
        pick(addShell('shell-' + (shells + 1)));
      });
    }
    var newform = views.querySelector('form.newterm');
    if (newform) newform.addEventListener('submit', function () { save(store, 'new'); save(hkey, 'show'); });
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
    // Hide or show the right pane (MIT-590). Default: shown only when a terminal exists; the owner's choice wins.
    var termHide = function (hide, keep) {
      code.toggleAttribute('data-termhide', hide);
      if (hide ? code.dataset.max === 'right' : code.dataset.max === 'left') expand(''); // one button shows the terminals again
      if (!keep) save(hkey, hide ? 'hide' : 'show');
    };
    code.addEventListener('click', function (e) {
      if (e.target.closest('button[data-termhide]')) termHide(true);
      else if (e.target.closest('button[data-termshow]')) termHide(false);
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
    var hp = load(hkey);
    termHide(hp ? hp === 'hide' : !rt.length, true);
  }
  // New session: a recent folder fills the folder field; "Choose a folder" opens Curia.app's native panel
  // (it calls curiaFolder with the path) and, in a plain browser, just focuses the field to type a path.
  var ns = document.querySelector('form[data-newsess]');
  if (ns) {
    var fld = ns.elements.folder;
    ns.elements.text.addEventListener('keydown', enterSends);
    window.curiaFolder = function (p) {
      if (p) { fld.value = p; fld.title = p; }
      ns.querySelectorAll('button[data-folder]').forEach(function (r) {
        var on = r.dataset.folder === fld.value;
        r.classList.toggle('on', on); r.setAttribute('aria-pressed', on);
      });
      fld.focus();
    };
    ns.addEventListener('click', function (e) {
      var b = e.target.closest('button[data-folder], button[data-choose]');
      if (!b) return;
      if (b.dataset.folder) { window.curiaFolder(b.dataset.folder); return; }
      var h = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.pickFolder;
      if (h) h.postMessage('');
      else fld.focus();
    });
  }
  // A permission card posts in the background and goes away at once.
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f.matches || !f.matches('form.perm[action="/code/perm"]')) return;
    e.preventDefault();
    var body = new URLSearchParams(new FormData(f, e.submitter));
    f.hidden = true;
    fetch(f.action, { method: 'POST', credentials: 'same-origin', body: body })
      .then(function () {
        f.remove(); refetch('*');
        // The composer bar is not a refreshed panel, so its Permissions picker is set here.
        var mode = document.querySelector('select[aria-label="Permissions"]');
        if (mode && body.get('answer') === 'allowall') mode.value = 'all';
      })
      .catch(function () { f.hidden = false; });
  });
  // Code pickers: choosing an option sends it.
  document.querySelectorAll('select[data-submit],input[data-submit]').forEach(function (sel) {
    // A GET filter's "All" option is an empty value that must still submit.
    sel.addEventListener('change', function () { if (sel.value || sel.form.method === 'get') sel.form.requestSubmit(); });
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
    var m = document.querySelector('[data-vm]');
    // On Audit the menu sits in the filter bar, outside every panel, so a panel redraw left it stale (Delete kept the
    // deleted view, later edits copied it again): reload the page and reopen the menu instead.
    if (m && !m.closest('[data-panel]')) {
      try { sessionStorage.setItem('curia.vm', 'open'); } catch (x) {}
      location.replace(u);
      return new Promise(function () {});
    }
    history.replaceState(null, '', u);
    return refetch('*', true);
  }
  try {
    if (sessionStorage.getItem('curia.vm') === 'open') {
      sessionStorage.removeItem('curia.vm');
      var vmEl = document.querySelector('[data-vm]');
      if (vmEl) vmEl.open = true;
    }
  } catch (x) {}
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
  // A tick box in the pie's list counts that state in the pie or leaves it out (nopie); a group's name splits it into
  // its states and "merge" joins them again (open). Both keep the page's view and redraw the panels.
  function pieSend(f, op) {
    var body = new FormData(f);
    body.set('op', op);
    return fetch(f.action, { method: 'POST', credentials: 'same-origin', body: new URLSearchParams(body) })
      .then(function () { return refetch('*', true); });
  }
  // Hovering a pie slice shows its card by the pointer: the share, and a group's states inside it.
  var pieTip = null;
  document.addEventListener('mousemove', function (e) {
    var s = e.target.closest && e.target.closest('circle[data-tip]');
    var t = s && document.getElementById(s.getAttribute('data-tip'));
    if (pieTip && pieTip !== t) { pieTip.hidden = true; pieTip = null; }
    if (!t) return;
    pieTip = t;
    t.hidden = false;
    var x = e.clientX + 14, y = e.clientY + 14;
    if (x + t.offsetWidth > innerWidth - 8) x = e.clientX - t.offsetWidth - 14;
    if (y + t.offsetHeight > innerHeight - 8) y = e.clientY - t.offsetHeight - 14;
    t.style.left = x + 'px';
    t.style.top = y + 'px';
  });
  document.addEventListener('click', function (e) {
    var s = e.target.closest && e.target.closest('circle[data-split]');
    var f = s && document.getElementById(s.getAttribute('data-split'));
    if (f) pieSend(f, 'open');
  });
  document.addEventListener('change', function (e) {
    var c = e.target.closest && e.target.closest('form.pie-on input[type=checkbox]');
    if (c) pieSend(c.form, 'nopie');
  });
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f.classList || !f.classList.contains('pie-on') || !e.submitter) return;
    e.preventDefault();
    pieSend(f, e.submitter.value);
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
  // Day replay (charts, Just interesting): the slider moves the cursor over the floor and lists who was doing what.
  document.addEventListener('input', function (e) {
    var r = e.target;
    if (!r.matches || !r.matches('.replay input[type=range]')) return;
    var box = r.closest('.replay'), m = +r.value, list = box.querySelector('.rp-now');
    box.style.setProperty('--m', m);
    box.querySelector('.rp-time').textContent = ('0' + Math.floor(m / 60)).slice(-2) + ':' + ('0' + (m % 60)).slice(-2);
    list.textContent = '';
    box.querySelectorAll('.rp-row').forEach(function (row) {
      var hit = [].find.call(row.querySelectorAll('.r'), function (c) { return m >= +c.dataset.s && m < +c.dataset.s + +c.dataset.n; });
      if (!hit) return;
      var li = document.createElement('li'), b = document.createElement('b');
      b.textContent = row.querySelector('.who').textContent;
      li.append(b, ': ' + hit.dataset.label);
      list.append(li);
    });
    if (!list.children.length) list.textContent = 'Nobody was working at this minute.';
  });
  document.querySelectorAll('.replay[data-m]').forEach(function (b) { b.style.setProperty('--m', b.dataset.m); }); // CSP forbids an inline style
  viewApply(); evApply();
  needs(document.body.dataset.needs, document.body.dataset.needsTitle, document.body.dataset.needsPath);
  // A page still filling in the background (PRs) reloads until the data is there.
  var rl = document.querySelector('[data-reload]');
  if (rl) setTimeout(function () { location.reload(); }, +rl.dataset.reload || 4000);
  if (!document.querySelector('[data-panel]')) return;
  if (!window.EventSource) { poll(); return; }
  var es = new EventSource('/events');
  es.addEventListener('panel', function (e) { refetch(e.data); });
  es.onerror = function () { es.close(); poll(); };
})();
