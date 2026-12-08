// API client of the console. The session token lives in sessionStorage
// only: it ends with the browser tab, and no other storage keeps it.

const TOKEN_KEY = 'file4base.console.token';
const BASE = '/api/v1/server';

export function token() {
  return sessionStorage.getItem(TOKEN_KEY);
}

export function setToken(value) {
  if (value) sessionStorage.setItem(TOKEN_KEY, value);
  else sessionStorage.removeItem(TOKEN_KEY);
}

// ApiError is a failed request. status is the HTTP status, code the
// problem's code (already_set_up, last_administrator, ...), and message a
// sentence for the person.
export class ApiError extends Error {
  constructor(status, problem) {
    super(describeProblem(status, problem));
    this.status = status;
    this.code = problem && problem.code ? problem.code : '';
    this.problem = problem || {};
  }
}

// Messages for the codes the console expects; other problems show their
// detail as the server wrote it.
const MESSAGES = {
  last_administrator: 'This change would leave the server with no active administrator. Give another active account the administer_server role first.',
  revision_mismatch: 'Someone changed this account since the page was loaded. The page was reloaded; check it and try again.',
  name_taken: 'A server account already has this name (names ignore case).',
  already_set_up: 'This server already has an administrator. Sign in instead.',
  invalid_setup_code: 'This setup code is not the right one.',
  no_server_role: 'This account has no server role, so it cannot use the console.',
  password_change_required: 'The password of this account must be changed before signing in.',
  reserved: 'This setting is not available yet.',
};

function describeProblem(status, problem) {
  if (status === 0) return 'The server could not be reached. Check the connection and try again.';
  if (status === 429) return 'Too many attempts. Wait a few minutes, then try again.';
  const p = problem || {};
  let text = MESSAGES[p.code] || p.detail || p.title || `The request failed (HTTP ${status}).`;
  if (Array.isArray(p.invalid_params) && p.invalid_params.length > 0) {
    text += ' ' + p.invalid_params.map((ip) => `${ip.name}: ${ip.reason}`).join('; ');
  }
  return text;
}

let onUnauthorized = () => {};

// whenSignedOut sets what happens when the server ends the session (401).
export function whenSignedOut(fn) {
  onUnauthorized = fn;
}

// request sends one call to /api/v1/server. options: method, body (sent as
// JSON), revision (sent as If-Match), auth (false for public routes).
export async function request(path, options = {}) {
  const headers = { Accept: 'application/json' };
  const auth = options.auth !== false;
  if (auth && token()) headers.Authorization = `Bearer ${token()}`;
  if (options.body !== undefined) headers['Content-Type'] = 'application/json';
  if (options.revision !== undefined && options.revision !== null) headers['If-Match'] = `"${options.revision}"`;
  let response;
  try {
    response = await fetch(BASE + path, {
      method: options.method || 'GET',
      headers,
      body: options.body !== undefined ? JSON.stringify(options.body) : undefined,
      credentials: 'omit',
      cache: 'no-store',
      referrerPolicy: 'no-referrer',
    });
  } catch {
    throw new ApiError(0, null);
  }
  let data = null;
  if (response.status !== 204) {
    const text = await response.text();
    if (text) {
      try { data = JSON.parse(text); } catch { data = null; }
    }
  }
  if (!response.ok) {
    if (response.status === 401 && auth) {
      setToken(null);
      onUnauthorized();
    }
    throw new ApiError(response.status, data);
  }
  return data;
}

// --- calls -------------------------------------------------------------------

