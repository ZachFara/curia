// Optional: every page works without it (forms, and a refresh in <noscript>).
// It only swaps in HTML the server rendered, into elements marked data-panel.
(function () {
  var timer = null;
  // Header: badges on the nav tabs, the body's needs attributes, and (in the Mac app) a message with the count.
  function needs(n, title) {
    document.body.dataset.needs = n;
    document.body.dataset.needsTitle = title;
    var m = window.webkit && window.webkit.messageHandlers && window.webkit.messageHandlers.curia;
    if (m) m.postMessage({ needs: +n || 0, title: title });
  }
  function header(el) {
    var h = el.querySelector('[data-needs]');
    if (!h) return;
    document.querySelectorAll('nav [data-badge]').forEach(function (b) {
      var i = el.querySelector('[data-badge-for="' + b.dataset.badge + '"]'), n = i ? i.textContent : '';
      b.textContent = n; b.hidden = !n;
    });
    needs(h.dataset.needs, h.dataset.title);
  }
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
          // The big status pill lives outside the panel so its colours can ease; copy the new state onto it.
          var pill = document.getElementById('pill'), n = el.querySelector('[data-pill]');
          if (pill && n) {
            pill.dataset.state = n.dataset.pill;
            pill.querySelector('.lbl').textContent = n.dataset.label;
            pill.querySelector('small').textContent = n.dataset.elapsed;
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
  needs(document.body.dataset.needs, document.body.dataset.needsTitle);
  if (!document.querySelector('[data-panel]')) return;
  if (!window.EventSource) { poll(); return; }
  var es = new EventSource('/events');
  es.addEventListener('panel', function (e) { refetch(e.data); });
  es.onerror = function () { es.close(); poll(); };
})();
