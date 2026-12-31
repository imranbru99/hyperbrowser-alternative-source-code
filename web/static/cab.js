(() => {
  const $ = (s, r = document) => r.querySelector(s), $$ = (s, r = document) => [...r.querySelectorAll(s)];
  const late = $('#late');
  if (late) setTimeout(() => { late.textContent = ''; const p = document.createElement('p'); p.className = 'hours'; p.textContent = late.dataset.text; late.append(p); }, 900);
  if (!document.body.classList.contains('app')) return;
  const dirty = box => $$('input:not([type=hidden]):not([type=range]):not([readonly]),textarea,select', box).some(x => x === document.activeElement || (x.type === 'checkbox' || x.type === 'radio' ? x.checked !== x.defaultChecked : x.tagName !== 'SELECT' && x.value !== x.defaultValue)) || $$('details[open]', box).length > 0;
  const load = async () => { const r = await fetch(location.href); if (!r.ok) throw 0; return new DOMParser().parseFromString(await r.text(), 'text/html'); };
  const soon = (fn, ms) => { let t = 0; return () => { clearTimeout(t); t = setTimeout(fn, ms); }; };

  // blocks that show the state of the workspace
  const boxes = $$('[data-live]');
  if (boxes.length && window.live) window.live.addEventListener('moved', soon(async () => {
    try { const d = await load(), fresh = $$('[data-live]', d); boxes.forEach((b, i) => { if (fresh[i] && !dirty(b)) b.innerHTML = fresh[i].innerHTML; }); } catch { }
  }, 500));

  const box = $('[data-stream]'); if (!box) return;
  const es = new EventSource(box.dataset.stream);
  addEventListener('pagehide', () => es.close());
  if (box.dataset.whole) { // pages and crawls
    es.addEventListener('state', soon(async () => {
      try { const f = $('[data-stream],main>div', await load()); if (f && !dirty(box)) box.innerHTML = f.innerHTML; if (f && !f.dataset.stream) es.close(); } catch { }
    }, 400));
    return;
  }

  // one session
  const win = $('.window'), img = win && $('.pane img', win), lines = $('.lines'), addr = win && $('.addr', win);
  const at = ms => { const s = Math.floor(ms / 1000); return Math.floor(s / 60) + ':' + String(s % 60).padStart(2, '0'); };
  const setAddr = v => { if (!addr) return; if (addr.tagName === 'INPUT') { if (document.activeElement !== addr) addr.value = v; } else addr.textContent = v; };
  const was = win ? (win.dataset.on || '') + (win.dataset.mine || '') : '';
  es.addEventListener('state', soon(async () => {
    try {
      const d = await load(), w = $('.window', d);
      if ((w ? (w.dataset.on || '') + (w.dataset.mine || '') : '') !== was) return location.reload();
      $$('[data-part]').forEach(p => { const f = $('[data-part=' + p.dataset.part + ']', d); if (f && !dirty(p)) p.innerHTML = f.innerHTML; });
    } catch { }
  }, 400));
  if (!win) return;
  es.addEventListener('frame', e => {
    const d = JSON.parse(e.data); img.src = 'data:image/jpeg;base64,' + d.jpeg; img.hidden = false; const p = $('.pane .empty', win); if (p) p.remove(); setAddr(d.url);
  });
  es.addEventListener('lines', e => {
    const low = lines.scrollHeight - lines.scrollTop - lines.clientHeight < 60; const n = $('.nolines'); if (n) n.remove();
    JSON.parse(e.data).forEach(x => {
      const li = document.createElement('li'), t = document.createElement('time'), s = document.createElement('span');
      li.className = 'l-' + x.kind.replace(/[^a-z]/g, ''); li.dataset.at = x.at; t.textContent = at(x.at); s.dir = 'auto'; s.textContent = x.text;
      if (x.detail) { const m = document.createElement('small'); m.dir = 'auto'; m.textContent = x.detail; s.append(m); }
      li.append(t, s); lines.append(li);
    });
    if (low) lines.scrollTop = lines.scrollHeight;
  });
  $$('.chips input').forEach(c => c.onchange = () => lines.classList.toggle('no-' + c.value, !c.checked));

  // go through the pictures again
  const frames = $$('.moments li').map(l => l.dataset), bar = $('.scrub input'), play = $('[data-play]'), out = $('.scrub output');
  if (bar && !win.dataset.on) {
    const show = i => {
      const f = frames[i]; bar.value = i; img.src = '/app/sessions/' + win.dataset.id + '/pictures/' + f.n; setAddr(f.url); out.textContent = at(+f.at) + '  ' + f.title;
      let last; $$('li', lines).forEach(l => { const on = +l.dataset.at <= +f.at; l.classList.toggle('ahead', !on); if (on) last = l; });
      if (last) lines.scrollTop = last.offsetTop - lines.offsetTop - lines.clientHeight / 2;
    };
    let t = 0; const stop = () => { clearTimeout(t); t = 0; play.textContent = 'Play'; };
    const next = i => { show(i); if (i + 1 >= frames.length) return stop(); t = setTimeout(next, Math.min(1400, Math.max(300, frames[i + 1].at - frames[i].at)), i + 1); };
    play.onclick = () => { if (t) return stop(); play.textContent = 'Pause'; next(+bar.value + 1 >= frames.length ? 0 : +bar.value); };
    bar.oninput = () => { stop(); show(+bar.value); };
    lines.onclick = e => { const l = e.target.closest('li'); if (!l) return; stop(); let i = 0; frames.forEach((f, k) => { if (+f.at <= +l.dataset.at) i = k; }); show(i); };
    out.textContent = at(+frames[0].at) + '  ' + frames[0].title;
  }

  // the page in the hands of a person
  if (!win.dataset.mine) return;
  let line = Promise.resolve();
  const send = m => { line = line.then(() => fetch('/app/sessions/' + win.dataset.id + '/input', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(m) })).then(async r => { if (!r.ok) { const d = await r.json().catch(() => ({})); note(d.error || 'This did not reach the browser.'); } }).catch(() => note('The server does not answer.')); };
  const note = t => { let n = $('.window .say'); if (!n) { n = document.createElement('p'); n.className = 'say'; win.append(n); } n.textContent = t; };
  const pane = $('.pane', win), spot = e => { const r = img.getBoundingClientRect(); return { x: (e.clientX - r.left) / r.width * (img.naturalWidth || +win.dataset.w), y: (e.clientY - r.top) / r.height * (img.naturalHeight || +win.dataset.h) }; };
  img.onclick = e => { pane.focus({ preventScroll: true }); send({ kind: 'click', ...spot(e) }); };
  let dy = 0, wheel = 0, where = {};
  pane.addEventListener('wheel', e => { e.preventDefault(); dy += e.deltaY; where = spot(e); wheel ||= setTimeout(() => { send({ kind: 'scroll', dy, ...where }); dy = 0; wheel = 0; }, 120); }, { passive: false });
  let text = '', wait = 0; const flush = () => { clearTimeout(wait); if (text) send({ kind: 'type', text }); text = ''; };
  pane.onkeydown = e => {
    if (e.ctrlKey || e.metaKey || e.altKey) return;
    if ([...e.key].length === 1) { e.preventDefault(); text += e.key; clearTimeout(wait); wait = setTimeout(flush, 150); } else if (['Enter', 'Tab', 'Backspace', 'Delete', 'Escape', 'ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', 'Home', 'End', 'PageUp', 'PageDown'].includes(e.key) && !(e.key === 'Tab' && e.shiftKey)) { e.preventDefault(); flush(); send({ kind: 'key', text: e.key }); }
  };
  pane.addEventListener('paste', e => { e.preventDefault(); const t = e.clipboardData.getData('text'); if (t) send({ kind: 'type', text: t.slice(0, 5000) }); });
  addr.onkeydown = e => { if (e.key !== 'Enter') return; e.preventDefault(); const v = addr.value.trim(); send({ kind: 'open', text: v.includes('://') ? v : 'https://' + v }); addr.blur(); };
  $$('[data-do]', win).forEach(b => b.onclick = () => send({ kind: b.dataset.do }));
  $$('[data-key]', win).forEach(b => b.onclick = () => send({ kind: 'key', text: b.dataset.key }));
  $('.typing').onsubmit = e => { e.preventDefault(); const i = $('.typing input'); if (i.value) send({ kind: 'type', text: i.value }); i.value = ''; };
})();
