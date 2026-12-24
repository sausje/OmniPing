// Incidents: what went wrong lately, one line per problem, with the hosts it
// hit, where it was and who got a message. The server works them out from the
// measurements (incidents.go), so they are there without any alert rule too.

import { S, on, pref, setPref, now, layout } from './store.js';
import { api } from './api.js';
import { setup, pal, ticks, tickLabel, tickStep } from './graphs.js';
import { fmtTime, fmtDate, fmtDateTime, fmtDuration, fmtWeekday, esc } from './fmt.js';
import { icon, setHTML } from './ui.js';
import { openPeriodDetail } from './lossdetail.js';
import { traceBlock } from './alerts.js';
import { showMoment } from './overview.js';

const DAYS = [[1, '24 hours'], [7, '7 days'], [30, '30 days']];
const DAY = 86400e3;

export function mount(root) {
  const offs = [];
  let days = pref('incidentDays', 7), data = null, error = '', turn = 0, hot = -1;

  root.innerHTML = `<div class="page-scroll"><div class="page inc-page">
    <div class="inc-top"><div><h1 data-title>Incidents</h1><p class="muted" data-sum></p></div>
      <div class="seg" role="group" aria-label="Period">${DAYS.map(([d, l]) => `<button data-days="${d}">${l}</button>`).join('')}</div>
      <a class="btn" href="#/report">${icon('file')} Make a report</a></div>
    <canvas class="inc-strip" data-strip role="img" aria-label="When the incidents were; the higher the mark, the more hosts"></canvas>
    <div data-list></div></div></div>`;
  const q = s => root.querySelector(s);
  const strip = q('[data-strip]');

  async function load() {
    const mine = ++turn;
    try {
      const res = await api.get('incidents?days=' + days);
      if (mine !== turn) return;
      data = res; error = '';
    } catch (err) { if (mine !== turn) return; error = err.message; }
    draw();
  }

  const dayOf = t => new Date(t).toDateString() === new Date(now()).toDateString() ? 'Today' : now() - t < 6 * DAY ? fmtWeekday(t) : fmtDate(t);
  const lasted = x => x.ongoing ? x.down + Math.max(0, now() - data.to) : x.down;

  function row(x, i) {
    const total = Math.max(x.of, x.hosts.length);
    const others = x.hosts.length > 1 ? x.hosts.slice(0, 6).map(h => h.name).join(', ') + (x.hosts.length > 6 ? ` and ${x.hosts.length - 6} more` : '') : '';
    const times = x.times > 1 ? `${x.times} times between ${fmtTime(x.start, false)} and ${x.ongoing ? 'now' : fmtTime(x.end, false)}.` : '';
    const sent = x.sent.map(d => `<span class="${d.state}" title="${esc(d.err || '')}">${esc(d.name)} ${d.state === 'ok' ? '✓' : d.state === 'failed' ? '✗' : '↻'}</span>`).join('');
    const quiet = x.alerts ? (x.held && x.held === x.alerts ? 'Held back by an outage rule' : '') : 'No rule noticed this';
    return `<article class="inc ${x.ongoing ? 'on' : ''}" data-i="${i}">
      <div class="inc-when"><span>${esc(dayOf(x.start))}</span><b class="mono">${esc(fmtTime(x.start, false))}</b></div>
      <div class="inc-what"><h2><button type="button" data-open="${i}">${esc(x.title)}</button></h2>
        ${x.why || times ? `<p>${esc([x.why, times].filter(Boolean).join(' '))}</p>` : ''}
        ${others ? `<p class="muted">${esc(others)}</p>` : ''}
        ${total > 1 && x.kind === 'down' ? `<div class="inc-hosts" title="${x.hosts.length} of ${total} hosts">${Array.from({ length: Math.min(total, 40) }, (_, k) => `<i class="${k < Math.ceil(x.hosts.length / total * Math.min(total, 40)) ? 'hit' : ''}"></i>`).join('')}</div>` : ''}
        ${x.trace ? traceBlock({ ...x.trace, text: 'Traceroute at that moment' }) : ''}
        <div class="sent">${sent}${!sent && quiet ? `<span class="held">${quiet}</span>` : ''}</div></div>
      <div class="inc-long"><b class="mono" data-long="${i}"></b>${x.kind === 'ipchange' ? '' : `<span class="muted">${x.ongoing ? 'and counting' : x.times > 1 ? 'in total' : ''}</span>`}
        ${layout() === 'new' ? `<button type="button" class="btn sm" data-show="${i}">Show on the monitor</button>` : ''}</div></article>`;
  }

  function draw() {
    root.querySelectorAll('[data-days]').forEach(b => { const x = +b.dataset.days === days; b.classList.toggle('on', x); b.setAttribute('aria-pressed', x); });
    const list = q('[data-list]');
    if (!data) { setHTML(list, `<div class="empty"><p>${error ? esc(error) : 'Going through the measurements…'}</p></div>`); return; }
    const all = data.incidents, on = all.filter(x => x.ongoing), span = DAYS.find(([d]) => d === days)?.[1] || `${days} days`;
    q('[data-title]').textContent = !all.length ? `No incidents in the last ${span}` : `${all.length} incident${all.length === 1 ? '' : 's'} in the last ${span}`;
    const wide = all.filter(x => x.kind === 'down' && x.hosts.length > 1), longest = wide.reduce((a, b) => b.down > (a?.down || 0) ? b : a, null);
    q('[data-sum]').textContent = !all.length ? 'No host was silent for 10 seconds or more, and no alert fired.'
      : [on.length ? `${on.length} going on now.` : '', longest ? `Longest with several hosts: ${fmtDuration(longest.down)}, ${fmtDateTime(longest.start, false)}.` : 'Each hit a single host.'].filter(Boolean).join(' ');
    setHTML(list, all.map(row).join(''));
    tick();
    drawStrip();
  }

  // The durations of what is still going on count along.
  function tick() {
    if (!data) return;
    for (const b of root.querySelectorAll('[data-long]')) {
      const x = data.incidents[b.dataset.long];
      b.textContent = x.kind === 'ipchange' || !lasted(x) ? '' : fmtDuration(lasted(x));
    }
  }

  function drawStrip() {
    const { c, W, H } = setup(strip), p = pal();
    if (!W || !data) return;
    const t1 = data.to, t0 = data.from, X = t => (t - t0) / (t1 - t0) * W, base = H - 18;
    c.fillStyle = p.line; c.fillRect(0, base, W, 1);
    c.font = `10.5px ${p.mono}`; c.textBaseline = 'middle'; c.textAlign = 'left'; c.fillStyle = p.dim;
    const step = tickStep(t1 - t0, W, days > 7 ? 70 : 60);
    for (const t of ticks(t0, t1, step)) {
      const lab = tickLabel(t, step);
      c.fillRect(Math.round(X(t)), base, 1, 5);
      if (X(t) + c.measureText(lab).width + 5 < W) c.fillText(lab, X(t) + 4, H - 6);
    }
    data.incidents.forEach((x, i) => {
      if (x.kind === 'ipchange') return;
      const h = 8 + x.hosts.length / Math.max(1, x.of) * (base - 10);
      c.globalAlpha = hot < 0 || hot === i ? 1 : .25;
      c.fillStyle = x.kind === 'down' ? p.loss : p.warn;
      c.fillRect(X(x.start), base - h, Math.max(3, X(x.ongoing ? t1 : x.end) - X(x.start)), h);
    });
    c.globalAlpha = 1;
  }

  root.addEventListener('click', e => {
    const d = e.target.closest('[data-days]'), o = e.target.closest('[data-open]'), s = e.target.closest('[data-show]');
    if (d) { days = +d.dataset.days; setPref('incidentDays', days); data = null; draw(); load(); return; }
    const x = data?.incidents[(o || s)?.dataset[o ? 'open' : 'show']];
    if (!x) return;
    const id = x.hosts.find(h => S.byId.has(h.id))?.id;
    if (!id) return; // the host was deleted since
    if (s) { showMoment(x.start, x.ongoing ? now() : x.end, x.ongoing, x.hosts.length === 1 ? id : null); location.hash = '#/'; }
    else openPeriodDetail(id, x.start, x.ongoing ? now() : Math.max(x.end, x.start + 1000));
  });
  root.addEventListener('pointerover', e => {
    const i = +(e.target.closest('[data-i]')?.dataset.i ?? -1);
    if (i !== hot) { hot = i; drawStrip(); }
  });

  let wait = 0;
  offs.push(on('event', () => { clearTimeout(wait); wait = setTimeout(load, 2000); }));
  offs.push(on('theme', drawStrip));
  const each = setInterval(() => { if (!document.hidden) tick(); }, 1000);
  const again = setInterval(() => { if (!document.hidden) load(); }, 60e3);
  const ro = new ResizeObserver(drawStrip);
  ro.observe(strip);
  draw();
  load();
  return { unmount() { offs.forEach(f => f()); clearInterval(each); clearInterval(again); clearTimeout(wait); ro.disconnect(); turn = -1; } };
}
