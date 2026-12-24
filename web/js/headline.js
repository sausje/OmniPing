// The sentence that says how the network is doing, for both layouts.

import { S, series, settings, lastStats, now, offRanges } from './store.js';
import { fmtTime, fmtDuration, fmtInterval, fmtWhen } from './fmt.js';

const DOWN_PINGS = 5, DOWN_MS = 4000; // this much without a reply before a host "isn't answering"

/** "A", "A and B", "A, B and C", "A, B, C and 4 more" */
export function names(list) {
  const n = list.map(t => t.name);
  if (n.length > 4) return `${n.slice(0, 3).join(', ')} and ${n.length - 3} more`;
  return n.length < 2 ? n.join('') : `${n.slice(0, -1).join(', ')} and ${n.at(-1)}`;
}

/** Since when a host has not replied: { at, pings, open }, or null when its
 * last ping was answered. open: it began before what this page has loaded. */
function silentSince(id) {
  const s = series(id);
  let i = s.length;
  while (i > 0 && s.r[i - 1] < 0) i--;
  return i === s.length ? null : { at: s.t[i], pings: s.length - i, open: i === 0 };
}

const others = n => n === 0 ? '' : n === 1 ? ' The other one answers.' : ` The other ${n} answer.`;
const hosts = n => `${n} host${n === 1 ? '' : 's'}`;

/** How things are right now: { level, title, sub, target }. */
export function liveHeadline() {
  const st = settings(), all = S.st.targets, t1 = now();
  if (!all.length) return { level: 'none', title: 'Nothing to ping yet', sub: 'Add an address or a name, or scan your network.' };
  if (!S.connected) return { level: 'none', title: 'Not connected', sub: 'Trying to reach OmniPing again. What you see here is from before.' };
  if (!st.running) return { level: 'none', title: 'Pinging is stopped', sub: 'History is kept. Press Start to go on.' };
  const run = all.filter(t => !t.paused && !offRanges(t, t1 - 1, t1).length);
  if (!run.length) return { level: 'none', title: 'Nothing is being pinged', sub: 'Every host is paused or expected to be off.' };

  const down = [], lossy = [];
  for (const t of run) {
    const q = silentSince(t.id);
    if (q && q.pings >= DOWN_PINGS && t1 - q.at >= DOWN_MS) { down.push({ t, ...q }); continue; }
    const s = lastStats(t.id, 30);
    if (s.n >= 10 && s.loss >= 20) lossy.push({ t, loss: s.loss });
  }
  if (down.length) {
    const ts = down.map(d => d.t), alert = d => S.active.find(a => a.target === d.t.id || a.targets?.includes(d.t.id));
    // The page may have been opened after it began; then the alert knows better.
    const start = d => d.open && alert(d) ? alert(d).since : d.at;
    const first = down.reduce((a, b) => start(b) < start(a) ? b : a), since = start(first);
    const open = first.open && !alert(first);
    const when = `${open ? 'Since before' : 'Since'} ${fmtTime(since, false)}, ${fmtDuration(t1 - since)}${open ? ' or longer' : ''}.`;
    const rest = others(run.length - down.length);
    const together = S.active.find(a => !a.target);
    const group = ts[0].group && ts.length > 1 && ts.every(t => t.group === ts[0].group) && run.filter(t => t.group === ts[0].group).length === ts.length ? ts[0].group : '';
    let title;
    if (together) title = together.ruleName;
    else if (ts.length === run.length && ts.length > 1) return { level: 'bad', title: 'Nothing answers', sub: `${when} When every host is silent, look at OmniPing’s own connection first.` };
    else if (group) title = `Nothing in ${group} answers`;
    else title = ts.length > 3 ? `${ts.length} hosts aren’t answering` : `${names(ts)} ${ts.length > 1 ? 'aren’t' : 'isn’t'} answering`;
    return { level: 'bad', title, sub: `${when}${ts.length > 1 && (together || group || ts.length > 3) ? ` ${names(ts)}.` : ''}${rest}`, target: ts.length === 1 ? ts[0].id : '' };
  }
  if (lossy.length) {
    lossy.sort((a, b) => b.loss - a.loss);
    const ts = lossy.map(x => x.t);
    return { level: 'warn', title: ts.length > 3 ? `${ts.length} hosts are losing pings` : `${names(ts)} ${ts.length > 1 ? 'are' : 'is'} losing pings`,
      sub: `${Math.round(lossy[0].loss)}% of the last 30${ts.length > 1 ? `, for ${ts[0].name}` : ''}.${others(run.length - ts.length)}`, target: ts.length === 1 ? ts[0].id : '' };
  }
  const act = S.active.find(a => run.some(t => t.id === a.target));
  if (act) return { level: 'warn', title: `${S.byId.get(act.target).name}: ${(act.reason || act.ruleName).split(',')[0]}`, sub: `Since ${fmtTime(act.since, false)}, ${fmtDuration(t1 - act.since)}.`, target: act.target };
  const waiting = run.filter(t => !series(t.id).length);
  if (waiting.length === run.length) return { level: 'none', title: 'Waiting for the first replies', sub: '' };
  const last = S.events.find(e => e.kind === 'start');
  return { level: 'good', title: 'Everything answers', sub: `${hosts(run.length)}, pinged every ${fmtInterval(st.intervalMs)}.${last ? ` Last alert: ${last.title} (${fmtWhen(last.t, t1)}).` : ''}` };
}

/** How things were between from and to. rows: [{ t, loss }] over that time. */
export function pastHeadline(from, to, rows) {
  const lossy = rows.filter(r => r.loss >= 1).sort((a, b) => b.loss - a.loss);
  const seen = rows.filter(r => r.loss != null);
  if (!seen.length) return { level: 'none', title: 'No measurements here', sub: '' };
  const together = S.events.find(e => e.kind === 'start' && !e.target && e.t >= from && e.t <= to);
  const most = lossy.length ? `Most: ${lossy.slice(0, 3).map(r => `${r.t.name} ${Math.round(r.loss)}%`).join(', ')}.` : '';
  if (together) return { level: 'bad', title: `${together.ruleName} at ${fmtTime(together.t, false)}`, sub: most };
  if (!lossy.length) return { level: 'good', title: 'Everything answered', sub: rows.some(r => r.loss > 0) ? 'Less than 1% was lost.' : 'Not a single ping was lost.' };
  return { level: lossy[0].loss >= 20 ? 'bad' : 'warn', title: lossy.length > 3 ? `${lossy.length} hosts lost pings` : `${names(lossy.map(r => r.t))} lost pings`, sub: most };
}
