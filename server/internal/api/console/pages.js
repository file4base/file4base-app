// Pages of the console. Each render function fills the main element and
// keeps no state outside it, so a route change starts from the server.

import { api, setToken, ApiError } from './api.js';
import { el, clear, field, notice, formatDate, openDialog, confirmDialog, passwordInputs } from './dom.js';

const SETUP_CODE_COMMAND = "docker logs file4base-api 2>&1 | grep 'setup code'";

export const LEVEL_LABELS = {
  none: 'No access',
  read_only: 'Read only',
  read_write: 'Read & write',
  full: 'Full (owner)',
};

const LEVEL_SHORT = { none: 'None', read_only: 'Read', read_write: 'Write', full: 'Full' };

// --- shared ------------------------------------------------------------------

function page(main, title, ...content) {
  clear(main);
  document.title = `${title} - File4Base Server Console`;
  // Native append would print a missing part (no flash message) as "null".
  main.append(el('h1', { text: title }), ...content.filter((c) => c != null));
  main.focus({ preventScroll: true });
}

// messages is the message area of a page: show() replaces its content.
function messages() {
  const box = el('div', { class: 'messages', attrs: { 'aria-live': 'polite' } });
  return {
    node: box,
    show(kind, text) { clear(box).append(notice(kind, text)); },
    error(err) { clear(box).append(notice('error', err instanceof ApiError ? err.message : String(err))); },
    clear() { clear(box); },
  };
}

// busy disables a button while a promise runs.
async function busy(button, fn) {
  button.disabled = true;
  try {
    return await fn();
  } finally {
    button.disabled = false;
  }
}

function rolesText(roles) {
  return roles && roles.length > 0 ? roles.join(', ') : 'none';
}

function statusBadge(active) {
  return el('span', { class: active ? 'badge badge-on' : 'badge badge-off', text: active ? 'Active' : 'Disabled' });
}

// mustChangeBadge marks an account whose holder has to change its password.
function mustChangeBadge(account) {
  return account.must_change_password ? el('span', { class: 'badge badge-off', text: 'Password to change' }) : null;
}

// --- setup and sign-in -------------------------------------------------------

export function renderSetup(main, ctx) {
  const msg = messages();
  const code = el('input', { type: 'text', autocomplete: 'off', spellcheck: false, required: true, placeholder: 'XXXX-XXXX-XXXX-XXXX', class: 'mono' });
  const name = el('input', { type: 'text', autocomplete: 'username', required: true, maxLength: 64 });
  const pw = passwordInputs();
  const submit = el('button', { type: 'submit', class: 'btn btn-primary', text: 'Create the administrator' });
  const form = el('form', { class: 'card narrow' },
    el('p', { text: 'This server has no administrator yet. Create the first one here; it can then manage the other server accounts and their access.' }),
    el('p', { text: 'The server prints a setup code in its log at each start until this is done. On a Docker install, read it with:' }),
    el('pre', { class: 'command' }, el('code', { text: SETUP_CODE_COMMAND })),
    el('p', { class: 'hint', text: 'If FILE4BASE_SETUP_CODE is set, enter that value: it is not printed. A printed code is valid until the server restarts.' }),
    msg.node,
    field('Setup code', code),
    field('Username', name, 'No @ and no spaces; at most 64 bytes.'),
    ...pw.fields,
    el('div', { class: 'actions' }, submit));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    const password = pw.check();
    if (password === null) return;
    msg.clear();
    await busy(submit, async () => {
      try {
        await api.setup(code.value.trim(), name.value.trim(), password);
      } catch (err) {
        if (err.code === 'already_set_up') {
          ctx.flash('info', err.message);
          ctx.navigate('#/sign-in');
          return;
        }
        msg.error(err);
        return;
      }
      try {
        const res = await api.login(name.value.trim(), password);
        setToken(res.token);
        ctx.flash('success', `The administrator ${res.account.name} was created.`);
        ctx.navigate('#/accounts');
      } catch (err) {
        ctx.flash('success', 'The administrator was created. Sign in to continue.');
        ctx.navigate('#/sign-in');
      }
    });
  });
  page(main, 'Set up this server', ctx.takeFlash(), form);
  code.focus();
}

