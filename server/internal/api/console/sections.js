// Console operational sections (#200): Dashboard, Solutions, Backups,
// Configuration, Access paths, and Logs & audit.

import { api, saveClientFile } from './api.js';
import { el, clear, field, notice, formatDate, openDialog, confirmDialog } from './dom.js';

function page(main, title, ...content) {
  clear(main).append(el('h1', { text: title }), ...content.filter(Boolean));
  document.title = `${title} - File4Base Server Console`;
  main.focus();
}

function messages() {
  const box = el('div', { class: 'messages', attrs: { 'aria-live': 'polite' } });
  return {
    node: box,
    clear: () => clear(box),
    show: (kind, text) => clear(box).append(notice(kind, text)),
    error: (err) => clear(box).append(notice('error', err.message || String(err))),
  };
}

async function busy(button, fn) {
  const was = button.disabled;
  button.disabled = true;
  try {
    return await fn();
  } finally {
    button.disabled = was;
  }
}

function formatDuration(seconds) {
  const total = Math.max(0, Number(seconds) || 0);
  const d = Math.floor(total / 86400);
  const h = Math.floor((total % 86400) / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = Math.floor(total % 60);
  if (d > 0) return `${d}d ${h}h ${m}m`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

function formatBytes(bytes) {
  const n = Number(bytes) || 0;
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  if (n < 1024 * 1024 * 1024) return `${(n / (1024 * 1024)).toFixed(1)} MiB`;
  return `${(n / (1024 * 1024 * 1024)).toFixed(2)} GiB`;
}

function classifyClientType(s) {
  if (s.kind === 'console') return 'Console';
  if (s.kind === 'data_api' || s.web_container === 'fmi-data-api') return 'Data API';
  const ua = s.user_agent || '';
  if (/(iPhone|iPad|iPod|Android)/i.test(ua)) return 'Mobile';
  if (s.web_container === 'desktop-native') return 'Desktop';
  if ((s.web_container && s.web_container !== 'direct-api') || /Mozilla\//i.test(ua)) return 'Web Client';
  return 'Direct API';
}

function statusBadgeFor(status) {
  const s = (status || '').toLowerCase();
  if (s === 'success' || s === 'completed' || s === 'open' || s === 'connected' || s === 'enabled' || s === 'ok') {
    return el('span', { class: 'badge badge-on', text: status });
  }
  if (s === 'warning' || s === 'skipped' || s === 'running' || s === 'queued' || s === 'degraded') {
    return el('span', { class: 'badge badge-warn', text: status });
  }
  if (s === 'error' || s === 'failure' || s === 'failed' || s === 'refused') {
    return el('span', { class: 'badge badge-danger', text: status });
  }
  return el('span', { class: 'badge badge-off', text: status || 'off' });
}

function subnav(tabs, activeId, onSelect) {
  return el('nav', { class: 'subnav', attrs: { 'aria-label': 'Section tabs' } },
    tabs.map((t) => el('button', {
      type: 'button',
      class: t.id === activeId ? 'subnav-btn active' : 'subnav-btn',
      attrs: { 'aria-current': t.id === activeId ? 'page' : null },
      text: t.label,
      on: { click: () => onSelect(t.id) },
    })));
}

// --- Dashboard ---------------------------------------------------------------

export async function renderDashboard(main, ctx) {
  const msg = messages();
  const flash = ctx.takeFlash();
  const refreshBtn = el('button', { type: 'button', class: 'btn', text: 'Refresh', on: { click: () => renderDashboard(main, ctx) } });
  page(main, 'Dashboard', flash, msg.node, el('p', { class: 'hint', text: 'Loading server status...' }));

  const safe = (promise) => promise.catch((err) => {
    if (err && err.status === 401) throw err;
    return null;
  });

  let telemetry, settings, sessionsRes, tls, schedulesRes, backupsRes;
  try {
    [telemetry, settings, sessionsRes, tls, schedulesRes, backupsRes] = await Promise.all([
      api.telemetry(30),
      safe(api.settings()),
      safe(api.activeSessions()),
      safe(api.tls()),
      safe(api.schedules()),
      safe(api.backups()),
    ]);
  } catch (err) {
    page(main, 'Dashboard', flash, msg.node);
    msg.error(err);
    return;
  }

  const snap = (telemetry && telemetry.telemetry) || {};
  const sessions = (sessionsRes && sessionsRes.sessions) || [];
  const counts = { Desktop: 0, 'Web Client': 0, Mobile: 0, 'Data API': 0, Console: 0, 'Direct API': 0 };
  for (const s of sessions) {
    const kind = classifyClientType(s);
    counts[kind] = (counts[kind] || 0) + 1;
  }
  const clientSummary = Object.entries(counts)
    .filter(([, n]) => n > 0)
    .map(([k, n]) => `${k}: ${n}`)
    .join(' · ') || 'No active client sessions';

  const schedules = (schedulesRes && schedulesRes.schedules) || [];
  const enabledSchedules = schedules.filter((s) => s.enabled);
  const nextRuns = enabledSchedules
    .map((s) => s.next_run_at)
    .filter(Boolean)
    .sort();
  const backups = (backupsRes && backupsRes.backups) || [];
  const latestBackup = backups[0] || null;

  const cards = el('div', { class: 'stats-grid' },
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'Active sessions' }),
      el('div', { class: 'stat-value', text: String(sessionsRes ? sessionsRes.total : (telemetry.active_sessions || 0)) }),
      el('p', { class: 'stat-meta', text: clientSummary }),
      el('div', { class: 'stat-link' }, el('a', { href: '#/solutions', text: 'Manage clients' }))),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'Hosted solutions' }),
      el('div', { class: 'stat-value', text: String(telemetry.databases_count ?? 0) }),
      el('p', { class: 'stat-meta', text: `Engine: ${(telemetry.db_engine || 'postgres').toUpperCase()}` }),
      el('div', { class: 'stat-link' }, el('a', { href: '#/solutions', text: 'Open Solutions' }))),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'Database engine' }),
      el('div', { class: 'stat-value' }, statusBadgeFor(telemetry.db_status || 'unknown')),
      el('p', { class: 'stat-meta', text: `Ping ${(telemetry.db_latency_ms ?? 0).toFixed(2)} ms · Pool ${telemetry.db_open_connections ?? 0}/${telemetry.db_connection_limit ?? '-'}` }),
      el('div', { class: 'stat-link' }, el('a', { href: '#/configuration', text: 'Configuration' }))),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'API server' }),
      el('div', { class: 'stat-value', text: `v${telemetry.version || snap.service_version || '0.0.0'}` }),
      el('p', { class: 'stat-meta', text: `Up ${formatDuration(telemetry.uptime_seconds ?? snap.uptime_seconds ?? 0)} · Mem ${snap.alloc_mb ?? 0} MiB · ${snap.num_goroutines ?? 0} goroutines` }),
      el('div', { class: 'stat-link' }, el('span', { class: 'hint', text: settings ? `TZ: ${settings.time_zone}` : '' }))),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'TLS certificate' }),
      el('div', { class: 'stat-value', text: tls ? `${tls.cert_days_left} days left` : 'Unavailable' }),
      el('p', { class: 'stat-meta', text: tls ? `${tls.domain} (${tls.cert_source || tls.mode})` : '' }),
      el('div', { class: 'stat-link' }, el('a', { href: '#/configuration', text: 'TLS & certificates' }))),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'Backups & scheduler' }),
      el('div', { class: 'stat-value', text: latestBackup ? `${backups.length} snapshots` : 'No snapshots yet' }),
      el('p', { class: 'stat-meta', text: latestBackup ? `Latest: ${latestBackup.database} (${formatDate(latestBackup.created_at)})` : (nextRuns[0] ? `Next run: ${formatDate(nextRuns[0])}` : `${enabledSchedules.length} enabled schedules`) }),
      el('div', { class: 'stat-link' }, el('a', { href: '#/backups', text: 'Open Backups' }))),
  );

  const topEndpoints = snap.top_endpoints || [];
  const trafficCard = el('section', { class: 'card' },
    el('div', { class: 'actions spread' },
      el('div', {},
        el('h2', { text: 'API traffic (last 30 minutes)' }),
        el('p', { class: 'hint', text: `Total requests: ${snap.total_requests ?? 0} · Errors: ${snap.total_errors ?? 0} · Current RPM: ${snap.current_rpm ?? 0} · Avg latency: ${(snap.avg_latency_ms ?? 0).toFixed(2)} ms · p95: ${(snap.p95_latency_ms ?? 0).toFixed(2)} ms` })),
      refreshBtn),
    topEndpoints.length === 0
      ? el('p', { class: 'hint', text: 'No endpoints recorded yet.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('caption', { class: 'sr-only', text: 'Top API endpoints' }),
        el('thead', {}, el('tr', {}, ['Method', 'Path', 'Requests', 'Errors', 'Avg (ms)', 'Max (ms)'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, topEndpoints.map((ep) => el('tr', {},
          el('td', { class: 'mono', text: ep.method }),
          el('td', { class: 'mono', text: ep.path }),
          el('td', { text: String(ep.requests) }),
          el('td', { text: String(ep.errors) }),
          el('td', { text: (ep.avg_latency_ms ?? 0).toFixed(2) }),
          el('td', { text: (ep.max_latency_ms ?? 0).toFixed(2) }),
        ))))));

  page(main, 'Dashboard', flash, msg.node, cards, trafficCard);
}

// --- Solutions & Connected Clients ------------------------------------------

export async function renderSolutions(main, ctx, state = { q: '', selectedDB: '' }) {
  const msg = messages();
  const flash = ctx.takeFlash();
  page(main, 'Solutions', flash, msg.node, el('p', { class: 'hint', text: 'Loading solutions and connected clients...' }));

  let solutionsRes, sessionsRes;
  try {
    [solutionsRes, sessionsRes] = await Promise.all([api.serverSolutions(), api.activeSessions()]);
  } catch (err) {
    page(main, 'Solutions', flash, msg.node);
    msg.error(err);
    return;
  }

  const allSolutions = solutionsRes.solutions || [];
  const allSessions = sessionsRes.sessions || [];
  const rerender = (next = state) => renderSolutions(main, ctx, next);

  const searchInput = el('input', { type: 'search', value: state.q, placeholder: 'Filter solutions', attrs: { 'aria-label': 'Filter solutions' } });
  const searchForm = el('form', { class: 'inline' },
    searchInput,
    el('button', { type: 'submit', class: 'btn btn-small', text: 'Filter' }),
    el('button', { type: 'button', class: 'btn btn-small', text: 'Refresh', on: { click: () => rerender(state) } }));
  searchForm.addEventListener('submit', (e) => {
    e.preventDefault();
    rerender({ ...state, q: searchInput.value.trim().toLowerCase() });
  });

  const filteredSolutions = state.q
    ? allSolutions.filter((s) => s.database.toLowerCase().includes(state.q) || (s.solution_name || '').toLowerCase().includes(state.q))
    : allSolutions;

  const inspectSolution = async (sol) => {
    let info;
    try {
      info = await api.maintenance(sol.database);
    } catch (err) {
      msg.error(err);
      return;
    }
    await openDialog(`Inspect ${sol.solution_name || sol.database}`, (close) => {
      const dialogMsg = messages();
      const tables = info.tables || [];
      const optSelect = el('select', { attrs: { 'aria-label': 'Maintenance operation' } },
        el('option', { value: 'vacuum_analyze', text: 'VACUUM ANALYZE (update stats & reclaim space)' }),
        el('option', { value: 'analyze', text: 'ANALYZE (refresh query planner stats)' }));
      const runOpt = el('button', { type: 'button', class: 'btn btn-primary btn-small', text: 'Optimize' });
      runOpt.addEventListener('click', () => busy(runOpt, async () => {
        dialogMsg.clear();
        try {
          const res = await api.optimizeDatabase(sol.database, optSelect.value);
          dialogMsg.show('success', `${res.operation} finished in ${res.duration_ms} ms.`);
        } catch (err) {
          dialogMsg.error(err);
        }
      }));
      return el('div', {},
        dialogMsg.node,
        el('p', { class: 'hint', text: `Database: ${info.database} · Engine: ${info.engine} · Tables: ${info.tables_count} · Layouts: ${info.layouts_count} · Scripts: ${info.scripts_count} · Value lists: ${info.valuelists_count} · Total records: ${info.total_rows}` }),
        tables.length === 0 ? el('p', { class: 'hint', text: 'No tables in this solution.' }) : el('div', { class: 'table-wrap' },
          el('table', { class: 'table' },
            el('thead', {}, el('tr', {}, ['Table', 'Fields', 'Rows', 'Status'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
            el('tbody', {}, tables.map((t) => el('tr', {},
              el('td', { class: 'mono', text: t.name }),
              el('td', { text: String(t.fields_count) }),
              el('td', { text: String(t.row_count) }),
              el('td', {}, statusBadgeFor(t.status || 'ok')),
            ))))),
        el('div', { class: 'actions spread' },
          el('div', { class: 'inline' }, optSelect, runOpt),
          el('button', { type: 'button', class: 'btn', text: 'Close', on: { click: () => close(null) } })));
    }, true);
  };

  const backupSolution = async (sol, btn) => {
    const notes = await openDialog(`Back up ${sol.solution_name || sol.database}`, (close) => {
      const input = el('input', { type: 'text', placeholder: 'Optional snapshot note', maxLength: 200 });
      const form = el('form', {},
        field('Notes (optional)', input),
        el('div', { class: 'actions' },
          el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(null) } }),
          el('button', { type: 'submit', class: 'btn btn-primary', text: 'Create backup' })));
      form.addEventListener('submit', (e) => { e.preventDefault(); close(input.value.trim()); });
      return form;
    });
    if (notes === null) return;
    await busy(btn, async () => {
      msg.clear();
      try {
        const res = await api.createBackup(sol.database, notes);
        ctx.flash('success', `Backup ${res.filename} created (${formatBytes(res.size_bytes)}).`);
        rerender(state);
      } catch (err) {
        msg.error(err);
      }
    });
  };

  const deleteSolution = async (sol, btn) => {
    const confirmed = await openDialog(`Delete solution ${sol.database}?`, (close) => {
      const input = el('input', { type: 'text', placeholder: sol.database, autocomplete: 'off' });
      const submit = el('button', { type: 'submit', class: 'btn btn-danger', text: 'Delete permanently', disabled: true });
      input.addEventListener('input', () => {
        submit.disabled = input.value.trim() !== sol.database;
      });
      const form = el('form', {},
        el('p', { text: `This permanently drops the database "${sol.database}", closes active sessions on it, and deletes its server grants.` }),
        field(`Type "${sol.database}" to confirm`, input),
        el('div', { class: 'actions' },
          el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(false) } }),
          submit));
      form.addEventListener('submit', (e) => { e.preventDefault(); close(input.value.trim() === sol.database); });
      return form;
    });
    if (!confirmed) return;
    await busy(btn, async () => {
      msg.clear();
      try {
        await api.deleteSolution(sol.database);
        ctx.flash('success', `Solution ${sol.database} was deleted.`);
        rerender({ ...state, selectedDB: state.selectedDB === sol.database ? '' : state.selectedDB });
      } catch (err) {
        msg.error(err);
      }
    });
  };

  const leftCard = el('section', { class: 'card' },
    el('div', { class: 'actions spread' },
      el('h2', { text: `Hosted solutions (${filteredSolutions.length})` }),
      searchForm),
    filteredSolutions.length === 0
      ? el('p', { class: 'hint', text: state.q ? 'No solution matches your filter.' : 'No solution databases exist on this server yet.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('caption', { class: 'sr-only', text: 'Hosted solutions' }),
        el('thead', {}, el('tr', {}, ['Solution', 'State', 'Clients', 'Backups', 'Actions'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, filteredSolutions.map((sol) => {
          const selected = state.selectedDB && state.selectedDB.toLowerCase() === sol.database.toLowerCase();
          const selectBtn = el('button', {
            type: 'button',
            class: 'btn btn-small',
            text: selected ? 'Showing' : 'Clients',
            on: { click: () => rerender({ ...state, selectedDB: selected ? '' : sol.database }) },
          });
          const inspectBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Inspect', disabled: !sol.catalog_ok, on: { click: () => inspectSolution(sol) } });
          const bkpBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Back up', disabled: !sol.catalog_ok, on: { click: () => backupSolution(sol, bkpBtn) } });
          const delBtn = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Delete', on: { click: () => deleteSolution(sol, delBtn) } });
          return el('tr', { class: selected ? 'row-selected' : '' },
            el('th', { attrs: { scope: 'row' } },
              el('div', { text: sol.solution_name || sol.database }),
              el('div', { class: 'hint mono', text: sol.database }),
              sol.design_locked ? el('span', { class: 'tag', text: 'design locked' }) : null),
            el('td', {}, statusBadgeFor(sol.status)),
            el('td', { text: String(sol.active_sessions) }),
            el('td', {}, el('div', { text: String(sol.backups_count) }), sol.last_backup_at ? el('div', { class: 'hint', text: formatDate(sol.last_backup_at) }) : null),
            el('td', {}, el('div', { class: 'row-actions' }, selectBtn, inspectBtn, bkpBtn, delBtn)));
        })))));

  const visibleSessions = state.selectedDB
    ? allSessions.filter((s) => (s.database || '').toLowerCase() === state.selectedDB.toLowerCase())
    : allSessions;

  const disconnect = async (s, btn) => {
    const ok = await confirmDialog(`Disconnect ${s.username}?`,
      `End session ${s.session_id} (${classifyClientType(s)}${s.database ? ` on ${s.database}` : ''}) from ${s.client_ip || 'unknown IP'}?`,
      'Disconnect', true);
    if (!ok) return;
    await busy(btn, async () => {
      msg.clear();
      try {
        await api.revokeSession(s.session_id);
        ctx.flash('success', `Disconnected session for ${s.username}.`);
        rerender(state);
      } catch (err) {
        msg.error(err);
      }
    });
  };

  const rightCard = el('section', { class: 'card' },
    el('div', { class: 'actions spread' },
      el('div', {},
        el('h2', { text: state.selectedDB ? `Clients on ${state.selectedDB}` : `Connected clients (${visibleSessions.length})` }),
        state.selectedDB ? el('p', { class: 'hint', text: `Filtered to ${state.selectedDB}.` }) : null),
      state.selectedDB ? el('button', { type: 'button', class: 'btn btn-small', text: 'Show all clients', on: { click: () => rerender({ ...state, selectedDB: '' }) } }) : null),
    visibleSessions.length === 0
      ? el('p', { class: 'hint', text: 'No active sessions match.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('caption', { class: 'sr-only', text: 'Connected client sessions' }),
        el('thead', {}, el('tr', {}, ['Account', 'Solution', 'Client', 'Address', 'Last active', 'Action'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, visibleSessions.map((s) => {
          const discBtn = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Disconnect', disabled: Boolean(s.is_current) });
          discBtn.addEventListener('click', () => disconnect(s, discBtn));
          return el('tr', {},
            el('td', {}, el('span', { text: s.username || '-' }), s.is_current ? el('span', { class: 'tag', text: 'you' }) : null),
            el('td', { class: 'mono', text: s.database || '(console)' }),
            el('td', { text: classifyClientType(s) }),
            el('td', { class: 'mono', text: s.client_ip || '-' }),
            el('td', { text: formatDate(s.last_seen_at || s.created_at) }),
            el('td', {}, discBtn));
        })))));

  page(main, 'Solutions', flash, msg.node, el('div', { class: 'split-grid' }, leftCard, rightCard));
}

// --- Backups & Schedules -----------------------------------------------------

async function openScheduleDialog(solutions, existing = null) {
  const dbNames = solutions.filter((s) => s.catalog_ok).map((s) => s.database);
  return openDialog(existing ? `Edit schedule "${existing.name}"` : 'New schedule', (close) => {
    const name = el('input', { type: 'text', required: true, value: existing ? existing.name : '', placeholder: 'Nightly backups' });
    const type = el('select', {},
      el('option', { value: 'backup', text: 'Backup' }),
      el('option', { value: 'maintenance', text: 'Maintenance' }));
    type.value = existing ? existing.type : 'backup';

    const preset = el('select', {},
      el('option', { value: '0 * * * *', text: 'Every hour (at :00)' }),
      el('option', { value: '0 2 * * *', text: 'Daily at 02:00' }),
      el('option', { value: '0 3 * * 0', text: 'Weekly (Sunday 03:00)' }),
      el('option', { value: 'custom', text: 'Custom cron expression' }));
    const cron = el('input', { type: 'text', required: true, value: existing ? existing.cron : '0 2 * * *', class: 'mono' });
    if (existing && ['0 * * * *', '0 2 * * *', '0 3 * * 0'].includes(existing.cron)) preset.value = existing.cron;
    else if (existing) preset.value = 'custom';
    else preset.value = '0 2 * * *';
    preset.addEventListener('change', () => {
      if (preset.value !== 'custom') cron.value = preset.value;
    });

    const keep = el('input', { type: 'text', value: String(existing && existing.keep ? existing.keep : 7), attrs: { inputmode: 'numeric' } });
    const operation = el('select', {},
      el('option', { value: 'vacuum_analyze', text: 'VACUUM ANALYZE (PostgreSQL) / PRAGMA optimize (SQLite)' }),
      el('option', { value: 'analyze', text: 'ANALYZE only' }));
    operation.value = existing && existing.operation ? existing.operation : 'vacuum_analyze';

    const keepField = field('Keep snapshots per solution (1–1000)', keep);
    const opField = field('Maintenance operation', operation);
    const syncTypeFields = () => {
      const isBkp = type.value === 'backup';
      keepField.hidden = !isBkp;
      opField.hidden = isBkp;
    };
    type.addEventListener('change', syncTypeFields);
    syncTypeFields();

    const selectedSet = new Set((existing && existing.databases) || []);
    const allChecked = el('input', { type: 'checkbox', checked: selectedSet.size === 0 });
    const dbChecks = dbNames.map((db) => {
      const cb = el('input', { type: 'checkbox', value: db, checked: selectedSet.has(db) });
      return { db, cb };
    });
    const syncScope = () => {
      for (const item of dbChecks) item.cb.disabled = allChecked.checked;
    };
    allChecked.addEventListener('change', syncScope);
    syncScope();

    const enabled = el('input', { type: 'checkbox', checked: existing ? Boolean(existing.enabled) : true });
    const dlgMsg = messages();
    const form = el('form', {},
      dlgMsg.node,
      field('Schedule name', name),
      el('div', { class: 'grid-form' },
        field('Type', type),
        field('Frequency preset', preset),
        field('Cron expression', cron, '5 fields: min hour day month weekday')),
      keepField,
      opField,
      el('fieldset', {},
        el('legend', { text: 'Target solutions' }),
        el('label', { class: 'check' }, allChecked, ' All solutions (including future ones)'),
        dbChecks.length > 0 ? el('div', { class: 'checks' }, dbChecks.map((item) => el('label', { class: 'check' }, item.cb, ' ', item.db))) : null),
      el('div', { class: 'checks' }, el('label', { class: 'check' }, enabled, ' Enabled')),
      el('div', { class: 'actions' },
        el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(null) } }),
        el('button', { type: 'submit', class: 'btn btn-primary', text: existing ? 'Save schedule' : 'Create schedule' })));

    form.addEventListener('submit', (e) => {
      e.preventDefault();
      if (!form.reportValidity()) return;
      const keepNum = Number.parseInt(keep.value.trim(), 10);
      if (type.value === 'backup' && (!Number.isFinite(keepNum) || keepNum < 1 || keepNum > 1000)) {
        dlgMsg.show('error', 'Retention count must be between 1 and 1000.');
        return;
      }
      const dbs = allChecked.checked ? [] : dbChecks.filter((i) => i.cb.checked).map((i) => i.db);
      close({
        name: name.value.trim(),
        type: type.value,
        cron: cron.value.trim(),
        keep: type.value === 'backup' ? keepNum : undefined,
        operation: type.value === 'maintenance' ? operation.value : undefined,
        databases: dbs,
        enabled: enabled.checked,
      });
    });
    return form;
  }, true);
}

