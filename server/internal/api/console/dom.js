// DOM helpers of the console. Pages are built with createElement and
// textContent only: no data ever goes through HTML parsing.

// el creates an element. props: class, text, on (event listeners), attrs
// (attributes), dataset, and any element property (type, value, checked,
// disabled, htmlFor, ...). children: nodes, strings, or arrays of them;
// null and false are skipped.
export function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [key, value] of Object.entries(props || {})) {
    if (value === undefined || value === null) continue;
    if (key === 'class') node.className = value;
    else if (key === 'text') node.textContent = value;
    else if (key === 'on') for (const [ev, fn] of Object.entries(value)) node.addEventListener(ev, fn);
    else if (key === 'attrs') for (const [name, v] of Object.entries(value)) { if (v !== null && v !== undefined && v !== false) node.setAttribute(name, v === true ? '' : String(v)); }
    else if (key === 'dataset') Object.assign(node.dataset, value);
    else if (key in node) node[key] = value;
    else node.setAttribute(key, String(value));
  }
  append(node, children);
  return node;
}

function append(node, children) {
  for (const child of children) {
    if (child === null || child === undefined || child === false) continue;
    if (Array.isArray(child)) append(node, child);
    else node.append(child instanceof Node ? child : document.createTextNode(String(child)));
  }
}

// clear removes every child of a node.
export function clear(node) {
  while (node.firstChild) node.removeChild(node.firstChild);
  return node;
}

let idCounter = 0;
// uid returns an id unique in the page, for labels.
export function uid(prefix = 'f') {
  idCounter += 1;
  return `${prefix}-${idCounter}`;
}

// field is a label and its control, stacked.
export function field(label, control, hint) {
  if (!control.id) control.id = uid('field');
  return el('div', { class: 'field' },
    el('label', { htmlFor: control.id, text: label }),
    control,
    hint ? el('p', { class: 'hint', text: hint }) : null);
}

// notice is a message box; kind is info, error, warning or success.
export function notice(kind, ...content) {
  return el('div', { class: `notice notice-${kind}`, attrs: { role: kind === 'error' ? 'alert' : 'status' } }, ...content);
}

// formatDate shows an RFC 3339 time in the browser's locale.
export function formatDate(value) {
  if (!value) return '';
  const d = new Date(value);
  return Number.isNaN(d.getTime()) ? String(value) : d.toLocaleString();
}

// openDialog shows a modal dialog built by build(close), and resolves with
// what close() is given, or null when it is dismissed.
export function openDialog(title, build, wide = false) {
  return new Promise((resolve) => {
    const titleId = uid('dialog-title');
    const dialog = el('dialog', { class: wide ? 'dialog dialog-wide' : 'dialog', attrs: { 'aria-labelledby': titleId } });
    let settled = false;
    const close = (value) => {
      if (settled) return;
      settled = true;
      dialog.close();
      dialog.remove();
      resolve(value === undefined ? null : value);
    };
    dialog.addEventListener('cancel', (event) => { event.preventDefault(); close(null); });
    dialog.append(el('h2', { id: titleId, text: title }), build(close));
    document.body.append(dialog);
    dialog.showModal();
  });
}

// confirmDialog asks a yes/no question.
export function confirmDialog(title, message, confirmLabel, danger = false) {
  return openDialog(title, (close) => el('div', {},
    el('p', { text: message }),
    el('div', { class: 'actions' },
      el('button', { type: 'button', class: 'btn', text: 'Cancel', on: { click: () => close(false) } }),
      el('button', { type: 'button', class: danger ? 'btn btn-danger' : 'btn btn-primary', text: confirmLabel, on: { click: () => close(true) } }))));
}

// passwordInputs is a password asked twice. check() returns the password,
// or null after showing why it cannot be used.
export function passwordInputs(label = 'Password') {
  const first = el('input', { type: 'password', autocomplete: 'new-password', required: true, maxLength: 72 });
  const second = el('input', { type: 'password', autocomplete: 'new-password', required: true, maxLength: 72 });
  const fields = [field(label, first, 'At most 72 bytes.'), field(`Repeat the ${label.toLowerCase()}`, second)];
  const check = () => {
    second.setCustomValidity('');
    if (first.value === '') return null;
    if (first.value !== second.value) {
      second.setCustomValidity('The two passwords are not the same.');
      second.reportValidity();
      return null;
    }
    if (new TextEncoder().encode(first.value).length > 72) {
      first.setCustomValidity('The password is longer than 72 bytes.');
      first.reportValidity();
      first.setCustomValidity('');
      return null;
    }
    return first.value;
  };
  second.addEventListener('input', () => second.setCustomValidity(''));
  return { fields, check, first };
}