export function renderSignIn(main, ctx) {
  const msg = messages();
  const name = el('input', { type: 'text', autocomplete: 'username', required: true, maxLength: 64 });
  const password = el('input', { type: 'password', autocomplete: 'current-password', required: true });
  const submit = el('button', { type: 'submit', class: 'btn btn-primary', text: 'Sign in' });
  // Any server account changes its own password with the current one.
  const change = el('button', { type: 'button', class: 'btn', text: 'Change my password', on: { click: () => {
    if (!form.reportValidity()) return;
    const current = password.value;
    password.value = '';
    renderChangePassword(main, ctx, name.value.trim(), current, false);
  } } });
  const form = el('form', { class: 'card narrow' },
    el('p', { text: 'Sign in with a server account that has the administer_server role.' }),
    msg.node,
    field('Username', name),
    field('Password', password),
    el('div', { class: 'actions' }, change, submit));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    msg.clear();
    await busy(submit, async () => {
      const current = password.value;
      password.value = '';
      try {
        const res = await api.login(name.value.trim(), current);
        setToken(res.token);
        ctx.navigate('#/dashboard');
      } catch (err) {
        if (err.code === 'password_change_required') {
          renderChangePassword(main, ctx, name.value.trim(), current, true);
          return;
        }
        msg.show('error', err.status === 401 ? 'The username or the password is not right.' : err.message);
      }
    });
  });
  page(main, 'Sign in', ctx.takeFlash(), form);
  name.focus();
}

// renderChangePassword asks for a new password, after a sign-in was refused
// with password_change_required (required) or at the holder's request. The
// current password stays in this page's closure only, and is dropped once
// the change is sent.
function renderChangePassword(main, ctx, name, current, required) {
  const msg = messages();
  const pw = passwordInputs('New password');
  const submit = el('button', { type: 'submit', class: 'btn btn-primary', text: 'Change the password' });
  const cancel = el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => { current = ''; renderSignIn(main, ctx); } } });
  const form = el('form', { class: 'card narrow' },
    el('p', { text: required
      ? `An administrator set the password of ${name} to be changed. Choose a new one to sign in.`
      : `Choose a new password for ${name}. Its other sessions end when it changes.` }),
    msg.node,
    ...pw.fields,
    el('div', { class: 'actions' }, cancel, submit));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    const next = pw.check();
    if (next === null) return;
    msg.clear();
    await busy(submit, async () => {
      try {
        await api.changePassword(name, current, next);
      } catch (err) {
        if (err.status === 401 || err.status === 409) {
          current = '';
          ctx.flash('error', err.status === 401 ? 'The username or the password is not right.' : err.message);
          renderSignIn(main, ctx);
          return;
        }
        msg.error(err);
        return;
      }
      current = '';
      try {
        const res = await api.login(name, next);
        setToken(res.token);
        ctx.flash('success', 'The password was changed.');
        ctx.navigate('#/dashboard');
      } catch (err) {
        ctx.flash(err.code === 'no_server_role' ? 'info' : 'error', `The password was changed. ${err.message}`);
        renderSignIn(main, ctx);
      }
    });
  });
  page(main, 'Change your password', form);
  pw.first.focus();
}

// --- account actions shared by the list and the account page ----------------

async function askPassword(account) {
  return openDialog(`Set the password of ${account.name}`, (close) => {
    const pw = passwordInputs('New password');
    // Checked by default: whoever sets a password for someone else knows it.
    const mustChange = el('input', { type: 'checkbox', checked: true });
    const form = el('form', {},
      el('p', { class: 'hint', text: 'The account\'s sessions end when its password changes.' }),
      ...pw.fields,
      el('div', { class: 'checks' },
        el('label', {}, mustChange, ' Must be changed at the next sign-in')),
      el('div', { class: 'actions' },
        el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(null) } }),
        el('button', { type: 'submit', class: 'btn btn-primary', text: 'Set the password' })));
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      if (!form.reportValidity()) return;
      const value = pw.check();
      if (value !== null) close({ password: value, mustChange: mustChange.checked });
    });
    setTimeout(() => pw.first.focus(), 0);
    return form;
  });
}

const accountActions = {
  async toggle(account) {
    return api.updateAccount(account.id, account.revision, { active: !account.active });
  },
  async password(account) {
    const value = await askPassword(account);
    if (value === null) return null;
    return api.setPassword(account.id, account.revision, value.password, value.mustChange);
  },
  async remove(account) {
    const ok = await confirmDialog(`Delete ${account.name}?`,
      `The account ${account.name}, its roles and its grants are deleted, and its sessions end. This cannot be undone.`,
      'Delete the account', true);
    if (!ok) return null;
    await api.deleteAccount(account.id, account.revision);
    return true;
  },
};