export async function renderBackups(main, ctx, state = { dbFilter: '', typeFilter: 'all' }) {
  const msg = messages();
  const flash = ctx.takeFlash();
  page(main, 'Backups', flash, msg.node, el('p', { class: 'hint', text: 'Loading schedules and backups...' }));

  let schedulesRes, backupsRes, solutionsRes;
  try {
    [schedulesRes, backupsRes, solutionsRes] = await Promise.all([
      api.schedules(),
      api.backups(state.dbFilter),
      api.serverSolutions(),
    ]);
  } catch (err) {
    page(main, 'Backups', flash, msg.node);
    msg.error(err);
    return;
  }

  const rerender = (next = state) => renderBackups(main, ctx, next);
  const schedules = schedulesRes.schedules || [];
  const solutions = solutionsRes.solutions || [];
  const allBackups = backupsRes.backups || [];
  const visibleBackups = state.typeFilter === 'all' ? allBackups : allBackups.filter((b) => b.type === state.typeFilter);

  const newSchedBtn = el('button', { type: 'button', class: 'btn btn-primary', text: 'New schedule' });
  newSchedBtn.addEventListener('click', async () => {
    const body = await openScheduleDialog(solutions, null);
    if (!body) return;
    await busy(newSchedBtn, async () => {
      try {
        await api.createSchedule(body);
        ctx.flash('success', `Schedule "${body.name}" created.`);
        rerender(state);
      } catch (err) { msg.error(err); }
    });
  });

  const showRuns = async (sched) => {
    let res;
    try { res = await api.scheduleRuns(sched.id); } catch (err) { msg.error(err); return; }
    const runs = res.runs || [];
    await openDialog(`Run history: ${sched.name}`, (close) => el('div', {},
      runs.length === 0 ? el('p', { class: 'hint', text: 'No runs recorded yet.' }) : el('div', { class: 'table-wrap' },
        el('table', { class: 'table' },
          el('thead', {}, el('tr', {}, ['Started', 'Trigger', 'Status', 'Duration', 'Size', 'Details'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
          el('tbody', {}, runs.map((r) => el('tr', {},
            el('td', { text: formatDate(r.started_at) }),
            el('td', { text: r.trigger || '-' }),
            el('td', {}, statusBadgeFor(r.status)),
            el('td', { text: `${r.duration_ms ?? 0} ms` }),
            el('td', { text: r.size_bytes ? formatBytes(r.size_bytes) : '-' }),
            el('td', { text: r.error || `${(r.details || []).length} solution(s)` }),
          ))))),
      el('div', { class: 'actions' }, el('button', { type: 'button', class: 'btn', text: 'Close', on: { click: () => close(null) } }))), true);
  };

  const schedulesCard = el('section', { class: 'card' },
    el('div', { class: 'actions spread' },
      el('div', {},
        el('h2', { text: `Schedules (${schedules.length})` }),
        el('p', { class: 'hint', text: `Scheduler: ${schedulesRes.scheduler_running ? 'active' : 'disabled'} · Time zone: ${schedulesRes.time_zone || 'Local'}` })),
      newSchedBtn),
    schedules.length === 0
      ? el('p', { class: 'hint', text: 'No backup or maintenance schedule configured yet.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('caption', { class: 'sr-only', text: 'Server schedules' }),
        el('thead', {}, el('tr', {}, ['Name', 'Type & scope', 'Schedule', 'Status', 'Last run', 'Next run', 'Actions'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, schedules.map((s) => {
          const toggleBtn = el('button', { type: 'button', class: 'btn btn-small', text: s.enabled ? 'Disable' : 'Enable' });
          toggleBtn.addEventListener('click', () => busy(toggleBtn, async () => {
            try { await api.updateSchedule(s.id, { enabled: !s.enabled }); ctx.flash('success', `Schedule "${s.name}" ${s.enabled ? 'disabled' : 'enabled'}.`); rerender(state); }
            catch (err) { msg.error(err); }
          }));
          const runBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Run now', disabled: !schedulesRes.scheduler_running || s.running || s.queued });
          runBtn.addEventListener('click', () => busy(runBtn, async () => {
            try { await api.runScheduleNow(s.id); ctx.flash('success', `Queued immediate run for "${s.name}".`); rerender(state); }
            catch (err) { msg.error(err); }
          }));
          const histBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'History', on: { click: () => showRuns(s) } });
          const editBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Edit', on: { click: async () => {
            const body = await openScheduleDialog(solutions, s);
            if (!body) return;
            try { await api.updateSchedule(s.id, body); ctx.flash('success', `Schedule "${body.name}" updated.`); rerender(state); }
            catch (err) { msg.error(err); }
          } } });
          const delBtn = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Delete' });
          delBtn.addEventListener('click', async () => {
            const ok = await confirmDialog(`Delete schedule "${s.name}"?`, 'Existing backup files are kept; future runs stop.', 'Delete schedule', true);
            if (!ok) return;
            busy(delBtn, async () => {
              try { await api.deleteSchedule(s.id); ctx.flash('success', `Deleted schedule "${s.name}".`); rerender(state); }
              catch (err) { msg.error(err); }
            });
          });
          const lastText = s.last_run ? `${s.last_run.status} (${formatDate(s.last_run.finished_at || s.last_run.started_at)})` : 'Never';
          return el('tr', {},
            el('th', { attrs: { scope: 'row' }, text: s.name }),
            el('td', {}, el('div', { text: s.type === 'backup' ? `Backup (keep ${s.keep})` : `Maintenance (${s.operation})` }),
              el('div', { class: 'hint', text: (s.databases && s.databases.length > 0) ? s.databases.join(', ') : 'All solutions' })),
            el('td', { class: 'mono', text: s.cron }),
            el('td', {}, statusBadgeFor(s.running ? 'running' : (s.queued ? 'queued' : (s.enabled ? 'enabled' : 'disabled')))),
            el('td', { text: lastText }),
            el('td', { text: s.next_run_at ? formatDate(s.next_run_at) : '-' }),
            el('td', {}, el('div', { class: 'row-actions' }, toggleBtn, runBtn, histBtn, editBtn, delBtn)));
        })))));

  const dbSelect = el('select', { attrs: { 'aria-label': 'Filter backups by solution' } },
    el('option', { value: '', text: 'All solutions' }),
    solutions.map((s) => el('option', { value: s.database, text: s.database })));
  dbSelect.value = state.dbFilter;
  dbSelect.addEventListener('change', () => rerender({ ...state, dbFilter: dbSelect.value }));

  const typeSelect = el('select', { attrs: { 'aria-label': 'Filter backups by type' } },
    ['all', 'scheduled', 'manual', 'pre_restore', 'pre_update', 'uploaded'].map((t) => el('option', { value: t, text: t === 'all' ? 'All types' : t })));
  typeSelect.value = state.typeFilter;
  typeSelect.addEventListener('change', () => rerender({ ...state, typeFilter: typeSelect.value }));

  const backupNowBtn = el('button', { type: 'button', class: 'btn btn-primary', text: 'Back up now', disabled: solutions.filter((s) => s.catalog_ok).length === 0 });
  backupNowBtn.addEventListener('click', async () => {
    const choice = await openDialog('Back up a solution now', (close) => {
      const targetDB = el('select', {}, solutions.filter((s) => s.catalog_ok).map((s) => el('option', { value: s.database, text: `${s.solution_name || s.database} (${s.database})` })));
      if (state.dbFilter) targetDB.value = state.dbFilter;
      const notes = el('input', { type: 'text', placeholder: 'Optional note' });
      const form = el('form', {},
        field('Solution', targetDB),
        field('Notes (optional)', notes),
        el('div', { class: 'actions' },
          el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(null) } }),
          el('button', { type: 'submit', class: 'btn btn-primary', text: 'Create backup' })));
      form.addEventListener('submit', (e) => { e.preventDefault(); close({ database: targetDB.value, notes: notes.value.trim() }); });
      return form;
    });
    if (!choice) return;
    busy(backupNowBtn, async () => {
      try {
        const res = await api.createBackup(choice.database, choice.notes);
        ctx.flash('success', `Snapshot ${res.filename} created for ${res.database}.`);
        rerender(state);
      } catch (err) { msg.error(err); }
    });
  });

  const backupsCard = el('section', { class: 'card' },
    el('div', { class: 'actions spread' },
      el('div', {},
        el('h2', { text: `Snapshots (${visibleBackups.length})` }),
        backupsRes.backups_dir ? el('p', { class: 'hint mono', text: `Directory: ${backupsRes.backups_dir}` }) : null),
      el('div', { class: 'inline' }, dbSelect, typeSelect, backupNowBtn)),
    visibleBackups.length === 0
      ? el('p', { class: 'hint', text: 'No snapshots match the selected filters.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('caption', { class: 'sr-only', text: 'Database backup snapshots' }),
        el('thead', {}, el('tr', {}, ['Created', 'Solution', 'Type', 'Size', 'Tables', 'Notes', 'Actions'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, visibleBackups.map((b) => {
          const dlBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Download' });
          dlBtn.addEventListener('click', () => busy(dlBtn, async () => {
            try { await api.downloadBackup(b.id); } catch (err) { msg.error(err); }
          }));
          const restoreBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Restore' });
          restoreBtn.addEventListener('click', async () => {
            const ok = await confirmDialog(`Restore ${b.database}?`,
              `Restore snapshot ${b.filename} into ${b.database}? A pre-restore safety backup is written automatically before replacing live tables.`,
              'Restore snapshot', true);
            if (!ok) return;
            busy(restoreBtn, async () => {
              try {
                const res = await api.restoreBackup(b.id);
                ctx.flash('success', `Restored ${res.database} (${res.records_restored} records). Pre-restore snapshot: ${res.pre_restore_backup || 'none'}.`);
                rerender(state);
              } catch (err) { msg.error(err); }
            });
          });
          const delBtn = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Delete' });
          delBtn.addEventListener('click', async () => {
            const ok = await confirmDialog(`Delete snapshot ${b.filename}?`, 'The snapshot file will be removed from disk permanently.', 'Delete', true);
            if (!ok) return;
            busy(delBtn, async () => {
              try { await api.deleteBackup(b.id); ctx.flash('success', `Deleted ${b.filename}.`); rerender(state); }
              catch (err) { msg.error(err); }
            });
          });
          return el('tr', {},
            el('td', { text: formatDate(b.created_at) }),
            el('td', { class: 'mono', text: b.database }),
            el('td', { text: b.type }),
            el('td', { text: formatBytes(b.size_bytes) }),
            el('td', { text: String(b.tables_count ?? 0) }),
            el('td', { text: b.notes || '-' }),
            el('td', {}, el('div', { class: 'row-actions' }, dlBtn, restoreBtn, delBtn)));
        })))));

  page(main, 'Backups', flash, msg.node, schedulesCard, backupsCard);
}

// --- Configuration (General, TLS, Send Mail, Notifications) ------------------

export async function renderConfiguration(main, ctx, tab = 'general') {
  const msg = messages();
  const flash = ctx.takeFlash();
  const tabs = [
    { id: 'general', label: 'General' },
    { id: 'tls', label: 'TLS & Certificates' },
    { id: 'mail', label: 'Send Mail (SMTP)' },
    { id: 'notifications', label: 'Notifications' },
  ];
  page(main, 'Configuration', flash, subnav(tabs, tab, (next) => renderConfiguration(main, ctx, next)), msg.node, el('p', { class: 'hint', text: 'Loading configuration...' }));

  let settings, tls, mailRes, notif, solutionsRes;
  try {
    [settings, tls, mailRes, notif, solutionsRes] = await Promise.all([
      api.settings(),
      api.tls(),
      api.mailProfiles(),
      api.notifications(),
      api.serverSolutions(),
    ]);
  } catch (err) {
    page(main, 'Configuration', flash, subnav(tabs, tab, (next) => renderConfiguration(main, ctx, next)), msg.node);
    msg.error(err);
    return;
  }

  let body;
  if (tab === 'general') {
    const rows = [
      ['Server version', `v${settings.version}`],
      ['Started at', formatDate(settings.started_at)],
      ['Uptime', formatDuration(settings.uptime_seconds)],
      ['Server time zone', settings.time_zone],
      ['Database engine', (settings.db_engine || '').toUpperCase()],
      ['Connection pool usage', `${settings.db_open_connections} / ${settings.db_connection_limit}`],
      ['Scheduler state', settings.scheduler_running ? 'Running' : 'Disabled (FILE4BASE_SERVER_SCHEDULER=false)'],
      ['Backups directory', settings.backups_dir || '-'],
      ['TLS store directory', settings.tls_dir || '-'],
      ['Legacy super-owners', settings.legacy_cutover_retired ? 'Retired (console administrators only)' : 'Active until first cutover completion'],
    ];
    body = el('section', { class: 'card' },
      el('h2', { text: 'General server settings' }),
      el('table', { class: 'table' },
        el('tbody', {}, rows.map(([k, v]) => el('tr', {},
          el('th', { attrs: { scope: 'row' }, text: k }),
          el('td', { class: 'mono', text: String(v) }))))));
  } else if (tab === 'tls') {
    const domain = el('input', { type: 'text', required: true, value: tls.domain || 'localhost' });
    const extraSANs = el('input', { type: 'text', value: (tls.extra_sans || []).join(', '), placeholder: '192.168.1.40, files.example.lan' });
    const mode = el('select', {},
      el('option', { value: 'self_signed', text: 'Self-signed (File4Base Local CA)' }),
      el('option', { value: 'custom', text: 'Custom PEM' }),
      el('option', { value: 'acme', text: 'ACME' }),
      el('option', { value: 'http_only', text: 'HTTP only' }));
    mode.value = tls.mode || 'self_signed';
    const forceHTTPS = el('input', { type: 'checkbox', checked: Boolean(tls.force_https) });
    const hsts = el('input', { type: 'checkbox', checked: Boolean(tls.hsts_enabled) });
    const saveTLS = el('button', { type: 'submit', class: 'btn btn-primary', text: 'Save TLS settings' });
    const caBtn = el('button', { type: 'button', class: 'btn', text: 'Download Local CA (ca.crt)', disabled: !tls.ca_available, on: { click: () => busy(caBtn, () => api.downloadCA().catch((e) => msg.error(e))) } });
    const bundleBtn = el('button', { type: 'button', class: 'btn', text: 'Download PEM bundle', on: { click: () => busy(bundleBtn, () => api.downloadTLSBundle().catch((e) => msg.error(e))) } });
    const renewBtn = el('button', { type: 'button', class: 'btn', text: 'Renew certificate', on: { click: () => busy(renewBtn, async () => {
      try { await api.renewTLS(); ctx.flash('success', 'TLS certificate renewed.'); renderConfiguration(main, ctx, 'tls'); }
      catch (err) { msg.error(err); }
    }) } });
    const form = el('form', {},
      el('div', { class: 'grid-form' },
        field('Domain', domain),
        field('Mode', mode),
        field('Extra SANs (comma-separated)', extraSANs)),
      el('div', { class: 'checks' },
        el('label', { class: 'check' }, forceHTTPS, ' Redirect HTTP to HTTPS'),
        el('label', { class: 'check' }, hsts, ' Enable HSTS')),
      el('div', { class: 'actions spread' },
        el('div', { class: 'inline' }, caBtn, bundleBtn, renewBtn),
        saveTLS));
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      if (!form.reportValidity()) return;
      busy(saveTLS, async () => {
        try {
          await api.updateTLS({
            domain: domain.value.trim(),
            mode: mode.value,
            extra_sans: extraSANs.value.split(',').map((s) => s.trim()).filter(Boolean),
            force_https: forceHTTPS.checked,
            hsts_enabled: hsts.checked,
          });
          ctx.flash('success', 'TLS settings updated.');
          renderConfiguration(main, ctx, 'tls');
        } catch (err) { msg.error(err); }
      });
    });
    body = el('section', { class: 'card' },
      el('h2', { text: 'Domain & SSL/TLS certificate' }),
      el('p', { class: 'hint', text: `Source: ${tls.cert_source || '-'} · Subject: ${tls.cert_subject || '-'} · Expires: ${formatDate(tls.cert_not_after)} (${tls.cert_days_left} days left)` }),
      el('p', { class: 'hint mono', text: `SHA-256: ${tls.cert_sha256 || '-'}` }),
      form);
  } else if (tab === 'mail') {
    const profiles = mailRes.profiles || [];
    const grantedSet = new Set(mailRes.server_profile_solutions || []);
    const solutions = (solutionsRes.solutions || []).filter((s) => s.catalog_ok).map((s) => s.database);
    const editMailProfile = async (existing = null) => {
      const payload = await openDialog(existing ? `Edit SMTP profile (${existing.solution || 'Server-wide'})` : 'Add SMTP profile', (close) => {
        const sol = el('input', { type: 'text', value: existing ? (existing.solution || '') : '', placeholder: 'Empty = server-wide profile' });
        const host = el('input', { type: 'text', required: true, value: existing ? existing.host : '' });
        const port = el('input', { type: 'text', required: true, value: String(existing ? existing.port : 587) });
        const security = el('select', {}, ['starttls', 'tls', 'none'].map((v) => el('option', { value: v, text: v })));
        security.value = existing ? existing.security : 'starttls';
        const user = el('input', { type: 'text', value: existing ? existing.username : '' });
        const pwEnv = el('input', { type: 'text', value: existing ? existing.password_env : 'FILE4BASE_SMTP_PASSWORD', placeholder: 'FILE4BASE_SMTP_...' });
        const fromAddr = el('input', { type: 'text', required: true, value: existing ? existing.from_address : '' });
        const fromName = el('input', { type: 'text', value: existing ? existing.from_name : '' });
        const form = el('form', {},
          el('div', { class: 'grid-form' },
            field('Solution (empty = server-wide)', sol),
            field('SMTP host', host),
            field('Port', port),
            field('Security', security),
            field('Username', user),
            field('Password env variable', pwEnv, `Must start with ${mailRes.password_env_prefix}`),
            field('From address', fromAddr),
            field('From display name', fromName)),
          el('div', { class: 'actions' },
            el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(null) } }),
            el('button', { type: 'submit', class: 'btn btn-primary', text: 'Save profile' })));
        form.addEventListener('submit', (e) => {
          e.preventDefault();
          if (!form.reportValidity()) return;
          close({
            solution: sol.value.trim(),
            host: host.value.trim(),
            port: Number.parseInt(port.value.trim(), 10) || 587,
            security: security.value,
            username: user.value.trim(),
            password_env: pwEnv.value.trim(),
            from_address: fromAddr.value.trim(),
            from_name: fromName.value.trim(),
          });
        });
        return form;
      }, true);
      if (!payload) return;
      try {
        await api.putMailProfile(payload);
        ctx.flash('success', `Saved SMTP profile for ${payload.solution || 'server-wide'}.`);
        renderConfiguration(main, ctx, 'mail');
      } catch (err) { msg.error(err); }
    };

    const addMailBtn = el('button', { type: 'button', class: 'btn btn-primary', text: 'Add SMTP profile', on: { click: () => editMailProfile(null) } });
    body = el('div', {},
      el('section', { class: 'card' },
        el('div', { class: 'actions spread' },
          el('div', {}, el('h2', { text: 'SMTP profiles' }), el('p', { class: 'hint', text: `Passwords are read from ${mailRes.password_env_prefix}* environment variables.` })),
          addMailBtn),
        profiles.length === 0 ? el('p', { class: 'hint', text: 'No SMTP profile configured yet.' }) : el('div', { class: 'table-wrap' },
          el('table', { class: 'table' },
            el('thead', {}, el('tr', {}, ['Scope', 'Host', 'From', 'Password env', 'Actions'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
            el('tbody', {}, profiles.map((p) => {
              const editBtn = el('button', { type: 'button', class: 'btn btn-small', text: 'Edit', on: { click: () => editMailProfile(p) } });
              const delBtn = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Delete', on: { click: async () => {
                if (!(await confirmDialog('Delete SMTP profile?', `Remove profile for ${p.solution || 'server-wide'}?`, 'Delete', true))) return;
                api.deleteMailProfile(p.solution || '').then(() => { ctx.flash('success', 'SMTP profile removed.'); renderConfiguration(main, ctx, 'mail'); }).catch((e) => msg.error(e));
              } } });
              return el('tr', {},
                el('td', { class: 'mono', text: p.solution || 'Server-wide' }),
                el('td', { class: 'mono', text: `${p.host}:${p.port} (${p.security})` }),
                el('td', { text: p.from_address }),
                el('td', {}, el('span', { class: 'mono', text: p.password_env || '-' }), ' ', statusBadgeFor(p.password_available ? 'ok' : 'missing')),
                el('td', {}, el('div', { class: 'row-actions' }, editBtn, delBtn)));
            }))))),
      el('section', { class: 'card' },
        el('h2', { text: 'Solutions allowed to use the server-wide profile' }),
        solutions.length === 0 ? el('p', { class: 'hint', text: 'No hosted solutions yet.' }) : el('div', { class: 'checks' },
          solutions.map((db) => {
            const cb = el('input', { type: 'checkbox', checked: grantedSet.has(db) });
            cb.addEventListener('change', async () => {
              try {
                await api.setServerMailAccess(db, cb.checked);
                msg.show('success', `Updated server SMTP access for ${db}.`);
              } catch (err) {
                cb.checked = !cb.checked;
                msg.error(err);
              }
            });
            return el('label', { class: 'check' }, cb, ' ', db);
          }))));
  } else {
    const smtpEnabled = el('input', { type: 'checkbox', checked: Boolean(notif.smtp_enabled) });
    const smtpHost = el('input', { type: 'text', value: notif.smtp_host || '' });
    const smtpPort = el('input', { type: 'text', value: String(notif.smtp_port || 587) });
    const smtpFrom = el('input', { type: 'text', value: notif.smtp_from_email || '' });
    const webhookEnabled = el('input', { type: 'checkbox', checked: Boolean(notif.webhook_enabled) });
    const webhookURL = el('input', { type: 'text', value: notif.webhook_url || '' });
    const saveBtn = el('button', { type: 'submit', class: 'btn btn-primary', text: 'Save notifications' });
    const testBtn = el('button', { type: 'button', class: 'btn', text: 'Send test alert', on: { click: () => busy(testBtn, async () => {
      try { const res = await api.testNotification(); msg.show('success', `Test notification sent at ${formatDate(res.sent_at)}.`); }
      catch (err) { msg.error(err); }
    }) } });
    const form = el('form', {},
      el('div', { class: 'checks' },
        el('label', { class: 'check' }, smtpEnabled, ' SMTP alerts enabled'),
        el('label', { class: 'check' }, webhookEnabled, ' Webhook alerts enabled')),
      el('div', { class: 'grid-form' },
        field('SMTP host', smtpHost),
        field('SMTP port', smtpPort),
        field('SMTP from address', smtpFrom),
        field('Webhook URL', webhookURL)),
      el('div', { class: 'actions spread' }, testBtn, saveBtn));
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      busy(saveBtn, async () => {
        try {
          await api.updateNotifications({
            ...notif,
            smtp_enabled: smtpEnabled.checked,
            smtp_host: smtpHost.value.trim(),
            smtp_port: Number.parseInt(smtpPort.value.trim(), 10) || 587,
            smtp_from_email: smtpFrom.value.trim(),
            webhook_enabled: webhookEnabled.checked,
            webhook_url: webhookURL.value.trim(),
          });
          ctx.flash('success', 'Notification settings saved.');
          renderConfiguration(main, ctx, 'notifications');
        } catch (err) { msg.error(err); }
      });
    });
    body = el('section', { class: 'card' }, el('h2', { text: 'Server alert notifications' }), form);
  }

  page(main, 'Configuration', flash, subnav(tabs, tab, (next) => renderConfiguration(main, ctx, next)), msg.node, body);
}

