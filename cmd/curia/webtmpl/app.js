// Optional: every page works without it (forms, and a refresh in <noscript>).
// It only swaps in HTML the server rendered, into elements marked data-panel.
(function () {
  var timer = null;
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
  if (!document.querySelector('[data-panel]')) return;
  if (!window.EventSource) { poll(); return; }
  var es = new EventSource('/events');
  es.addEventListener('panel', function (e) { refetch(e.data); });
  es.onerror = function () { es.close(); poll(); };
})();
