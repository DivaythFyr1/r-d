'use strict';
(() => {
  const token = document.querySelector('meta[name=recu-token]').content;
  const $ = (id) => document.getElementById(id);

  const STATUS = { idle: 'Bereit', queued: 'Wartet', running: 'Läuft', stopped: 'Gestoppt', done: 'Fertig', failed: 'Fehler' };
  const STAGE = { queued: 'Startet …', page: 'Seite wird geladen', playlist: 'Playlist wird geladen', download: 'Lädt herunter', complete: 'Fertig' };
  const ERRORS = {
    login: 'Nicht eingeloggt. Bitte einen neuen Cookie in den Einstellungen eintragen.',
    limit: 'Tageslimit der Seite erreicht.',
    cloudflare: 'Von Cloudflare blockiert. Cookie und User-Agent prüfen.',
  };

  let view = null;       // last state from the server
  let logNext = 0;
  const rows = new Map(); // url -> {el, refs}

  // ---- helpers ----
  function fmtBytes(n) {
    if (!n || n < 1) return '0 B';
    const u = ['B', 'KB', 'MB', 'GB', 'TB'];
    let i = 0;
    while (n >= 1000 && i < u.length - 1) { n /= 1000; i++; }
    return (n >= 100 || i === 0 ? n.toFixed(0) : n.toFixed(1)) + ' ' + u[i];
  }
  function fmtDuration(s) {
    s = Math.round(s);
    if (!isFinite(s) || s < 0) return '–';
    const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), r = s % 60;
    if (h) return `${h} Std ${m} Min`;
    if (m) return `${m} Min ${r} s`;
    return `${r} s`;
  }
  let toastTimer;
  function toast(text) {
    const t = $('toast');
    t.textContent = text; t.hidden = false;
    clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { t.hidden = true; }, 5000);
  }

  async function api(path, body) {
    const opts = { headers: { 'X-Recu-Token': token } };
    if (body !== undefined) { opts.method = 'POST'; opts.body = JSON.stringify(body); }
    const res = await fetch(path, opts);
    let data = null;
    try { data = await res.json(); } catch (_) { /* no body */ }
    if (!res.ok) throw new Error((data && data.error) || `Fehler ${res.status}`);
    return data;
  }
  // runs an action, shows errors as toast and refreshes right away
  async function act(path, body) {
    try { const r = await api(path, body); await refresh(); return r; }
    catch (e) { toast(e.message); await refresh().catch(() => {}); return null; }
  }

  // ---- rendering ----
  function render() {
    if (!view) return;
    const s = view.summary;
    $('stats').replaceChildren(...[
      s.running && ['run', `${s.running} läuft`],
      s.queued && ['', `${s.queued} wartet`],
      s.idle && ['', `${s.idle} bereit`],
      s.stopped && ['', `${s.stopped} gestoppt`],
      s.done && ['ok', `${s.done} fertig`],
      s.failed && ['bad', `${s.failed} Fehler`],
      s.running && ['run', `${fmtBytes(s.speed)}/s gesamt`],
    ].filter(Boolean).map(([cls, text]) => {
      const c = document.createElement('span');
      c.className = 'chip ' + cls; c.textContent = text; return c;
    }));
    const shown = pending || view.settings;
    $('parallelVideos').textContent = shown.parallelVideos;
    $('parallelSegments').textContent = shown.parallelSegments;
    $('banner').hidden = view.ready;
    $('count').textContent = s.total ? `(${s.total})` : '';
    $('empty').hidden = s.total > 0;
    $('startAll').disabled = s.total === 0;
    $('stopAll').disabled = s.running + s.queued === 0;
    $('clearDone').disabled = s.done === 0;

    const seen = new Set();
    let prev = null;
    for (const it of view.items) {
      seen.add(it.url);
      let row = rows.get(it.url);
      if (!row) { row = createRow(it.url); rows.set(it.url, row); }
      updateRow(row, it);
      // keep the order of the server
      const expected = prev ? prev.el.nextSibling : $('list').firstChild;
      if (row.el !== expected) $('list').insertBefore(row.el, expected);
      prev = row;
    }
    for (const [url, row] of rows) {
      if (!seen.has(url)) { row.el.remove(); rows.delete(url); }
    }
  }

  function el(tag, cls, text) {
    const e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }

  function createRow(url) {
    const r = { url };
    r.el = el('article', 'item');
    const top = el('div', 'item-top');
    r.dot = el('span', 'dot');
    r.name = el('span', 'name');
    r.name.title = url;
    r.badge = el('span', 'badge');
    const actions = el('div', 'actions');
    r.start = el('button', 'icon', '▶');
    r.stop = el('button', 'icon', '■');
    r.remove = el('button', 'icon', '✕');
    for (const b of [r.start, r.stop, r.remove]) b.type = 'button';
    r.start.addEventListener('click', () => act('/api/start', { urls: [url] }));
    r.stop.addEventListener('click', () => act('/api/stop', { urls: [url] }));
    r.remove.addEventListener('click', () => act('/api/remove', { urls: [url] }));
    actions.append(r.start, r.stop, r.remove);
    top.append(r.dot, r.name, r.badge, actions);
    const bar = el('div', 'bar');
    bar.setAttribute('role', 'progressbar');
    bar.setAttribute('aria-valuemin', '0'); bar.setAttribute('aria-valuemax', '100');
    r.bar = bar; r.fill = el('span'); bar.append(r.fill);
    r.meta = el('div', 'meta');
    r.err = el('div', 'err');
    r.el.append(top, bar, r.meta, r.err);
    return r;
  }

  function updateRow(r, it) {
    r.el.className = 'item ' + it.status;
    r.name.textContent = it.name;
    r.badge.textContent = it.status === 'running' ? (STAGE[it.stage] || STATUS.running) : STATUS[it.status];
    const pct = Math.max(0, Math.min(100, it.percent || 0));
    r.fill.style.width = pct + '%';
    r.bar.setAttribute('aria-valuenow', Math.round(pct));
    r.bar.setAttribute('aria-label', it.name);
    r.start.hidden = !(it.status === 'idle' || it.status === 'stopped' || it.status === 'failed');
    r.stop.hidden = !(it.status === 'running' || it.status === 'queued');
    r.start.title = it.status === 'idle' ? 'Starten' : 'Fortsetzen';
    r.start.setAttribute('aria-label', `${r.start.title}: ${it.name}`);
    r.stop.title = 'Stoppen (kann später fortgesetzt werden)';
    r.stop.setAttribute('aria-label', `Stoppen: ${it.name}`);
    r.remove.title = 'Aus der Liste entfernen';
    r.remove.setAttribute('aria-label', `Entfernen: ${it.name}`);

    const parts = [];
    if (it.status === 'running' && it.stage === 'download') {
      parts.push(`${pct.toFixed(1)} %`);
      parts.push(`${fmtBytes(it.speed)}/s`);
      if (it.segDone > 0) parts.push(`noch ${fmtDuration(it.etaSec)}`);
    } else if (it.status === 'done') {
      parts.push('100 %');
    } else if (it.offset > 0 && it.status !== 'queued') {
      parts.push(`setzt bei Segment ${it.offset} fort`);
    }
    if (it.segTotal > 0 && (it.status === 'running' || it.bytes > 0)) {
      parts.push(`Segment ${it.segDone}/${it.segTotal}`);
    }
    if (it.bytes > 0) parts.push(fmtBytes(it.bytes));
    if (it.status === 'running') parts.push(`seit ${fmtDuration(it.elapsedSec)}`);
    r.meta.replaceChildren(...parts.map((p) => el('span', '', p)));

    let err = '';
    if (it.status === 'failed' || (it.errKind && it.errKind !== 'aborted' && it.status !== 'done')) {
      err = ERRORS[it.errKind] || it.error || '';
    }
    r.err.textContent = err;
    r.err.hidden = !err;
  }

  function appendLog(lines) {
    if (!lines || !lines.length) return;
    const pre = $('log');
    const atEnd = pre.scrollHeight - pre.scrollTop - pre.clientHeight < 40;
    pre.append(document.createTextNode(lines.map((l) => `${l.time}  ${l.text}\n`).join('')));
    if (atEnd) pre.scrollTop = pre.scrollHeight;
  }

  // ---- polling ----
  async function refresh() {
    const data = await api(`/api/state?log=${logNext}`);
    view = data;
    logNext = data.logNext;
    render();
    appendLog(data.log);
  }
  let pollTimer;
  async function poll() {
    try { await refresh(); } catch (e) { /* server briefly unreachable */ }
    const busy = view && (view.summary.running + view.summary.queued) > 0;
    pollTimer = setTimeout(poll, document.hidden ? 5000 : busy ? 700 : 2000);
  }

  // ---- actions ----
  async function addLinks() {
    const text = $('links').value;
    if (!text.trim()) { $('sideMsg').textContent = 'Bitte zuerst Links einfügen.'; return; }
    try {
      const r = await api('/api/links', { text, startNow: $('startNow').checked });
      $('sideMsg').textContent = summarizeAdd(r);
      if (!r.skipped.length) $('links').value = '';
      else $('links').value = r.skipped.filter((s) => s.reason !== 'bereits in der Liste').map((s) => s.url).join('\n');
      await refresh();
    } catch (e) { $('sideMsg').textContent = e.message; }
  }
  function summarizeAdd(r) {
    const lines = [];
    if (r.added.length) lines.push(`${r.added.length} Link(s) hinzugefügt.`);
    for (const s of r.skipped) lines.push(`Übersprungen: ${s.url.length > 60 ? s.url.slice(0, 57) + '…' : s.url} (${s.reason})`);
    return lines.join('\n') || 'Nichts hinzugefügt.';
  }
  async function collect() {
    const url = $('pageUrl').value.trim();
    if (!url) { $('sideMsg').textContent = 'Bitte eine Profilseite eintragen.'; return; }
    $('collect').disabled = true; $('sideMsg').textContent = 'Seite wird gelesen …';
    try {
      const r = await api('/api/collect', { url, startNow: $('startNow').checked });
      $('sideMsg').textContent = summarizeAdd(r);
      await refresh();
    } catch (e) { $('sideMsg').textContent = e.message; }
    finally { $('collect').disabled = false; }
  }

  // steppers apply immediately; the other settings stay as they are on the server
  const limits = { parallelVideos: [1, 8], parallelSegments: [1, 16] };
  let stepTimer;
  let pending = null; // settings changed by the steppers, not yet saved. Polling must not overwrite them.
  function step(field, delta) {
    if (!view) return;
    const base = pending || { ...view.settings };
    const [min, max] = limits[field];
    const v = Math.max(min, Math.min(max, base[field] + delta));
    if (v === base[field]) return;
    pending = { ...base, [field]: v };
    $('parallelVideos').textContent = pending.parallelVideos;
    $('parallelSegments').textContent = pending.parallelSegments;
    clearTimeout(stepTimer);
    stepTimer = setTimeout(async () => {
      const body = pending;
      try { await api('/api/settings', body); } catch (e) { toast(e.message); }
      pending = null;
      await refresh().catch(() => {});
    }, 250);
  }

  // ---- settings dialog ----
  function openSettings() {
    if (!view) return;
    const s = view.settings;
    $('sCookie').value = s.cookie; $('sAgent').value = s.userAgent;
    $('sRes').value = s.maxResolution || ''; $('sVideos').value = s.parallelVideos;
    $('sSegments').value = s.parallelSegments; $('sFolder').value = s.folder;
    $('sCookie').type = 'password'; $('showCookie').textContent = 'Anzeigen';
    $('settingsMsg').textContent = '';
    $('settings').showModal();
    (s.cookie ? $('sFolder') : $('sCookie')).focus();
  }
  async function saveSettings(ev) {
    ev.preventDefault();
    const body = {
      cookie: $('sCookie').value, userAgent: $('sAgent').value,
      maxResolution: parseInt($('sRes').value || '0', 10) || 0,
      parallelVideos: parseInt($('sVideos').value, 10), parallelSegments: parseInt($('sSegments').value, 10),
      folder: $('sFolder').value,
    };
    try {
      await api('/api/settings', body);
      $('settings').close();
      await refresh();
      toast('Einstellungen gespeichert');
    } catch (e) { $('settingsMsg').textContent = e.message; }
  }

  // ---- wiring ----
  document.querySelectorAll('.step').forEach((b) =>
    b.addEventListener('click', () => step(b.dataset.field, parseInt(b.dataset.delta, 10))));
  $('startAll').addEventListener('click', () => act('/api/start', { urls: [] }));
  $('stopAll').addEventListener('click', () => act('/api/stop', { urls: [] }));
  $('clearDone').addEventListener('click', () => act('/api/clear-done', {}));
  $('addLinks').addEventListener('click', addLinks);
  $('collect').addEventListener('click', collect);
  $('pageUrl').addEventListener('keydown', (e) => { if (e.key === 'Enter') collect(); });
  $('openSettings').addEventListener('click', openSettings);
  $('bannerSettings').addEventListener('click', openSettings);
  $('cancelSettings').addEventListener('click', () => $('settings').close());
  $('settingsForm').addEventListener('submit', saveSettings);
  $('showCookie').addEventListener('click', () => {
    const f = $('sCookie'); const show = f.type === 'password';
    f.type = show ? 'text' : 'password';
    $('showCookie').textContent = show ? 'Verbergen' : 'Anzeigen';
  });
  document.addEventListener('visibilitychange', () => { if (!document.hidden) { clearTimeout(pollTimer); poll(); } });
  poll();
})();
