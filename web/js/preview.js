// Under a rule's conditions: what it would have done over the last 7 days.

import { S, on } from './store.js';
import { api } from './api.js';
import { setup, pal, ticks, tickLabel } from './graphs.js';
import { fmtDuration, fmtWhen, esc } from './fmt.js';

export function rulePreview() {
  let box = null, asked = '', result = null, timer = 0, turn = 0;

  /** Show the preview of rule in node; asks the server when the rule changed. */
  function show(node, rule) {
    box = node;
    const { scope, conds, match, together, id } = rule;
    const key = JSON.stringify([scope, conds, match, together]);
    if (key === asked) { draw(); return; }
    asked = key;
    const mine = ++turn;
    draw(true);
    clearTimeout(timer);
    timer = setTimeout(async () => {
      let res;
      try { res = await api.post('rules/preview', { id, name: rule.name, scope, conds, match, together }); } catch (err) { res = { error: err.message }; }
      if (mine !== turn) return; // edited again meanwhile
      result = res;
      draw();
    }, result ? 500 : 0);
  }

  function draw(busy = false) {
    if (!box || !box.isConnected) return;
    const p = result;
    if (!p || p.error) { box.innerHTML = `<div class="sec-h"><h3>The last 7 days</h3><span class="muted">${p?.error ? esc(p.error) : 'Going through the measurements…'}</span></div>`; return; }
    const n = p.count, per = {};
    for (const f of p.fires) if (!f.held && f.target) per[f.target] = (per[f.target] || 0) + 1;
    const top = Object.entries(per).sort((a, b) => b[1] - a[1]);
    const name = id => S.byId.get(id)?.name || '?';
    const say = n === 0 ? 'This rule would not have fired.' : `This rule would have fired ${n === 1 ? 'once' : n + ' times'}.`;
    const last = p.fires.filter(f => !f.held).at(-1);
    const more = [
      top.length > 1 || (top.length && n > 1) ? `Most: ${top.slice(0, 3).map(([id, k]) => `${name(id)} ${k}×`).join(', ')}.` : '',
      last ? `Last: ${last.target ? name(last.target) + ', ' : ''}${fmtWhen(last.start)}, ${last.end ? 'for ' + fmtDuration(last.end - last.start) : 'still going on'}.` : '',
      p.held ? `${p.held} more would have been held back by an outage rule.` : '',
      n > 50 ? 'That is a lot of messages: a higher percentage or more samples makes it calmer.' : '',
      p.skipped ? 'Address changes can’t be shown here.' : '',
    ].filter(Boolean).join(' ');
    box.innerHTML = `<div class="sec-h"><h3>The last 7 days</h3><b data-say>${say}</b>${busy ? '<span class="muted">Working it out again…</span>' : ''}</div>
      <div class="pv-b ${busy ? 'busy' : ''}"><canvas></canvas>${more ? `<p class="muted">${esc(more)}</p>` : ''}</div>`;
    strip(box.querySelector('canvas'), p);
  }

  function strip(cv, p) {
    const { c, W, H } = setup(cv), col = pal();
    if (!W) return;
    const X = t => (t - p.from) / (p.to - p.from) * W, base = H - 17;
    c.fillStyle = col.line; c.fillRect(0, base, W, 1);
    c.font = `10.5px ${col.mono}`; c.textBaseline = 'middle'; c.textAlign = 'left'; c.fillStyle = col.dim;
    for (const t of ticks(p.from, p.to, 86400e3)) { c.fillRect(Math.round(X(t)), base, 1, 5); const l = tickLabel(t, 86400e3).split(' ')[0]; if (X(t) + 30 < W) c.fillText(l, X(t) + 4, H - 6); }
    for (const f of p.fires) {
      c.fillStyle = f.held ? col.dim : col.loss; c.globalAlpha = f.held ? .5 : .85;
      const h = f.held ? base * .4 : base - 3;
      c.fillRect(X(f.start), base - h, Math.max(2, X(f.end || p.to) - X(f.start)), h);
    }
    c.globalAlpha = 1;
  }

  const off = [on('theme', () => draw())];
  const ro = new ResizeObserver(() => { const cv = box?.querySelector('canvas'); if (cv && result && !result.error) strip(cv, result); });
  ro.observe(document.body);
  return { show, stop() { turn = -1; clearTimeout(timer); off.forEach(f => f()); ro.disconnect(); } };
}