export const api = {
  setupStatus: () => request('/setup', { auth: false }),
  setup: (setupCode, name, password) => request('/setup', { method: 'POST', auth: false, body: { setup_code: setupCode, name, password } }),
  login: (name, password) => request('/auth/login', { method: 'POST', auth: false, body: { name, password } }),
  changePassword: (name, password, newPassword) => request('/auth/change-password', { method: 'POST', auth: false, body: { name, password, new_password: newPassword } }),
  logout: () => request('/auth/logout', { method: 'POST' }),
  session: () => request('/auth/session'),

  accessModel: () => request('/access-model'),
  accounts: async () => {
    // Every page: the console lists all accounts.
    const all = [];
    for (let page = 1; ; page += 1) {
      const res = await request(`/accounts?page=${page}&page_size=100&sort=name`);
      all.push(...res.data);
      if (page >= res.pagination.total_pages) return all;
    }
  },
  account: (id) => request(`/accounts/${encodeURIComponent(id)}`),
  createAccount: (body) => request('/accounts', { method: 'POST', body }),
  updateAccount: (id, revision, body) => request(`/accounts/${encodeURIComponent(id)}`, { method: 'PATCH', revision, body }),
  deleteAccount: (id, revision) => request(`/accounts/${encodeURIComponent(id)}`, { method: 'DELETE', revision }),
  setPassword: (id, revision, password, mustChange) => request(`/accounts/${encodeURIComponent(id)}/password`, { method: 'PUT', revision, body: { password, must_change_password: mustChange } }),
  setRoles: (id, revision, roles) => request(`/accounts/${encodeURIComponent(id)}/roles`, { method: 'PUT', revision, body: { roles } }),
  grants: async (id) => {
    const all = [];
    for (let page = 1; ; page += 1) {
      const res = await request(`/accounts/${encodeURIComponent(id)}/grants?page=${page}&page_size=100`);
      all.push(...res.data);
      if (page >= res.pagination.total_pages) return all;
    }
  },
  replaceGrants: (id, revision, grants) => request(`/accounts/${encodeURIComponent(id)}/grants`, { method: 'PUT', revision, body: { grants } }),
  solutions: async (accountID) => {
    // The registered databases, from the overview limited to one column.
    const all = [];
    for (let page = 1; ; page += 1) {
      const res = await request(`/access/matrix?page=${page}&page_size=100&accounts=${encodeURIComponent(accountID)}`);
      all.push(...res.data.map((row) => ({ database: row.database, solution_name: row.solution_name })));
      if (page >= res.pagination.total_pages) return all;
    }
  },
  matrix: (page, q) => request(`/access/matrix?page=${page}&page_size=50${q ? `&q=${encodeURIComponent(q)}` : ''}`),
  batchGrants: (changes) => request('/grants/batch', { method: 'POST', body: { changes } }),

  telemetry: (minutes = 30) => request(`/telemetry?minutes=${minutes}`),
  settings: () => request('/settings'),
  serverSolutions: () => request('/solutions'),
  deleteSolution: (database) => request(`/solutions/${encodeURIComponent(database)}`, { method: 'DELETE' }),
  maintenance: (database) => request(`/maintenance?database=${encodeURIComponent(database)}`),
  optimizeDatabase: (database, operation) => request('/maintenance/optimize', { method: 'POST', body: { database, operation } }),

  activeSessions: () => request('/sessions'),
  revokeSession: (id) => request(`/sessions/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  schedules: () => request('/schedules'),
  createSchedule: (body) => request('/schedules', { method: 'POST', body }),
  updateSchedule: (id, body) => request(`/schedules/${encodeURIComponent(id)}`, { method: 'PUT', body }),
  runScheduleNow: (id) => request(`/schedules/${encodeURIComponent(id)}/run`, { method: 'POST' }),
  scheduleRuns: (id) => request(`/schedules/${encodeURIComponent(id)}/runs`),
  deleteSchedule: (id) => request(`/schedules/${encodeURIComponent(id)}`, { method: 'DELETE' }),

  backups: (database = '') => request(`/backups${database ? `?database=${encodeURIComponent(database)}` : ''}`),
  createBackup: (database, notes = '') => request('/backups', { method: 'POST', body: { database, notes, type: 'manual' } }),
  restoreBackup: (id) => request(`/backups/${encodeURIComponent(id)}/restore`, { method: 'POST' }),
  deleteBackup: (id) => request(`/backups/${encodeURIComponent(id)}`, { method: 'DELETE' }),
  downloadBackup: (id) => downloadBlob(`/backups/${encodeURIComponent(id)}/download?format=targz`, `${id}.tar.gz`),

  tls: () => request('/tls'),
  updateTLS: (body) => request('/tls', { method: 'PUT', body }),
  renewTLS: () => request('/tls/renew', { method: 'POST' }),
  downloadCA: () => downloadBlob('/tls/ca.crt', 'file4base-local-ca.crt'),
  downloadTLSBundle: () => downloadBlob('/tls/bundle.pem', 'file4base-tls-bundle.pem'),

  mailProfiles: () => request('/mail-profiles'),
  putMailProfile: (body) => request('/mail-profiles', { method: 'PUT', body }),
  deleteMailProfile: (solution = '') => request(`/mail-profiles${solution ? `?solution=${encodeURIComponent(solution)}` : ''}`, { method: 'DELETE' }),
  testMailProfile: (solution, to) => request('/mail-profiles/test', { method: 'POST', body: { solution, to } }),
  setServerMailAccess: (solution, allowed) => request('/mail-profiles/server-access', { method: 'PUT', body: { solution, allowed } }),

  notifications: () => request('/notifications'),
  updateNotifications: (body) => request('/notifications', { method: 'PUT', body }),
  testNotification: () => request('/notifications/test', { method: 'POST' }),

  auditLogs: () => request('/audit-logs'),
  clearAuditLogs: () => request('/audit-logs', { method: 'DELETE' }),
  serviceLogs: (name = 'file4base-api') => request(`/containers/${encodeURIComponent(name)}/logs`),
};

function triggerBlobDownload(blob, filename) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.rel = 'noopener';
  document.body.append(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export function saveClientFile(filename, mimeType, text) {
  triggerBlobDownload(new Blob([text], { type: mimeType }), filename);
}

export async function downloadBlob(path, fallbackFilename) {
  const headers = {};
  if (token()) headers.Authorization = `Bearer ${token()}`;
  let response;
  try {
    response = await fetch(BASE + path, {
      method: 'GET',
      headers,
      credentials: 'omit',
      cache: 'no-store',
      referrerPolicy: 'no-referrer',
    });
  } catch {
    throw new ApiError(0, null);
  }
  if (!response.ok) {
    let data = null;
    try { data = JSON.parse(await response.text()); } catch { data = null; }
    if (response.status === 401) {
      setToken(null);
      onUnauthorized();
    }
    throw new ApiError(response.status, data);
  }
  const disp = response.headers.get('Content-Disposition') || '';
  const match = disp.match(/filename="?([^";]+)"?/i);
  const filename = match ? match[1] : fallbackFilename;
  const blob = await response.blob();
  triggerBlobDownload(blob, filename);
}
