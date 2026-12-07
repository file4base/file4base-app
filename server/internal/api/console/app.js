// Entry point of the console: hash routing, the session, and the header.
// Routes: #/setup, #/sign-in, #/accounts, #/accounts/<id>, #/overview.

import { api, token, setToken, whenSignedOut } from './api.js';
import { el, clear, notice } from './dom.js';
import { renderSetup, renderSignIn, renderAccounts, renderAccount, renderOverview } from './pages.js';

const main = document.getElementById('main');
const nav = document.getElementById('nav');
const who = document.getElementById('who');
const whoName = document.getElementById('who-name');

let flashed = null;
let model = null;

const ctx = {
  session: null,
  navigate(hash) {
    if (location.hash === hash) route();
    else location.hash = hash;
  },
  // flash keeps one message for the next page.
  flash(kind, text) { flashed = { kind, text }; },
  takeFlash() {
    const f = flashed;
    flashed = null;
    return f ? notice(f.kind, f.text) : null;
  },
  async accessModel() {
    if (!model) model = await api.accessModel();
    return model;
  },
};

const SECTIONS = [
  { hash: '#/accounts', label: 'Server accounts' },
  { hash: '#/overview', label: 'Access overview' },
];

function showChrome(session, current) {
  const signedIn = Boolean(session);
  nav.hidden = !signedIn;
  who.hidden = !signedIn;
  clear(nav);
  if (!signedIn) return;
  for (const s of SECTIONS) {
    const link = el('a', { href: s.hash, text: s.label });
    if (current.startsWith(s.hash)) link.setAttribute('aria-current', 'page');
    nav.append(link);
  }
  whoName.textContent = session.account ? session.account.name : session.username;
}

whenSignedOut(() => {
  ctx.session = null;
  ctx.flash('info', 'The session ended. Sign in again.');
  ctx.navigate('#/sign-in');
});

document.getElementById('sign-out').addEventListener('click', async () => {
  try {
    await api.logout();
  } catch {
    // The session may already be gone; forget it here anyway.
  }
  setToken(null);
  ctx.session = null;
  model = null;
  ctx.navigate('#/sign-in');
});

// signedOutRoute sends a visitor to setup or sign-in, from the server state.
async function signedOutRoute(hash) {
  let status;
  try {
    status = await api.setupStatus();
  } catch (err) {
    clear(main).append(el('h1', { text: 'Server console' }), notice('error', err.message));
    return;
  }
  if (!status.set_up) {
    if (hash !== '#/setup') { ctx.navigate('#/setup'); return; }
    renderSetup(main, ctx);
    return;
  }
  if (hash !== '#/sign-in') { ctx.navigate('#/sign-in'); return; }
  renderSignIn(main, ctx);
}

async function route() {
  const hash = location.hash || '#/accounts';
  if (!token()) {
    ctx.session = null;
    showChrome(null, hash);
    await signedOutRoute(hash);
    return;
  }
  if (!ctx.session) {
    try {
      ctx.session = await api.session();
    } catch (err) {
      if (err.status === 401) return; // whenSignedOut already moved on
      clear(main).append(el('h1', { text: 'Server console' }), notice('error', err.message));
      return;
    }
  }
  if (!ctx.session.administer_server) {
    // Only administer_server is enforced today, and every console route
    // needs it.
    showChrome(ctx.session, hash);
    clear(main).append(el('h1', { text: 'Server console' }),
      notice('warning', 'This account has no administer_server role, so the console has nothing it may show. Sign out and use an administrator account.'));
    return;
  }
  if (hash === '#/setup' || hash === '#/sign-in' || hash === '#/' || hash === '#') {
    ctx.navigate('#/accounts');
    return;
  }
  showChrome(ctx.session, hash);
  const account = hash.match(/^#\/accounts\/(.+)$/);
  if (account) await renderAccount(main, ctx, decodeURIComponent(account[1]));
  else if (hash === '#/overview') await renderOverview(main, ctx);
  else await renderAccounts(main, ctx);
}

window.addEventListener('hashchange', route);
route();
