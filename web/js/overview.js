// The new layout's main screen: one list in which every host has its own
// timeline, a sentence that says how things are, a strip of the last week that
// moves the whole screen through time, and a host's details beside the list.

import { S, on, settings, intervalOf, lastStats, level, now, pref, setPref, ensureLive, addrOf, offRanges } from './store.js';
import { api, fetchSamples } from './api.js';
import { drawGraph, drawCursor, valueAt, lossAt, setup, pal, ticks, tickLabel, tickStep } from './graphs.js';
import { fmtMs, fmtInterval, fmtWhen, fmtDateTime, esc } from './fmt.js';
import { icon, setHTML, errorToast, menuOpen, modalOpen } from './ui.js';
import { Timelines, SPANS, rangeText, lossText } from './timelines.js';
import { targetMenu, groupMenu, groupsInOrder, isFolded, foldGroup, dragToReorder, popOut, isPhone, drawHeadline } from './monitor.js';
import { openAddTargets, addTargets, rememberEntry, editTarget, addComment } from './targets-ui.js';
import { openLossDetail } from './lossdetail.js';
import { liveHeadline, pastHeadline } from './headline.js';

const WEEK = 7 * 86400e3;
const view = { end: null, open: null }; // kept while another page is shown

/** Have the monitor show the time from a to b, with one host's details open. */
export function showMoment(a, b, ongoing, id) {
  const pad = Math.max(60e3, b - a), want = (b - a + 2 * pad) / 1000;
  setPref('span', (SPANS.find(([s]) => s >= want) || SPANS.at(-1))[0]);
  const span = pref('span', 300) * 1000, end = (a + b) / 2 + span / 2;
  view.end = ongoing || end >= now() - 1000 ? null : end;
  view.open = id;
}