// --- accounts ----------------------------------------------------------------

export async function renderAccounts(main, ctx) {
  const msg = messages();
  const sub = el('nav', { class: 'subnav', attrs: { 'aria-label': 'Administration tabs' } },
    el('a', { href: '#/accounts', class: 'subnav-btn active', attrs: { 'aria-current': 'page' }, text: 'Server accounts' }),
    el('a', { href: '#/overview', class: 'subnav-btn', text: 'Access overview' }));
  const body = el('div', { class: 'card' }, el('p', { class: 'hint', text: 'Loading...' }));
  page(main, 'Administration', ctx.takeFlash(), sub, msg.node, newAccountForm(ctx, msg), body);

  let accounts;
  try {
    accounts = await api.accounts();
  } catch (err) {
    clear(body);
    msg.error(err);
    return;
  }
  const rerender = () => renderAccounts(main, ctx);
  const run = async (button, fn, done) => {
    msg.clear();
    await busy(button, async () => {
      try {
        const result = await fn();
        if (result === null) return;
        ctx.flash('success', done);
        rerender();
      } catch (err) {
        if (err.code === 'revision_mismatch') {
          ctx.flash('warning', err.message);
          rerender();
          return;
        }
        msg.error(err);
      }
    });
  };

  const rows = accounts.map((a) => {
    const toggle = el('button', { type: 'button', class: 'btn btn-small', text: a.active ? 'Disable' : 'Enable' });
    toggle.addEventListener('click', () => run(toggle, () => accountActions.toggle(a), `${a.name} is ${a.active ? 'disabled' : 'enabled'}.`));
    const pwd = el('button', { type: 'button', class: 'btn btn-small', text: 'Set password' });
    pwd.addEventListener('click', () => run(pwd, () => accountActions.password(a), `The password of ${a.name} was changed.`));
    const del = el('button', { type: 'button', class: 'btn btn-small btn-danger', text: 'Delete' });
    del.addEventListener('click', () => run(del, () => accountActions.remove(a), `${a.name} was deleted.`));
    const self = ctx.session && ctx.session.account && ctx.session.account.id === a.id;
    return el('tr', {},
      el('th', { attrs: { scope: 'row' } },
        el('a', { href: `#/accounts/${encodeURIComponent(a.id)}`, text: a.name }),
        self ? el('span', { class: 'tag', text: 'you' }) : null),
      el('td', {}, statusBadge(a.active), ' ', mustChangeBadge(a)),
      el('td', { text: rolesText(a.roles) }),
      el('td', { text: formatDate(a.updated_at) }),
      el('td', {}, el('div', { class: 'row-actions' }, toggle, pwd, del)));
  });
  clear(body).append(accounts.length === 0
    ? el('p', { text: 'No server account yet.' })
    : el('div', { class: 'table-wrap' }, el('table', { class: 'table' },
      el('caption', { class: 'sr-only', text: 'Server accounts' }),
      el('thead', {}, el('tr', {},
        ['Name', 'Status', 'Server roles', 'Last change', 'Actions'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })))),
      el('tbody', {}, rows))));
}

function newAccountForm(ctx, msg) {
  const name = el('input', { type: 'text', autocomplete: 'off', required: true, maxLength: 64 });
  const pw = passwordInputs();
  const active = el('input', { type: 'checkbox', checked: true });
  const admin = el('input', { type: 'checkbox' });
  const submit = el('button', { type: 'submit', class: 'btn btn-primary', text: 'Create the account' });
  const form = el('form', { class: 'grid-form' },
    field('Username', name, 'No @ and no spaces; at most 64 bytes.'),
    ...pw.fields,
    el('div', { class: 'checks' },
      el('label', {}, active, ' Active'),
      el('label', {}, admin, ' Server administrator (administer_server)')),
    el('div', { class: 'actions' }, submit));
  form.addEventListener('submit', async (event) => {
    event.preventDefault();
    if (!form.reportValidity()) return;
    const password = pw.check();
    if (password === null) return;
    msg.clear();
    await busy(submit, async () => {
      try {
        const acc = await api.createAccount({
          name: name.value.trim(), password, active: active.checked,
          roles: admin.checked ? ['administer_server'] : [],
        });
        ctx.flash('success', `${acc.name} was created. Give it access on its page.`);
        ctx.navigate(`#/accounts/${encodeURIComponent(acc.id)}`);
      } catch (err) {
        msg.error(err);
      }
    });
  });
  return el('details', { class: 'card' }, el('summary', { text: 'New server account' }), form);
}

