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
  function refetch(name) {
    document.querySelectorAll('[data-panel]').forEach(function (el) {
      var p = el.getAttribute('data-panel');
      var a = document.activeElement;
      if ((name !== '*' && name !== p) || (a && el.contains(a) && /^(INPUT|TEXTAREA|SELECT)$/.test(a.tagName))) return;
      fetch('/p/' + p, { credentials: 'same-origin' })
        .then(function (r) { return r.ok ? r.text() : null; })
        .then(function (t) {
          if (t === null || el.innerHTML === t) return;
          var down = el.querySelector('.chat') && innerHeight + scrollY >= document.body.scrollHeight - 40;
          el.innerHTML = t;
          header(el);
          keep();
          rail();
          // The big status pill lives outside the panel so its colours can ease; copy the new state onto it.
          var pill = document.getElementById('pill'), n = el.querySelector('[data-pill]');
          if (pill && n) {
            pill.dataset.state = n.dataset.pill;
            pill.querySelector('.lbl').textContent = n.dataset.label;
            pill.querySelector('small').textContent = n.dataset.elapsed;
            var stop = document.querySelector('.bar form.work');
            if (stop) stop.hidden = n.dataset.pill !== 'working';
          }
          if (down) scrollTo(0, document.body.scrollHeight);
        });
    });
  }
  function poll() {
    if (!timer) timer = setInterval(function () { refetch('*'); }, 10000);
  }
  // Code screen: start at the bottom; Enter sends, Shift+Enter is a new line.
  var box = document.querySelector('.bar textarea');
  if (box) {
    scrollTo(0, document.body.scrollHeight);
    box.addEventListener('keydown', function (e) {
      if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); if (box.value.trim()) box.form.requestSubmit(); }
    });
  }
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
  needs(document.body.dataset.needs, document.body.dataset.needsTitle, document.body.dataset.needsPath);
  if (!document.querySelector('[data-panel]')) return;
  if (!window.EventSource) { poll(); return; }
  var es = new EventSource('/events');
  es.addEventListener('panel', function (e) { refetch(e.data); });
  es.onerror = function () { es.close(); poll(); };
})();