// --- Access Paths / Connectors -----------------------------------------------

export async function renderAccessPaths(main, ctx) {
  const msg = messages();
  page(main, 'Access paths', ctx.takeFlash(), msg.node, el('p', { class: 'hint', text: 'Loading access paths...' }));

  let settings;
  try {
    settings = await api.settings();
  } catch (err) {
    page(main, 'Access paths', msg.node);
    msg.error(err);
    return;
  }

  const paths = settings.access_paths || {};
  const rest = paths.rest_api || {};
  const web = paths.web_client || {};
  const dapi = paths.data_api || {};
  const aliases = dapi.databases || [];

  const cards = el('div', { class: 'stats-grid' },
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'REST API (/api/v1)' }),
      el('div', { class: 'stat-value' }, statusBadgeFor('enabled')),
      el('p', { class: 'stat-meta', text: `Session TTL: ${formatDuration(rest.session_ttl_seconds)} · Channel secret: ${rest.custom_channel_secret ? 'custom key set' : 'built-in default'}` }),
      el('p', { class: 'hint', text: `Public DB creation: ${rest.allow_public_database_creation ? 'enabled' : 'disabled (owner/setup code required)'}` })),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'File4Base Web Client' }),
      el('div', { class: 'stat-value' }, statusBadgeFor('enabled')),
      el('p', { class: 'stat-meta', text: `CORS origins: ${(web.cors_allowed_origins || []).length > 0 ? web.cors_allowed_origins.join(', ') : 'same-origin only'}` }),
      el('p', { class: 'hint', text: `Trusted proxies: ${(web.trusted_proxies || []).length > 0 ? web.trusted_proxies.join(', ') : 'none (direct peer IP)'}` })),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'FileMaker Data API (/fmi/data)' }),
      el('div', { class: 'stat-value' }, statusBadgeFor(dapi.enabled ? 'enabled' : 'off')),
      el('p', { class: 'stat-meta', text: `Product: ${dapi.product_name || 'File4Base Data API'} · Idle TTL: ${formatDuration(dapi.session_ttl_seconds)}` }),
      el('p', { class: 'hint', text: `Configured via ${dapi.env_var || 'FILE4BASE_DATA_API_DATABASES'}` })),
    el('section', { class: 'stat-card' },
      el('div', { class: 'stat-label', text: 'OData (/fmi/odata/v4)' }),
      el('div', { class: 'stat-value' }, statusBadgeFor(odata.enabled ? 'enabled' : 'off')),
      el('p', { class: 'stat-meta', text: 'OData v4 REST connector with fmodata & field privileges (#208).' }),
      el('p', { class: 'hint', text: `Configured via ${odata.env_var || 'FILE4BASE_DATA_API_DATABASES'}` })),
  );

  const dapiCard = el('section', { class: 'card' },
    el('h2', { text: 'Data API exposed solutions' }),
    aliases.length === 0
      ? el('p', { class: 'hint', text: 'No database is exposed to /fmi/data. Set FILE4BASE_DATA_API_DATABASES in .env and restart the API container to enable it.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('thead', {}, el('tr', {}, ['Data API name', 'Target database'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, aliases.map((a) => el('tr', {},
          el('td', { text: a.name }),
          el('td', { class: 'mono', text: a.database })))))));

  page(main, 'Access paths', msg.node, cards, dapiCard);
}