// --- one account ---------------------------------------------------------------

export async function renderAccount(main, ctx, id) {
  const msg = messages();
  const flash = ctx.takeFlash();
  page(main, 'Server account', flash, el('p', { class: 'hint', text: 'Loading...' }));
  let account;
  let grants;
  let model;
  let databases;
  try {
    [account, grants, model, databases] = await Promise.all([api.account(id), api.grants(id), ctx.accessModel(), api.solutions(id)]);
  } catch (err) {
    page(main, 'Server account', el('p', {}, el('a', { href: '#/accounts', text: 'All server accounts' })), flash, msg.node);
    msg.error(err);
    return;
  }
  const rerender = () => renderAccount(main, ctx, id);
  const handle = (err) => {
    if (err.code === 'revision_mismatch') {
      ctx.flash('warning', err.message);
      rerender();
      return;
    }
    msg.error(err);
  };

  // Header: status and account actions.
  const toggle = el('button', { type: 'button', class: 'btn', text: account.active ? 'Disable' : 'Enable' });
  toggle.addEventListener('click', () => busy(toggle, async () => {
    try {
      await accountActions.toggle(account);
      ctx.flash('success', `${account.name} is ${account.active ? 'disabled' : 'enabled'}.`);
      rerender();
    } catch (err) { handle(err); }
  }));
  const pwd = el('button', { type: 'button', class: 'btn', text: 'Set password' });
  pwd.addEventListener('click', () => busy(pwd, async () => {
    try {
      if (await accountActions.password(account) === null) return;
      ctx.flash('success', `The password of ${account.name} was changed.`);
      rerender();
    } catch (err) { handle(err); }
  }));
  const del = el('button', { type: 'button', class: 'btn btn-danger', text: 'Delete' });
  del.addEventListener('click', () => busy(del, async () => {
    try {
      if (await accountActions.remove(account) === null) return;
      ctx.flash('success', `${account.name} was deleted.`);
      ctx.navigate('#/accounts');
    } catch (err) { handle(err); }
  }));

  const summary = el('div', { class: 'card account-head' },
    el('div', {},
      el('p', { class: 'account-name' }, account.name, ' ', statusBadge(account.active), ' ', mustChangeBadge(account)),
      el('p', { class: 'hint', text: `Revision ${account.revision}, last changed ${formatDate(account.updated_at)}. Any change ends the account's open sessions.` })),
    el('div', { class: 'actions' }, toggle, pwd, del));

  page(main, `Server account ${account.name}`,
    el('p', {}, el('a', { href: '#/accounts', text: 'All server accounts' })),
    flash, msg.node, summary,
    rolesCard(account, model, msg, handle, ctx, rerender),
    grantsCard(account, grants, databases, msg, handle, ctx, rerender));
}

function rolesCard(account, model, msg, handle, ctx, rerender) {
  const boxes = model.roles.map((role) => {
    const reserved = role.status !== 'enforced';
    const box = el('input', { type: 'checkbox', checked: account.roles.includes(role.name), disabled: reserved, value: role.name });
    return el('label', { class: reserved ? 'check reserved' : 'check' }, box, ' ', el('code', { text: role.name }),
      reserved ? el('span', { class: 'tag', text: 'not available yet' }) : null);
  });
  const save = el('button', { type: 'button', class: 'btn btn-primary', text: 'Save the roles' });
  save.addEventListener('click', () => busy(save, async () => {
    msg.clear();
    const roles = boxes.map((l) => l.querySelector('input')).filter((b) => b.checked && !b.disabled).map((b) => b.value);
    try {
      await api.setRoles(account.id, account.revision, roles);
      ctx.flash('success', `The roles of ${account.name} were saved.`);
      rerender();
    } catch (err) { handle(err); }
  }));
  return el('section', { class: 'card' },
    el('h2', { text: 'Server roles' }),
    el('p', { class: 'hint', text: 'administer_server manages accounts, access and the server. Without a server role, the account cannot sign in to the console.' }),
    el('div', { class: 'checks' }, boxes),
    el('div', { class: 'actions' }, save));
}