export function mount(root) {
  const offs = [];
  let sel = view.open, filter = '', week = null, weekAt = 0, weekBusy = false, big = null;

  root.innerHTML = `
    <div class="ov-top">
      <div class="ov-say"><h1 class="hl" data-headline></h1><p data-sub></p></div>
      <form class="ov-find" data-find><input class="input" placeholder="Find or add a host" aria-label="Find or add a host" autocomplete="off"></form>
    </div>
    <div class="ov-time">
      <div class="seg" data-spans role="group" aria-label="Time span">${SPANS.map(([s, l]) => `<button data-span="${s}">${l}</button>`).join('')}</div>
      <canvas data-week tabindex="0" role="slider" aria-label="Move through the last seven days" aria-valuemin="0" aria-valuemax="100"></canvas>
      <button class="btn" data-live></button>
    </div>
    <div class="ov-work">
      <div class="ov-list">
        <div class="ov-heads"><div data-when></div><canvas data-axis></canvas><div class="tl-nums"><span>Latest</span><span>Average</span><span>Loss</span></div></div>
        <div class="tl-scroll" data-scroll><div data-rows></div><div class="empty" data-empty hidden></div></div>
      </div>
      <aside class="ov-side" data-side hidden></aside>
    </div>`;
  const q = s => root.querySelector(s);
  const side = q('[data-side]'), strip = q('[data-week]');

  const tl = new Timelines({
    scroller: q('[data-scroll]'), nums: true,
    levelFor: id => level(lastStats(id, settings().samplesToInclude)),
    heading: (t, prev) => groups && (!prev || (prev.group || '') !== (t.group || '')) ? groupHead(t.group || '') : '',
    onSelect: id => open(id),
    onContext: (e, id, t) => targetMenu(e, id, t),
    onTool: (act, id) => {
      if (act === 'hide') api.patch('targets/' + id, { hidden: true }).catch(errorToast);
      if (act === 'pop') popOut(id);
      if (act === 'history') location.hash = '#/target/' + id;
    },
    onRange: () => { view.end = tl.end; bar(); },
    onDraw: () => { say(); drawWeek(); drawSide(); },
  });
  tl.axis = q('[data-axis]');
  tl.end = view.end;
  let groups = null;

  // ---------- the list ----------
  const groupHead = g => {
    const list = S.st.targets.filter(t => (t.group || '') === g);
    return `<button type="button" class="ov-group" data-group="${esc(g)}" aria-expanded="${!isFolded(g)}"><span class="caret">▾</span>${esc(g || 'Ungrouped')}<span class="dim">${list.length}</span></button>`;
  };

  function build() {
    const all = S.st.targets;
    groups = groupsInOrder();
    const has = t => !filter || `${t.name} ${t.host} ${t.ip} ${t.group}`.toLowerCase().includes(filter.toLowerCase());
    let list = all.filter(t => (filter || !t.hidden) && has(t));
    if (groups) {
      const pos = new Map(groups.map((g, i) => [g, i]));
      list = [...list].sort((a, b) => pos.get(a.group || '') - pos.get(b.group || ''));
    }
    const shown = groups && !filter ? list.filter(t => !isFolded(t.group || '')) : list;
    if (sel && !S.byId.get(sel)) close();
    const rows = q('[data-rows]');
    tl.build(rows, shown, { selected: sel, height: Math.max(48, settings().timelineHeight) });
    rows.querySelectorAll('.tl-label').forEach(x => { x.draggable = !filter; x.tabIndex = 0; });
    // A folded group still has its heading.
    if (groups && !filter) for (const g of [...groups].reverse()) {
      if (!isFolded(g)) continue;
      const after = groups.slice(groups.indexOf(g) + 1).find(x => rows.querySelector(`[data-group="${CSS.escape(x)}"]`));
      const at = after === undefined ? null : rows.querySelector(`[data-group="${CSS.escape(after)}"]`);
      const x = document.createElement('div');
      x.innerHTML = groupHead(g);
      rows.insertBefore(x.firstElementChild, at);
    }
    const hidden = all.filter(t => t.hidden).length, empty = q('[data-empty]');
    empty.hidden = list.length > 0 && !(hidden && !filter);
    empty.classList.toggle('small', list.length > 0);
    if (!all.length) {
      empty.innerHTML = `<h3>No targets yet</h3><p>Type an address or a name above and press Enter, or let OmniPing look for devices.</p>
        <div style="display:flex;gap:8px"><button class="btn primary" data-add>${icon('plus')} Add targets</button><button class="btn" data-scan>${icon('radar')} Scan my network</button></div>`;
    } else if (!list.length && filter) empty.innerHTML = `<p>No host matches “${esc(filter)}”. Press Enter to add it.</p>`;
    else if (hidden && !filter) empty.innerHTML = `<p>${hidden} hidden. <a href="#" data-showall>Show ${hidden === 1 ? 'it' : 'them'}</a></p>`;
    bar();
  }

  // ---------- the sentence, the time bar ----------
  function say() {
    const [from, to] = tl.range();
    const h = tl.live() ? liveHeadline() : pastHeadline(from, to, tl.rows.map(r => ({ t: S.byId.get(r.id), loss: r.view?.loss ?? null })).filter(r => r.t));
    if (tl.live() && S.st.info.pingerError) { h.level = 'bad'; h.title = 'Pinging isn’t working'; h.sub = S.st.info.pingerError; }
    drawHeadline(q('[data-headline]'), h);
    q('[data-sub]').textContent = tl.live() ? h.sub : `${rangeText(from, to, to - from < 6 * 3600e3)}. ${h.sub}`;
  }

  function bar() {
    const span = tl.span || settings().timelineSpanSec;
    root.querySelectorAll('[data-span]').forEach(b => { const x = +b.dataset.span === span; b.classList.toggle('on', x); b.setAttribute('aria-pressed', x); });
    const b = q('[data-live]');
    b.classList.toggle('primary', !tl.live());
    setHTML(b, tl.live() ? '<span class="pulse"></span> Live' : 'Back to live');
    q('[data-when]').textContent = `Every ${fmtInterval(settings().intervalMs)}`;
  }

  // ---------- the week ----------
  async function loadWeek() {
    if (weekBusy || !S.st.targets.length) return;
    weekBusy = true;
    try {
      const to = now(), w = Math.max(200, strip.clientWidth / 2);
      const res = await fetchSamples([], to - WEEK, to, Math.min(672, w));
      week = weekMarks(res.series.filter(s => s.n.length));
      weekAt = Date.now();
      drawWeek();
    } catch (err) { console.error(err); }
    weekBusy = false;
  }

  /** Per slice of time: how many hosts lost a good part, and how many were slow. */
  function weekMarks(list) {
    const marks = new Map();
    for (const s of list) {
      const t = S.byId.get(s.id);
      if (!t) continue;
      const usual = s.avg.filter((v, i) => s.n[i] && v >= 0).sort((a, b) => a - b), med = usual[usual.length >> 1] ?? 0;
      for (let i = 0; i < s.n.length; i++) {
        if (!s.n[i]) continue;
        const at = s.b0 + i * s.step;
        const m = marks.get(at) || { at, step: s.step, n: 0, lost: 0, slow: 0 };
        marks.set(at, m);
        if (t.off?.length && offRanges(t, at, at + s.step).length) continue;
        m.n++;
        if (s.lost[i] / s.n[i] >= 0.02 && s.lost[i] >= 5) m.lost++;
        else if (s.avg[i] > med * 2 && s.avg[i] > med + 10) m.slow++;
      }
    }
    return [...marks.values()].filter(m => m.lost || (m.slow > 1 && m.slow >= m.n * .3));
  }

  function drawWeek() {
    const { c, W, H } = setup(strip), p = pal();
    if (!W) return;
    const t1 = now(), t0 = t1 - WEEK, X = t => (t - t0) / WEEK * W, base = H - 17;
    c.fillStyle = p.line; c.fillRect(0, base, W, 1);
    const n = Math.max(1, S.st.targets.filter(t => !t.paused).length);
    for (const m of week || []) {
      const many = m.lost || m.slow, h = Math.max(6, Math.min(1, many / n) * (base - 3));
      c.fillStyle = m.lost ? p.loss : p.warn;
      c.fillRect(X(m.at), base - h, Math.max(2, X(m.at + m.step) - X(m.at)), h);
    }
    c.font = `10.5px ${p.mono}`; c.textBaseline = 'middle'; c.textAlign = 'left'; c.fillStyle = p.dim;
    const step = Math.max(86400e3, tickStep(WEEK, W, 60));
    for (const t of ticks(t0, t1, step)) {
      const lab = tickLabel(t, step).split(' ')[0];
      c.fillRect(Math.round(X(t)), base, 1, 5);
      if (X(t) + c.measureText(lab).width + 5 < W) c.fillText(lab, X(t) + 4, H - 6);
    }
    const [a, b] = tl.range(), x1 = Math.min(W - 1, Math.max(X(b), 7)), x0 = Math.min(Math.max(1, X(a)), x1 - 6);
    c.fillStyle = p.focus; c.fillRect(x0, 1, x1 - x0, base - 1);
    c.strokeStyle = p.accent; c.lineWidth = 2; c.strokeRect(x0, 1, x1 - x0, base - 1);
    strip.setAttribute('aria-valuenow', Math.round((b - t0) / WEEK * 100));
    strip.setAttribute('aria-valuetext', tl.live() ? 'Live' : `Until ${fmtDateTime(b, false)}`);
  }

  function goTo(end) {
    tl.end = end >= now() - 1000 ? null : end;
    view.end = tl.end;
    tl.request('graphs');
    bar();
  }
  let dragging = false;
  const toPointer = e => {
    const r = strip.getBoundingClientRect(), t = now() - WEEK + Math.max(0, Math.min(1, (e.clientX - r.left) / r.width)) * WEEK;
    goTo(t + tl.spanMs() / 2);
  };
  strip.addEventListener('pointerdown', e => { if (e.button) return; dragging = true; strip.setPointerCapture(e.pointerId); toPointer(e); });
  strip.addEventListener('pointermove', e => { if (dragging) toPointer(e); });
  for (const k of ['pointerup', 'pointercancel']) strip.addEventListener(k, () => { dragging = false; });
  strip.addEventListener('keydown', e => {
    const d = { ArrowLeft: -.5, ArrowRight: .5, PageUp: -4, PageDown: 4 }[e.key];
    if (e.key === 'End') goTo(Infinity); else if (d) goTo((tl.end ?? now()) + d * tl.spanMs()); else return;
    e.preventDefault();
  });

  // ---------- one host, beside the list ----------
  function open(id) {
    if (sel === id && !side.hidden) return;
    sel = view.open = id;
    tl.setSelected(id);
    drawPanel();
    tl.request('graphs');
  }
  function close() {
    sel = view.open = null;
    side.hidden = true;
    root.querySelector('.ov-work').classList.remove('open');
    tl.setSelected(null);
    tl.request('graphs');
  }

  function drawPanel() {
    const t = sel && S.byId.get(sel);
    if (!t) return;
    side.hidden = false;
    root.querySelector('.ov-work').classList.add('open');
    const evs = S.events.filter(e => e.target === t.id).slice(0, 6);
    setHTML(side, `<div class="ov-name"><h2>${esc(t.name)}</h2><button class="btn ghost icon" data-close aria-label="Close">${icon('x')}</button></div>
      <p class="mono muted ov-addr">${esc(addrOf(t))}${t.dnsName && t.dnsName !== t.name && t.dnsName !== t.ip ? ` · ${esc(t.dnsName)}` : ''} · every ${fmtInterval(intervalOf(t))}</p>
      ${t.error ? `<p class="err-text">${esc(t.error)}</p>` : ''}
      <div class="ov-big"><canvas data-big></canvas><canvas data-bigovl></canvas></div>
      <dl class="ov-nums"><div><dt>Loss</dt><dd data-n="loss"></dd></div><div><dt>Average</dt><dd data-n="avg"></dd></div><div><dt>Lowest</dt><dd data-n="min"></dd></div><div><dt>Highest</dt><dd data-n="max"></dd></div></dl>
      <div class="acts"><a class="btn sm" href="#/target/${t.id}">${icon('history')} Full history</a><button class="btn sm" data-comment>${icon('note')} Comment</button><button class="btn sm" data-pause>${t.paused ? icon('play') + ' Resume' : icon('pause') + ' Pause'}</button><button class="btn sm" data-edit>${icon('edit')} Edit</button></div>
      <h3>Recent alerts</h3>
      ${evs.length ? evs.map(e => `<button type="button" class="ov-ev" data-t="${e.t}"><i style="background:var(--${e.kind === 'end' ? 'good' : e.kind === 'start' ? 'bad' : 'warn'})"></i><span>${esc(e.title.startsWith(t.name + ': ') ? e.title.slice(t.name.length + 2) : e.title)}</span><small>${esc(fmtWhen(e.t, now()))}</small></button>`).join('') : '<p class="none">None for this host.</p>'}`);
    drawSide();
  }

  function drawSide() {
    const t = sel && S.byId.get(sel), cv = side.querySelector('[data-big]');
    if (!t || side.hidden || !cv) return;
    const row = tl.rows.find(r => r.id === sel), [from, to] = tl.range();
    const src = row && row.visible && row.src ? row.src : tl.sourceFor(t, from, to);
    const g = drawGraph(cv, src, { from, to, interval: intervalOf(t), s: settings(), layout: 'big', minY: .5, off: offRanges(t, from, to), comments: (S.st.comments || []).filter(c => !c.target || c.target === t.id) });
    big = { src, g };
    if (row?.view) {
      const v = row.view, set = (k, x, cls = '') => { const d = side.querySelector(`[data-n=${k}]`); d.textContent = x; d.className = cls; };
      set('loss', v.loss == null ? '—' : lossText(v.loss), v.loss >= 20 ? 'bad' : v.loss > 0 ? 'warn' : '');
      for (const k of ['avg', 'min', 'max']) set(k, v[k] == null ? '—' : fmtMs(v[k]) + ' ms');
    }
  }
  side.addEventListener('pointermove', e => {
    const o = side.querySelector('[data-bigovl]');
    if (!o || !big?.g) return;
    const on = e.target === o, x = e.clientX - o.getBoundingClientRect().left;
    const t = on ? big.g.from + (x - big.g.L) / big.g.pw * (big.g.to - big.g.from) : null;
    drawCursor(o, big.g, t, t == null ? null : valueAt(big.src, big.g, t));
    o.classList.toggle('on-loss', on && !!lossAt(big.src, big.g, x));
  });
  side.addEventListener('pointerleave', () => { const o = side.querySelector('[data-bigovl]'); if (o && big?.g) drawCursor(o, big.g, null); });

  // ---------- events ----------
  root.addEventListener('click', e => {
    const at = s => e.target.closest(s);
    const sp = at('[data-span]');
    if (sp) {
      // Keep looking at the same moment.
      const mid = tl.live() ? null : tl.end - tl.spanMs() / 2;
      tl.setSpan(+sp.dataset.span);
      if (mid != null) goTo(mid + tl.spanMs() / 2);
      bar(); return;
    }
    if (at('[data-live]')) { tl.goLive(); view.end = null; bar(); return; }
    const g = at('[data-group]');
    if (g) { const name = g.dataset.group; foldGroup(name); build(); q(`[data-group="${CSS.escape(name)}"]`)?.focus(); return; }
    if (at('[data-add]')) { openAddTargets('single'); return; }
    if (at('[data-scan]')) { openAddTargets('scan'); return; }
    if (at('[data-showall]')) {
      e.preventDefault();
      Promise.all(S.st.targets.filter(t => t.hidden).map(t => api.patch('targets/' + t.id, { hidden: false }))).catch(errorToast);
      return;
    }
    if (!at('[data-side]')) return;
    const t = S.byId.get(sel);
    if (!t) return;
    if (at('[data-close]')) close();
    else if (at('[data-comment]')) addComment(t.id, tl.live() ? now() : tl.end - tl.spanMs() / 2);
    else if (at('[data-pause]')) api.patch('targets/' + t.id, { paused: !t.paused }).catch(errorToast);
    else if (at('[data-edit]')) editTarget(t);
    else if (at('[data-t]')) goTo(+at('[data-t]').dataset.t + tl.spanMs() / 2);
    else if (e.target.matches('[data-bigovl]')) {
      const hit = lossAt(big.src, big.g, e.clientX - e.target.getBoundingClientRect().left);
      if (hit) openLossDetail(t.id, hit);
    }
  });
  root.addEventListener('contextmenu', e => {
    const g = e.target.closest('[data-group]'), l = e.target.closest('.tl-label');
    if (g?.dataset.group) { e.preventDefault(); groupMenu(e, g.dataset.group); }
    else if (l) { e.preventDefault(); targetMenu(e, l.closest('.tl').dataset.id, null); }
  });
  root.addEventListener('keydown', e => {
    if ((e.key === 'Enter' || e.key === ' ') && e.target.matches('.tl-label')) { e.preventDefault(); open(e.target.closest('.tl').dataset.id); }
  });
  const onEscape = e => { if (e.key === 'Escape' && sel && !modalOpen() && !menuOpen()) close(); };
  document.addEventListener('keydown', onEscape);
  dragToReorder(q('[data-rows]'), '.tl', () => !filter);

  const find = q('[data-find] input');
  find.addEventListener('input', () => { filter = find.value.trim(); build(); });
  find.addEventListener('keydown', e => { if (e.key === 'Escape' && find.value) { e.stopPropagation(); find.value = filter = ''; build(); } });
  q('[data-find]').addEventListener('submit', async e => {
    e.preventDefault();
    const text = find.value.trim();
    if (!text) { openAddTargets('single'); return; }
    if (tl.rows.length) { open(tl.rows[0].id); return; }
    try { await addTargets(text); rememberEntry(text); find.value = filter = ''; build(); } catch (err) { errorToast(err); }
  });

  offs.push(on('samples', () => { if (!document.hidden && tl.live()) tl.request('graphs'); }));
  offs.push(on('state', () => { build(); drawPanel(); if (!week) loadWeek(); }));
  for (const k of ['backfill', 'theme', 'conn', 'active', 'targetError']) offs.push(on(k, () => tl.request('graphs')));
  for (const k of ['event', 'events']) offs.push(on(k, drawPanel));
  const tick = setInterval(() => {
    if (document.hidden) return;
    if (tl.live()) tl.request('graphs');
    if (Date.now() - weekAt > 5 * 60e3) loadWeek();
  }, 1000);
  const ro = new ResizeObserver(() => tl.request('graphs'));
  ro.observe(q('.ov-list'));

  build();
  // On a phone the details cover the list, so they only open on a tap.
  if (sel && !isPhone()) drawPanel(); else sel = null;
  loadWeek();
  const ms = tl.spanMs();
  if (ms <= 3 * 3600e3) ensureLive(ms * 1.1).then(() => tl.request('graphs'));

  return { unmount() { offs.forEach(f => f()); clearInterval(tick); ro.disconnect(); tl.destroy(); document.removeEventListener('keydown', onEscape); } };
}
