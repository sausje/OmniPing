// OmniPing in the browser: boots the app, draws the top bar and routes
// between the monitor, target history, alerts and settings pages.

import { S, on, connect, pref, trimBuffers, settings, layout } from './store.js';
import { api } from './api.js';
import { fmtInterval, esc } from './fmt.js';
import { LOGO, icon, el, themeSwitch, toast, chime, unlockAudio, setAlertBadge, setHTML, errorToast, promptDialog, confirmDialog, modalOpen } from './ui.js';
import { refreshPalette } from './graphs.js';
import * as monitor from './monitor.js';
import * as overview from './overview.js';
import * as targetPage from './target.js';
import * as alertsPage from './alerts.js';
import * as settingsPage from './settings.js';
import * as reportPage from './report.js';
import { openAddTargets, addTargets, rememberEntry } from './targets-ui.js';

const INTERVALS = [250, 500, 1000, 2000, 2500, 5000, 10000, 30000, 60000];
const SAMPLES = [5, 10, 20, 30, 60, 100, 300, 600, 3600];
let current = null;
let booted = false;

function route() {
  const parts = location.hash.replace(/^#\/?/, '').split('/');
  return { name: parts[0] || 'monitor', arg: parts[1] ? decodeURIComponent(parts[1]) : '', arg2: parts[2] ? decodeURIComponent(parts[2]) : '' };
}

function render() {
  if (!S.st) return;
  const r = route();
  if (current && current.unmount) current.unmount();
  current = null;
  const app = document.getElementById('app');
  app.innerHTML = '';
  app.classList.toggle('new', layout() === 'new' && r.name !== 'pop');
  if (r.name === 'pop') { current = monitor.mountPop(app, r.arg); return; }
  app.append(topbar(r.name));
  const view = el('<div class="view"></div>');
  app.append(view, tabbar(r.name));
  try {
    if (r.name === 'target') current = targetPage.mount(view, r.arg);
    else if (r.name === 'alerts') current = alertsPage.mount(view, r.arg, r.arg2);
    else if (r.name === 'settings') current = settingsPage.mount(view, r.arg);
    else if (r.name === 'report') current = reportPage.mount(view);
    else if (layout() === 'new') current = overview.mount(view);
    else if (r.name === 'timelines') current = monitor.mount(view, { timelinesOnly: monitor.isPhone() });
    else current = monitor.mount(view, {});
  } catch (err) {
    console.error(err);
    view.innerHTML = `<div class="empty"><h3>This page could not be shown</h3><p>${esc(err.message)}</p></div>`;
  }
  updateTopbar();
}

function selectOptions(values, cur, fmt) {
  const list = values.includes(cur) ? values : [...values, cur].sort((a, b) => a - b);
  return list.map(v => `<option value="${v}" ${v === cur ? 'selected' : ''}>${fmt(v)}</option>`).join('') + '<option value="custom">Custom…</option>';
}

function topbar(page) {
  const s = settings();
  const brand = `<a class="brand" href="#/" title="OmniPing">${LOGO}<span>OmniPing</span></a>`;
  const run = '<button class="btn hide-sm" data-run></button>', live = '<span class="live" data-live-state></span>';
  const link = (href, on, ic, label, title = label, extra = '') => `<a class="navbtn hide-sm ${on ? 'on' : ''}" href="${href}" title="${title}">${icon(ic)}<span class="hide-tb">${label}</span>${extra}</a>`;
  const nav = `${link('#/', ['monitor', 'timelines', 'target'].includes(page), 'chart', 'Monitor')}
    <button class="navbtn" data-add-dialog title="Add targets or scan the network">${icon('radar')}<span class="hide-tb">Add & scan</span></button>
    ${link('#/alerts', page === 'alerts', 'bell', 'Alerts', 'Alerts', '<span class="badge" data-badge hidden></span>')}
    ${link('#/report', page === 'report', 'file', 'Report', 'Report: uptime, loss and outages')}
    ${link('#/settings', page === 'settings', 'gear', 'Settings')}`;
  const update = '<a class="update-pill" href="#/settings/about" data-update hidden></a>';
  const theme = `<span class="hide-sm" style="display:contents">${themeSwitch()}</span>`;
  // The new layout has the same parts in a column on the left.
  const bar = el(`<header class="topbar">${layout() === 'new' ? `${brand}${live}<nav class="rail" aria-label="Pages">${nav}</nav><span class="spacer"></span>${update}${run}${theme}` : `${brand}
    <span class="vsep hide-sm"></span>
    ${run}${live}
    <span class="vsep hide-lg"></span>
    <label class="field hide-lg"><span class="lbl">Ping interval</span>
      <select class="input mono" data-interval style="height:30px">${selectOptions(INTERVALS, s.intervalMs, fmtInterval)}</select></label>
    <label class="field hide-lg"><span class="lbl">Samples to include</span>
      <select class="input mono" data-samples style="height:30px">${selectOptions(SAMPLES, s.samplesToInclude, v => String(v))}</select></label>
    <form class="addbox hide-sm" data-addbox>
      <input class="input" list="op-history" placeholder="IP address or name" title="An IP address or name, then an alias if you like: 192.168.1.20 NAS" aria-label="Enter new target">
      <datalist id="op-history"></datalist>
      <button class="btn primary" title="Add target (Enter)">+</button>
    </form>
    <span class="spacer"></span>
    ${nav}${update}${theme}`}
  </header>`);

  bar.querySelector('[data-run]').addEventListener('click', () => {
    api.put('settings', { running: !settings().running }).catch(errorToast);
  });
  const custom = async (sel, key, title, label, toValue) => {
    if (sel.value !== 'custom') return api.put('settings', { [key]: toValue(sel.value) }).catch(errorToast);
    const v = await promptDialog(title, { label, value: '', ok: 'Set' });
    if (v != null && +v > 0) api.put('settings', { [key]: toValue(v) }).catch(errorToast);
    else sel.value = String(settings()[key]);
  };
  bar.querySelector('[data-add-dialog]').addEventListener('click', () => openAddTargets(S.st.targets.length ? 'single' : 'scan'));
  if (layout() === 'new') return bar;
  const iv = bar.querySelector('[data-interval]');
  iv.addEventListener('change', () => custom(iv, 'intervalMs', 'Custom ping interval', 'Milliseconds between pings to each target (100 or more)', v => Math.round(+v)));
  const sm = bar.querySelector('[data-samples]');
  sm.addEventListener('change', () => custom(sm, 'samplesToInclude', 'Samples to include', 'Number of recent samples the table statistics use', v => Math.round(+v)));
  const form = bar.querySelector('[data-addbox]');
  const input = form.querySelector('input');
  form.querySelector('datalist').innerHTML = pref('history', []).map(h => `<option value="${esc(h)}">`).join('');
  form.addEventListener('submit', async e => {
    e.preventDefault();
    const text = input.value.trim();
    if (!text) { openAddTargets('single'); return; }
    try {
      await addTargets(text);
      rememberEntry(text);
      input.value = '';
    } catch (err) { errorToast(err); }
  });
  return bar;
}

function updateTopbar() {
  if (!S.st) return;
  const s = settings();
  const run = document.querySelector('[data-run]');
  if (run) run.innerHTML = s.running ? '<span class="dot-stop"></span> Stop' : '<span class="dot-play"></span> Start';
  const live = document.querySelector('[data-live-state]');
  if (live) {
    const n = S.st.targets.filter(t => !t.paused).length;
    const [cls, text] = !S.connected ? ['bad', 'Reconnecting…'] : S.st.info.pingerError ? ['bad', 'Pinging unavailable']
      : !s.running ? ['off', 'Stopped'] : ['', `Pinging ${n} target${n === 1 ? '' : 's'}`];
    setHTML(live, `<span class="pulse ${cls}"></span><span class="live-t">${text}</span>`);
    live.title = text;
  }
  const iv = document.querySelector('[data-interval]');
  if (iv && document.activeElement !== iv) iv.innerHTML = selectOptions(INTERVALS, s.intervalMs, fmtInterval);
  const sm = document.querySelector('[data-samples]');
  if (sm && document.activeElement !== sm) sm.innerHTML = selectOptions(SAMPLES, s.samplesToInclude, v => String(v));
  const up = document.querySelector('[data-update]');
  if (up) {
    const u = S.st.info.update;
    up.hidden = !u;
    if (u) { up.textContent = `${u.version} is available`; up.title = `OmniPing ${u.version} is available; you have ${S.st.info.version}`; }
  }
  const n = S.active.length;
  document.querySelectorAll('[data-badge]').forEach(b => { b.hidden = !n; b.textContent = n; });
  setAlertBadge(n);
}

function tabbar(page) {
  const n = S.active.length;
  return el(`<nav class="tabbar" aria-label="Sections" style="grid-template-columns:repeat(${layout() === 'new' ? 4 : 5},1fr)">
    <a href="#/" class="${page === 'monitor' || page === 'target' ? 'on' : ''}">${icon('list')}Targets</a>
    ${layout() === 'new' ? '' : `<a href="#/timelines" class="${page === 'timelines' ? 'on' : ''}">${icon('chart')}Timelines</a>`}
    <a href="#/alerts" class="${page === 'alerts' ? 'on' : ''}">${icon('bell')}Alerts<span class="badge" data-badge ${n ? '' : 'hidden'}>${n}</span></a>
    <a href="#/report" class="${page === 'report' ? 'on' : ''}">${icon('file')}Report</a>
    <a href="#/settings" class="${page === 'settings' ? 'on' : ''}">${icon('gear')}Settings</a>
  </nav>`);
}

// Alerts sent to the "Open OmniPing pages" channel.
on('notify', n => {
  const kind = n.kind === 'end' || n.kind === 'ok' ? 'good' : n.kind === 'test' ? 'info' : 'bad';
  toast(n.title, n.body, {
    kind, timeout: kind === 'bad' ? 30000 : 9000,
    onClick: n.target ? () => { location.hash = '#/target/' + n.target; } : null,
  });
  if (n.sound && pref('sound', true)) chime(n.kind);
  if (pref('desktop', false) && 'Notification' in window && Notification.permission === 'granted' && document.hidden) {
    try { new Notification(n.title, { body: n.body, tag: (n.target || 'omniping') + n.kind, icon: 'favicon.svg' }); } catch { /* not allowed here */ }
  }
});

on('state', () => {
  if (!booted) { booted = true; render(); return; }
  updateTopbar();
});
on('layout', render);
on('active', updateTopbar);
on('info', updateTopbar);
on('conn', updateTopbar);
on('theme', () => { refreshPalette(); });
// Leaving a page with changes that aren't saved asks first.
let asking = false;
window.addEventListener('hashchange', async e => {
  if (!current?.unsaved?.()) { render(); return; }
  history.replaceState(null, '', e.oldURL);
  if (asking) return;
  asking = true;
  const go = await confirmDialog('Discard your changes?', { title: 'Not saved yet', ok: 'Discard', danger: true });
  asking = false;
  if (!go) return;
  current.unsaved = null;
  if (location.href === e.newURL) render(); else location.href = e.newURL;
});
window.addEventListener('beforeunload', e => { if (current?.unsaved?.()) e.preventDefault(); });
on('updated', v => {
  if (!modalOpen() && !current?.unsaved?.()) { location.reload(); return; }
  toast(`OmniPing was updated to ${v}`, 'Click here to load the new page.', { timeout: 0, onClick: () => location.reload() });
});
let wasPhone = monitor.isPhone();
window.addEventListener('resize', () => {
  if (monitor.isPhone() !== wasPhone) { wasPhone = monitor.isPhone(); render(); }
});
setInterval(trimBuffers, 60e3);

unlockAudio();
connect();