// --- grants table --------------------------------------------------------------

function grantRow(grant, onRemove) {
  const level = el('select', { attrs: { 'aria-label': `Access level for ${grant.database === '*' ? 'all solutions (default)' : grant.database}` } },
    Object.entries(LEVEL_LABELS).map(([value, label]) => el('option', { value, text: label, selected: grant.level === value })));
  const check = (checked, label) => el('input', { type: 'checkbox', checked, attrs: { 'aria-label': label } });
  const client = check(grant.paths.client, 'Desktop & web client');
  const exp = check(grant.export, 'Export');
  const imp = check(grant.import, 'Import');
  const design = check(grant.design, 'Design');
  const reservedSelect = (label) => el('select', { disabled: true, attrs: { 'aria-label': `${label} (not available yet)` } }, el('option', { text: 'Off' }));
  const sync = () => {
    const full = level.value === 'full';
    for (const box of [exp, imp, design]) {
      if (full) box.checked = true;
      box.disabled = full;
    }
    if (!full && level.value !== 'read_write') {
      design.checked = false;
      design.disabled = true;
    }
  };
  level.addEventListener('change', sync);
  sync();
  const remove = el('button', { type: 'button', class: 'btn btn-small', text: 'Remove' });
  const row = el('tr', { class: grant.database === '*' ? 'default-row' : '' },
    el('th', { attrs: { scope: 'row' } }, grant.database === '*'
      ? [el('span', { text: 'All solutions (default)' }), el('span', { class: 'hint block', text: 'Every solution without its own row, including those created later.' })]
      : el('span', { text: grant.database })),
    el('td', {}, level), el('td', { class: 'center' }, client), el('td', { class: 'center' }, exp),
    el('td', { class: 'center' }, imp), el('td', { class: 'center' }, design),
    el('td', { class: 'center reserved' }, reservedSelect('Data API')),
    el('td', { class: 'center reserved' }, reservedSelect('OData')),
    el('td', { class: 'center reserved' }, check(false, 'Run scripts (not available yet)')),
    el('td', {}, remove));
  row.querySelector('.reserved input').disabled = true;
  remove.addEventListener('click', () => onRemove(row));
  row.grant = () => ({
    database: grant.database,
    level: level.value,
    paths: { client: client.checked, data_api: 'off', odata: 'off' },
    export: exp.checked,
    import: imp.checked,
    design: design.checked,
    run_scripts: false,
  });
  row.database = grant.database;
  return row;
}