// --- Logs & Audit ------------------------------------------------------------

function csvCell(value) {
  let s = String(value ?? '');
  if (/^[=+\-@\t\r]/.test(s)) s = `'${s}`;
  return `"${s.replace(/"/g, '""')}"`;
}

export async function renderLogs(main, ctx, state = { q: '', category: 'all', status: 'all' }) {
  const msg = messages();
  const flash = ctx.takeFlash();
  page(main, 'Logs & audit', flash, msg.node, el('p', { class: 'hint', text: 'Loading audit logs...' }));

  let auditRes, serviceRes;
  try {
    [auditRes, serviceRes] = await Promise.all([
      api.auditLogs(),
      api.serviceLogs('file4base-api').catch(() => ({ lines: [] })),
    ]);
  } catch (err) {
    page(main, 'Logs & audit', flash, msg.node);
    msg.error(err);
    return;
  }

  const events = auditRes.events || [];
  const categories = [...new Set(events.map((e) => e.category).filter(Boolean))].sort();
  const rerender = (next = state) => renderLogs(main, ctx, next);

  const filtered = events.filter((e) => {
    if (state.category !== 'all' && e.category !== state.category) return false;
    if (state.status !== 'all' && (e.status || '').toLowerCase() !== state.status) return false;
    if (state.q) {
      const hay = `${e.action} ${e.actor} ${e.database} ${e.target} ${e.details}`.toLowerCase();
      if (!hay.includes(state.q)) return false;
    }
    return true;
  });

  const qInput = el('input', { type: 'search', value: state.q, placeholder: 'Search actor, action, target', attrs: { 'aria-label': 'Search audit events' } });
  const catSelect = el('select', { attrs: { 'aria-label': 'Filter by category' } },
    el('option', { value: 'all', text: 'All categories' }),
    categories.map((c) => el('option', { value: c, text: c })));
  catSelect.value = state.category;
  const statusSelect = el('select', { attrs: { 'aria-label': 'Filter by outcome' } },
    ['all', 'success', 'warning', 'error', 'failure', 'refused'].map((s) => el('option', { value: s, text: s === 'all' ? 'All outcomes' : s })));
  statusSelect.value = state.status;

  const filterForm = el('form', { class: 'inline' },
    qInput, catSelect, statusSelect,
    el('button', { type: 'submit', class: 'btn btn-small', text: 'Apply' }));
  filterForm.addEventListener('submit', (e) => {
    e.preventDefault();
    rerender({ q: qInput.value.trim().toLowerCase(), category: catSelect.value, status: statusSelect.value });
  });

  const dlCSV = el('button', { type: 'button', class: 'btn btn-small', text: 'Download CSV', on: { click: () => {
    const header = ['timestamp', 'category', 'action', 'actor', 'database', 'target', 'status', 'details'];
    const lines = [header.join(','), ...filtered.map((ev) => header.map((k) => csvCell(ev[k])).join(','))];
    saveClientFile('file4base-audit-logs.csv', 'text/csv;charset=utf-8', lines.join('\r\n'));
  } } });
  const dlJSON = el('button', { type: 'button', class: 'btn btn-small', text: 'Download JSON', on: { click: () => {
    saveClientFile('file4base-audit-logs.json', 'application/json', JSON.stringify(filtered, null, 2));
  } } });
  const clearBtn = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Clear buffer' });
  clearBtn.addEventListener('click', async () => {
    const ok = await confirmDialog('Clear in-memory audit log?',
      'This rotates the in-memory audit buffer. Host recovery events stored in file4base_control are preserved.',
      'Clear log', true);
    if (!ok) return;
    busy(clearBtn, async () => {
      try { await api.clearAuditLogs(); ctx.flash('success', 'In-memory audit buffer cleared.'); rerender(state); }
      catch (err) { msg.error(err); }
    });
  });

  const auditCard = el('section', { class: 'card' },
    el('div', { class: 'actions spread' },
      filterForm,
      el('div', { class: 'inline' },
        dlCSV, dlJSON, clearBtn,
        el('button', { type: 'button', class: 'btn btn-small', text: 'Refresh', on: { click: () => rerender(state) } }))),
    filtered.length === 0
      ? el('p', { class: 'hint', text: 'No audit events match the current filters.' })
      : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
        el('caption', { class: 'sr-only', text: 'Server audit events' }),
        el('thead', {}, el('tr', {}, ['Time', 'Category', 'Action', 'Actor', 'Database', 'Target', 'Outcome', 'Details'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
        el('tbody', {}, filtered.map((ev) => el('tr', {},
          el('td', { text: formatDate(ev.timestamp) }),
          el('td', { class: 'mono', text: ev.category }),
          el('td', { text: ev.action }),
          el('td', { text: ev.actor || '-' }),
          el('td', { class: 'mono', text: ev.database || '-' }),
          el('td', { text: ev.target || '-' }),
          el('td', {}, statusBadgeFor(ev.status)),
          el('td', { class: 'mono', text: ev.details || '' }),
        ))))));

  const lines = (serviceRes && serviceRes.lines) || [];
  const serviceCard = el('details', { class: 'card' },
    el('summary', { text: `Recent API service log (${lines.length} lines)` }),
    lines.length === 0
      ? el('p', { class: 'hint', text: 'No service request lines recorded yet.' })
      : el('pre', { class: 'command mono', text: lines.join('\n') }));

  page(main, 'Logs & audit', flash, msg.node, auditCard, serviceCard);
}