function grantsCard(account, grants, databases, msg, handle, ctx, rerender) {
  const tbody = el('tbody');
  const solutionNames = new Map(databases.map((d) => [d.database, d.solution_name]));
  const sorted = [...grants].sort((a, b) => (a.database === '*' ? -1 : b.database === '*' ? 1 : a.database.localeCompare(b.database)));
  const empty = el('tr', { class: 'empty-row' }, el('td', { attrs: { colspan: 10 }, text: 'No grant: this account opens no solution.' }));
  const dirty = el('span', { class: 'hint', text: '' });
  const markDirty = () => { dirty.textContent = 'Unsaved changes.'; };
  const rows = () => [...tbody.querySelectorAll('tr')].filter((r) => r.grant);
  const refresh = () => {
    empty.remove();
    if (rows().length === 0) tbody.append(empty);
    const used = new Set(rows().map((r) => r.database));
    clear(picker);
    picker.append(el('option', { value: '', text: 'Choose a solution...' }));
    if (!used.has('*')) picker.append(el('option', { value: '*', text: 'All solutions (default)' }));
    for (const d of databases) {
      if (!used.has(d.database)) {
        const label = d.solution_name && d.solution_name !== d.database ? `${d.database} (${d.solution_name})` : d.database;
        picker.append(el('option', { value: d.database, text: label }));
      }
    }
    add.disabled = picker.options.length <= 1;
  };
  const removeRow = (row) => { row.remove(); markDirty(); refresh(); };
  const addRow = (grant) => {
    const row = grantRow(grant, removeRow);
    row.addEventListener('change', markDirty);
    if (grant.database === '*') tbody.prepend(row);
    else tbody.append(row);
    return row;
  };
  for (const g of sorted) addRow(g);

  const picker = el('select', { attrs: { 'aria-label': 'Solution to add' } });
  const add = el('button', { type: 'button', class: 'btn', text: 'Add a row' });
  add.addEventListener('click', () => {
    if (!picker.value) return;
    const row = addRow({ database: picker.value, level: 'read_only', paths: { client: true }, export: false, import: false, design: false });
    markDirty();
    refresh();
    row.querySelector('select').focus();
  });
  refresh();

  const save = el('button', { type: 'button', class: 'btn btn-primary', text: 'Save the access' });
  save.addEventListener('click', () => busy(save, async () => {
    msg.clear();
    try {
      await api.replaceGrants(account.id, account.revision, rows().map((r) => r.grant()));
      ctx.flash('success', `The access of ${account.name} was saved.`);
      rerender();
    } catch (err) { handle(err); }
  }));
  const reset = el('button', { type: 'button', class: 'btn', text: 'Discard changes', on: { click: rerender } });

  const reservedHead = (text) => el('th', { attrs: { scope: 'col' }, class: 'reserved', title: 'Not available yet' }, text, el('span', { class: 'sr-only', text: ' (not available yet)' }));
  return el('section', { class: 'card' },
    el('h2', { text: 'Access to solutions' }),
    el('p', { class: 'hint', text: 'A solution\'s own row replaces the default row for that solution. Full access includes export, import and design; design needs read and write or full access. The greyed columns are not available yet.' }),
    el('div', { class: 'table-wrap' },
      el('table', { class: 'table grants' },
        el('caption', { class: 'sr-only', text: `Access of ${account.name}` }),
        el('thead', {}, el('tr', {},
          el('th', { attrs: { scope: 'col' }, text: 'Solution' }),
          ['Access level', 'Desktop & web client', 'Export', 'Import', 'Design'].map((h) => el('th', { attrs: { scope: 'col' }, text: h })),
          reservedHead('Data API'), reservedHead('OData'), reservedHead('Run scripts'),
          el('th', { attrs: { scope: 'col' } }, el('span', { class: 'sr-only', text: 'Remove' })))),
        tbody)),
    el('div', { class: 'actions spread' },
      el('div', { class: 'inline' }, picker, add),
      el('div', { class: 'inline' }, dirty, reset, save)),
    solutionNames.size === 0 ? el('p', { class: 'hint', text: 'No solution is registered on this server yet; only the default row can be added.' }) : null);
}

// --- access overview -----------------------------------------------------------

function describeCell(cell, isDefaultRow) {
  if (!cell || !cell.source) return { level: 'none', kind: 'nogrant', text: 'no grant' };
  if (!isDefaultRow && cell.source === '*') return { level: cell.level, kind: 'inherited', text: 'from the default' };
  return { level: cell.level, kind: 'explicit', text: isDefaultRow ? 'the default' : 'own grant' };
}

function grantFromCell(database, cell, level) {
  const base = cell && cell.source ? cell : { paths: { client: true }, export: false, import: false, design: false };
  const keepDesign = level === 'read_write' && base.design;
  return {
    database, level,
    paths: { client: base.paths.client, data_api: 'off', odata: 'off' },
    export: level === 'full' ? true : base.export,
    import: level === 'full' ? true : base.import,
    design: level === 'full' ? true : keepDesign,
    run_scripts: false,
  };
}

async function chooseLevel(accountName, database, info, isDefaultRow) {
  return openDialog(`${accountName} on ${database === '*' ? 'all solutions (default)' : database}`, (close) => {
    const options = Object.entries(LEVEL_LABELS).map(([value, label]) => ({ value, label }));
    if (!isDefaultRow && info.kind === 'explicit') options.unshift({ value: 'inherit', label: 'Remove the own grant (use the default)' });
    if (isDefaultRow && info.kind !== 'nogrant') options.unshift({ value: 'inherit', label: 'Remove the default grant' });
    const name = `level-${Date.now()}`;
    const radios = options.map((o) => el('label', { class: 'check' },
      el('input', { type: 'radio', name, value: o.value, checked: o.value === info.level && o.value !== 'inherit' && info.kind !== 'inherited' && info.kind !== 'nogrant' }),
      ' ', o.label));
    const form = el('form', {},
      el('p', { class: 'hint', text: `Now: ${LEVEL_LABELS[info.level]} (${info.text}).` }),
      el('fieldset', {}, el('legend', { text: 'New access level' }), radios),
      el('p', { class: 'hint', text: 'The change is applied with the other pending changes when you save.' }),
      el('div', { class: 'actions' },
        el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(null) } }),
        el('button', { type: 'submit', class: 'btn btn-primary', text: 'Apply' })));
    form.addEventListener('submit', (event) => {
      event.preventDefault();
      const chosen = form.querySelector('input:checked');
      close(chosen ? chosen.value : null);
    });
    return form;
  });
}

// state.pending keeps the unsaved changes across pages and searches; only
// Discard, a save or leaving the page drops them.
export async function renderOverview(main, ctx, state = { page: 1, q: '', pending: new Map() }) {
  const msg = messages();
  const flash = ctx.takeFlash();
  const sub = el('nav', { class: 'subnav', attrs: { 'aria-label': 'Administration tabs' } },
    el('a', { href: '#/accounts', class: 'subnav-btn', text: 'Server accounts' }),
    el('a', { href: '#/overview', class: 'subnav-btn active', attrs: { 'aria-current': 'page' }, text: 'Access overview' }));
  page(main, 'Administration', flash, sub, msg.node, el('p', { class: 'hint', text: 'Loading...' }));
  let matrix;
  let accounts;
  try {
    [matrix, accounts] = await Promise.all([api.matrix(state.page, state.q), api.accounts()]);
  } catch (err) {
    page(main, 'Access overview', flash, msg.node);
    msg.error(err);
    return;
  }
  const revisions = new Map(accounts.map((a) => [a.id, a.revision]));
  const pending = state.pending; // `${id}\u0000${database}` -> { change, level, text }
  const rerender = (next = state) => renderOverview(main, ctx, next);
  const fresh = () => rerender({ ...state, pending: new Map() });

  const saveBar = el('div', { class: 'savebar', hidden: true });
  const count = el('span');
  const save = el('button', { type: 'button', class: 'btn btn-primary', text: 'Save the changes' });
  const discard = el('button', { type: 'button', class: 'btn', text: 'Discard', on: { click: fresh } });
  saveBar.append(count, discard, save);
  const updateBar = () => {
    saveBar.hidden = pending.size === 0;
    count.textContent = `${pending.size} pending change${pending.size === 1 ? '' : 's'}`;
  };
  save.addEventListener('click', () => busy(save, async () => {
    msg.clear();
    try {
      await api.batchGrants([...pending.values()].map((p) => p.change));
      ctx.flash('success', `${pending.size} change${pending.size === 1 ? ' was' : 's were'} saved.`);
      fresh();
    } catch (err) {
      if (err.code === 'revision_mismatch') {
        ctx.flash('warning', `${err.message} The pending changes were discarded.`);
        fresh();
        return;
      }
      msg.error(err);
    }
  }));

  const cellButton = (account, database, cell, isDefaultRow) => {
    const info = describeCell(cell, isDefaultRow);
    const button = el('button', { type: 'button', class: `level level-${info.level} ${info.kind}` });
    const show = (level, kind, text) => {
      button.className = `level level-${level} ${kind}`;
      clear(button).append(kind === 'nogrant' ? '—' : LEVEL_SHORT[level]);
      button.title = `${LEVEL_LABELS[level]} (${text})`;
      button.setAttribute('aria-label', `${account.name} on ${database === '*' ? 'all solutions (default)' : database}: ${LEVEL_LABELS[level]}, ${text}`);
    };
    const key = `${account.id}\u0000${database}`;
    const held = pending.get(key);
    if (held) show(held.level, 'pending', held.text);
    else show(info.level, info.kind, info.text);
    button.addEventListener('click', async () => {
      const choice = await chooseLevel(account.name, database, info, isDefaultRow);
      if (choice === null) return;
      const change = { principal: { type: 'account', id: account.id }, database, revision: revisions.get(account.id) };
      let level = choice;
      let text = 'pending change';
      if (choice === 'inherit') {
        change.grant = null;
        level = isDefaultRow ? 'none' : (matrix.defaults[account.id] || {}).level || 'none';
        text = 'pending: remove the grant';
      } else {
        change.grant = grantFromCell(database, cell, choice);
      }
      show(level, 'pending', text);
      pending.set(key, { change, level, text });
      updateBar();
      button.focus();
    });
    return button;
  };

  const cols = matrix.accounts;
  const head = el('tr', {}, el('th', { attrs: { scope: 'col' }, text: 'Solution' }),
    cols.map((a) => el('th', { attrs: { scope: 'col' }, class: a.active ? 'col-account' : 'col-account inactive' },
      el('a', { href: `#/accounts/${encodeURIComponent(a.id)}`, text: a.name }),
      a.active ? null : el('span', { class: 'tag', text: 'disabled' }))));
  const defaultRow = el('tr', { class: 'default-row' },
    el('th', { attrs: { scope: 'row' } }, el('span', { text: 'All solutions (default)' }), el('span', { class: 'hint block', text: 'also solutions created later' })),
    cols.map((a) => el('td', {}, cellButton(a, '*', matrix.defaults[a.id], true))));
  const rows = matrix.data.map((row) => el('tr', {},
    el('th', { attrs: { scope: 'row' } },
      el('span', { text: row.solution_name || row.database }),
      row.solution_name && row.solution_name !== row.database ? el('span', { class: 'hint block', text: row.database }) : null),
    cols.map((a) => el('td', {}, cellButton(a, row.database, row.cells[a.id], false)))));

  const search = el('input', { type: 'search', value: state.q, placeholder: 'Find a solution', attrs: { 'aria-label': 'Find a solution' } });
  const searchForm = el('form', { class: 'inline' }, search, el('button', { type: 'submit', class: 'btn', text: 'Find' }));
  searchForm.addEventListener('submit', (event) => { event.preventDefault(); rerender({ ...state, page: 1, q: search.value.trim() }); });
  const pg = matrix.pagination;
  const prev = el('button', { type: 'button', class: 'btn btn-small', text: 'Previous', disabled: pg.page <= 1, on: { click: () => rerender({ ...state, page: pg.page - 1 }) } });
  const next = el('button', { type: 'button', class: 'btn btn-small', text: 'Next', disabled: pg.page >= pg.total_pages, on: { click: () => rerender({ ...state, page: pg.page + 1 }) } });

  const legend = el('ul', { class: 'legend', attrs: { 'aria-label': 'Legend' } },
    ['full', 'read_write', 'read_only'].map((l) => el('li', {}, el('span', { class: `level level-${l} explicit`, text: LEVEL_SHORT[l] }), ' ', LEVEL_LABELS[l])),
    el('li', {}, el('span', { class: 'level level-none nogrant', text: '—' }), ' No grant'),
    el('li', {}, el('span', { class: 'level level-read_only inherited', text: LEVEL_SHORT.read_only }), ' From the default (italic, dashed)'),
    el('li', {}, el('span', { class: 'level level-read_only pending', text: LEVEL_SHORT.read_only }), ' Pending change'));

  const tooMany = accounts.length > cols.length
    ? el('p', { class: 'hint', text: `The overview shows the first ${cols.length} of ${accounts.length} accounts.` }) : null;
  page(main, 'Administration', flash, sub, msg.node,
    el('div', { class: 'card' },
      el('div', { class: 'actions spread' }, searchForm, legend),
      el('p', { class: 'hint', text: 'Solutions are rows and server accounts are columns. Select a cell to change its level; save to apply every pending change at once, on every page.' }),
      el('p', { class: 'hint', text: 'Server roles are not access to a solution: a server administrator shows "—" where it has no grant, and needs one to open that solution.' }),
      tooMany,
      cols.length === 0 ? el('p', { text: 'No server account yet.' }) : el('div', { class: 'table-wrap matrix-wrap' },
        el('table', { class: 'table matrix' },
          el('caption', { class: 'sr-only', text: 'Access of each server account to each solution' }),
          el('thead', {}, head), el('tbody', {}, defaultRow, rows))),
      matrix.data.length === 0 ? el('p', { class: 'hint', text: state.q ? 'No solution matches.' : 'No solution is registered on this server yet.' }) : null,
      el('div', { class: 'actions spread' },
        el('span', { class: 'hint', text: `Page ${pg.page} of ${Math.max(pg.total_pages, 1)}, ${pg.total_count} solution${pg.total_count === 1 ? '' : 's'}` }),
        el('div', { class: 'inline' }, prev, next))),
    saveBar);
  updateBar();
}
