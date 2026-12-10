/* Ervin Dev Tools page shell: project picker, menu, pages, the log drawer and the small helpers every page uses.
   Pages register themselves with DP.page({...}) in pages/*.js; start.js opens the app once all are loaded. */
'use strict';

const DP = (() => {
  const state = { workspaces: [], project: null, page: null, ctx: null, system: null, pages: {}, timer: null };

  // Elements ------------------------------------------------------------------------------------------------------

  function h(tag, attrs, ...children) {
    const el = document.createElement(tag);
    if (attrs) {
      for (const [key, value] of Object.entries(attrs)) {
        if (value === undefined || value === null || value === false) continue;
        if (key === 'class') el.className = value;
        else if (key === 'style' && typeof value === 'object') Object.assign(el.style, value);
        else if (key.startsWith('on') && typeof value === 'function') el.addEventListener(key.slice(2), value);
        else if (key === 'dataset') Object.assign(el.dataset, value);
        else if (key === 'value') el.value = value;
        else if (key === 'checked') el.checked = !!value;
        else el.setAttribute(key, value === true ? '' : value);
      }
    }
    append(el, children);
    return el;
  }

  function append(el, children) {
    for (const child of children.flat(Infinity)) {
      if (child === null || child === undefined || child === false) continue;
      el.appendChild(child instanceof Node ? child : document.createTextNode(String(child)));
    }
    return el;
  }

  function clear(el, ...children) {
    while (el.firstChild) el.removeChild(el.firstChild);
    return append(el, children);
  }

  const ICONS = {
    overview: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
    containers: '<path d="M21 8 12 3 3 8v8l9 5 9-5z"/><path d="M3 8l9 5 9-5M12 13v8"/>',
    database: '<ellipse cx="12" cy="5" rx="8" ry="3"/><path d="M4 5v14c0 1.7 3.6 3 8 3s8-1.3 8-3V5"/><path d="M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3"/>',
    mobile: '<rect x="6" y="2" width="12" height="20" rx="2.5"/><path d="M11 18h2"/>',
    tasks: '<path d="m5 4 14 8-14 8z"/>',
    git: '<circle cx="6" cy="5" r="2"/><circle cx="6" cy="19" r="2"/><circle cx="18" cy="8" r="2"/><path d="M6 7v10M18 10c0 4-6 3-11.5 7.5"/>',
    ports: '<path d="M9 2v6M15 2v6M6 8h12v4a6 6 0 0 1-12 0zM12 18v4"/>',
    setup: '<circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.7 1.7 0 0 0 .3 1.8l.1.1a2 2 0 1 1-2.8 2.8l-.1-.1a1.7 1.7 0 0 0-1.8-.3 1.7 1.7 0 0 0-1 1.5V21a2 2 0 1 1-4 0v-.1a1.7 1.7 0 0 0-1.1-1.5 1.7 1.7 0 0 0-1.8.3l-.1.1a2 2 0 1 1-2.8-2.8l.1-.1a1.7 1.7 0 0 0 .3-1.8 1.7 1.7 0 0 0-1.5-1H3a2 2 0 1 1 0-4h.1a1.7 1.7 0 0 0 1.5-1.1 1.7 1.7 0 0 0-.3-1.8l-.1-.1a2 2 0 1 1 2.8-2.8l.1.1a1.7 1.7 0 0 0 1.8.3H9a1.7 1.7 0 0 0 1-1.5V3a2 2 0 1 1 4 0v.1a1.7 1.7 0 0 0 1 1.5 1.7 1.7 0 0 0 1.8-.3l.1-.1a2 2 0 1 1 2.8 2.8l-.1.1a1.7 1.7 0 0 0-.3 1.8V9a1.7 1.7 0 0 0 1.5 1H21a2 2 0 1 1 0 4h-.1a1.7 1.7 0 0 0-1.5 1z"/>',
    plugin: '<path d="M20 14h-1a2 2 0 1 0 0 4h1v3h-5v-1a2 2 0 1 0-4 0v1H4v-6h1a2 2 0 1 0 0-4H4V5h7V4a2 2 0 1 1 4 0v1h5z"/>',
    folder: '<path d="M3 6a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z"/>',
    plus: '<path d="M12 5v14M5 12h14"/>',
    refresh: '<path d="M21 12a9 9 0 1 1-3-6.7L21 8"/><path d="M21 3v5h-5"/>',
    play: '<path d="m7 4 13 8-13 8z"/>',
    check: '<path d="m5 12.5 4.5 4.5L19 7.5"/>',
    stop: '<rect x="6" y="6" width="12" height="12" rx="1.5"/>',
    restart: '<path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/>',
    external: '<path d="M14 4h6v6M20 4l-9 9M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/>',
    terminal: '<rect x="3" y="4" width="18" height="16" rx="2"/><path d="m7 9 3 3-3 3M13 15h4"/>',
    logs: '<path d="M5 6h14M5 10h14M5 14h9M5 18h6"/>',
    trash: '<path d="M4 7h16M10 11v6M14 11v6M6 7l1 13h10l1-13M9 7V4h6v3"/>',
    chevron: '<path d="m6 9 6 6 6-6"/>',
    docker: '<rect x="3" y="10" width="4" height="4"/><rect x="8" y="10" width="4" height="4"/><rect x="13" y="10" width="4" height="4"/><rect x="8" y="5" width="4" height="4"/><path d="M2 15c1 4 5 5 9 5 6 0 9-3 10-7-1-1-2-1-3 0"/>',
    wizard: '<path d="m4 20 11-11M14 4l1 2 2 1-2 1-1 2-1-2-2-1 2-1zM19 10l.6 1.4L21 12l-1.4.6L19 14l-.6-1.4L17 12l1.4-.6z"/>',
    logo: '<rect x="3" y="4" width="18" height="13" rx="2"/><path d="M8 21h8M12 17v4M7 9l2.5 2L7 13M12 13h4"/>',
    camera: '<path d="M4 8h3l2-3h6l2 3h3v11H4z"/><circle cx="12" cy="13" r="3.5"/>',
    screen: '<rect x="2" y="4" width="14" height="10" rx="1.5"/><rect x="17" y="7" width="5" height="11" rx="1"/><path d="M6 18h6"/>',
  };

  function icon(name, size = 16) {
    const span = document.createElement('span');
    span.style.display = 'inline-flex';
    span.innerHTML = `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">${ICONS[name] || ICONS.plugin}</svg>`;
    return span.firstChild;
  }

  function lamp(color, title, pulse) {
    return h('span', { class: `lamp ${color || ''}${pulse ? ' pulse' : ''}`, title });
  }

  function button(label, onclick, opts = {}) {
    const el = h('button', { class: `btn ${opts.kind || ''} ${opts.small ? 'small' : ''}`.trim(), title: opts.title, disabled: opts.disabled, type: 'button' },
      opts.icon ? icon(opts.icon, opts.small ? 14 : 15) : null, label ? h('span', null, label) : null);
    if (onclick) el.addEventListener('click', (event) => busy(el, () => onclick(event, el)));
    return el;
  }

  /** Runs `work` with the button showing it is busy; an error becomes a red message. */
  async function busy(el, work) {
    if (el.classList.contains('busy')) return;
    el.classList.add('busy');
    try { return await work(); }
    catch (error) { toast(error.message || String(error), 'error'); }
    finally { el.classList.remove('busy'); }
  }

  // API -------------------------------------------------------------------------------------------------------

  async function request(method, path, data) {
    let url = path;
    const init = { method, credentials: 'same-origin', headers: {} };
    if (method === 'GET' && data) {
      const query = new URLSearchParams();
      for (const [key, value] of Object.entries(data)) if (value !== undefined && value !== null) query.set(key, value);
      url += (url.includes('?') ? '&' : '?') + query.toString();
    } else if (method === 'POST') {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(data || {});
    }
    let response;
    try { response = await fetch(url, init); }
    catch (_) { throw new Error('The app server is not answering. Open it again from its launcher.'); }
    const body = await response.json().catch(() => ({}));
    if (!response.ok) throw new Error(body.error || `${response.status} ${response.statusText}`);
    return body;
  }

  const api = {
    get: (path, params) => request('GET', path, params),
    post: (path, body) => request('POST', path, body),
  };

  /** POST an action; when it answers with a job, the log drawer shows that job. */
  async function run(path, body, opts = {}) {
    const result = await api.post(path, { project: state.project && state.project.id, ...body });
    if (result && result.job) logs.follow(result.job.key || result.job, opts.open !== false);
    if (result && result.message) toast(result.message, 'ok');
    if (state.ctx && opts.refresh !== false) setTimeout(() => refreshNow(), 400);
    return result;
  }

  // Messages and dialogs --------------------------------------------------------------------------------------

  function toast(text, kind = 'info', ms) {
    const el = h('div', { class: `toast ${kind}` }, text);
    document.getElementById('toasts').appendChild(el);
    setTimeout(() => el.remove(), ms || (kind === 'error' ? 9000 : 4000));
    el.addEventListener('click', () => el.remove());
  }

  function modal({ title, body, buttons = [{ label: 'Close', value: null }], wide, onOpen }) {
    return new Promise((resolve) => {
      const close = (value) => { back.remove(); document.removeEventListener('keydown', onKey); resolve(value); };
      const onKey = (event) => { if (event.key === 'Escape') close(null); };
      const foot = h('div', { class: 'm-foot' }, buttons.map((b) => {
        const el = h('button', { class: `btn ${b.kind || ''}`, type: 'button' }, b.label);
        el.addEventListener('click', async () => {
          if (b.check) { const ok = await busy(el, b.check); if (!ok) return; }
          close(typeof b.value === 'function' ? b.value() : b.value);
        });
        return el;
      }));
      const box = h('div', { class: 'modal', style: wide ? { width: 'min(980px, calc(100vw - 40px))' } : null },
        h('div', { class: 'm-head' }, title), h('div', { class: 'm-body' }, body), foot);
      const back = h('div', { class: 'modal-back', onclick: (event) => { if (event.target === back) close(null); } }, box);
      document.body.appendChild(back);
      document.addEventListener('keydown', onKey);
      const primary = foot.querySelector('.primary, .danger');
      if (onOpen) onOpen(box, close); else if (primary) primary.focus();
    });
  }

  function confirm(text, { title = 'Are you sure?', ok = 'OK', danger = false } = {}) {
    return modal({ title, body: h('p', { style: { margin: '4px 0', whiteSpace: 'pre-wrap' } }, text),
      buttons: [{ label: 'Cancel', value: false }, { label: ok, kind: danger ? 'danger' : 'primary', value: true }] });
  }

  function ask({ title, label, value = '', placeholder = '', ok = 'OK' }) {
    const input = h('input', { type: 'text', value, placeholder, style: { width: '100%' } });
    return modal({ title, body: h('div', { class: 'stack' }, label ? h('div', { class: 'muted' }, label) : null, input),
      buttons: [{ label: 'Cancel', value: null }, { label: ok, kind: 'primary', value: () => input.value }],
      onOpen: () => { input.focus(); input.select(); input.addEventListener('keydown', (e) => { if (e.key === 'Enter') input.closest('.modal').querySelector('.primary').click(); }); } });
  }

  // Tables ----------------------------------------------------------------------------------------------------

  /** A table that keeps its place and selection when refreshed. columns: [{key, title, render(row), cls, sort}]. */
  function table({ columns, rows = [], key = (row) => row.id, onSelect, onOpen, cls = '', empty = 'Nothing here.', sortable = false }) {
    const wrap = h('div', { class: 'table-wrap' });
    let current = rows, selected = null, sortKey = null, sortDir = 1;
    const head = h('thead');
    const body = h('tbody');
    const tableEl = h('table', { class: `grid ${cls}` }, head, body);
    wrap.appendChild(tableEl);
    const emptyEl = h('div', { class: 'empty' }, empty);

    function drawHead() {
      clear(head, h('tr', null, columns.map((col) => {
        const th = h('th', { class: sortable && col.sort !== false ? 'sortable' : null, style: col.width ? { width: col.width } : null },
          col.title, sortKey === col.key ? (sortDir > 0 ? ' ▲' : ' ▼') : '');
        if (sortable && col.sort !== false) th.addEventListener('click', () => { sortDir = sortKey === col.key ? -sortDir : 1; sortKey = col.key; drawHead(); draw(); });
        return th;
      })));
    }

    function draw() {
      let list = current;
      if (sortKey) {
        list = [...current].sort((a, b) => {
          const x = a[sortKey], y = b[sortKey];
          if (typeof x === 'number' && typeof y === 'number') return (x - y) * sortDir;
          return String(x ?? '').localeCompare(String(y ?? ''), undefined, { numeric: true }) * sortDir;
        });
      }
      clear(body, list.map((row) => {
        const id = key(row);
        const tr = h('tr', { class: [onSelect || onOpen ? 'clickable' : '', id === selected ? 'selected' : ''].join(' ') },
          columns.map((col) => {
            const value = col.render ? col.render(row) : row[col.key];
            const cell = h('td', { class: typeof col.cls === 'function' ? col.cls(row) : col.cls, title: col.tip ? col.tip(row) : null });
            append(cell, [value]);
            return cell;
          }));
        if (onSelect) tr.addEventListener('click', (event) => {
          if (event.target.closest('button, a, input, select')) return;
          selected = id; draw(); onSelect(row);
        });
        if (onOpen) tr.addEventListener('dblclick', () => onOpen(row));
        return tr;
      }));
      if (!list.length) { if (!emptyEl.parentNode) wrap.appendChild(emptyEl); } else emptyEl.remove();
    }

    drawHead();
    draw();
    return {
      el: wrap,
      update(newRows, newColumns) { current = newRows || []; if (newColumns) { columns = newColumns; drawHead(); } draw(); },
      select(id) { selected = id; draw(); },
      get selected() { return selected; },
      setEmpty(text) { emptyEl.textContent = text; },
    };
  }

  function card(title, ...children) {
    const head = h('div', { class: 'head' }, typeof title === 'string' ? h('h2', null, title) : title);
    const body = h('div', { class: 'body' });
    append(body, children);
    const el = h('div', { class: 'card' }, head, body);
    el.head = head; el.body = body;
    return el;
  }

  // Formatting ------------------------------------------------------------------------------------------------

  const fmt = {
    mb(value) { return value >= 1024 ? `${(value / 1024).toFixed(1)} GB` : `${Math.round(value)} MB`; },
    bytes(value) {
      if (value === null || value === undefined) return '';
      const units = ['B', 'KB', 'MB', 'GB', 'TB'];
      let i = 0; let n = Number(value);
      while (n >= 1024 && i < units.length - 1) { n /= 1024; i++; }
      return `${n >= 10 || i === 0 ? Math.round(n) : n.toFixed(1)} ${units[i]}`;
    },
    ago(seconds) {
      if (!seconds) return '';
      const diff = Date.now() / 1000 - seconds;
      if (diff < 60) return 'just now';
      if (diff < 3600) return `${Math.round(diff / 60)} min ago`;
      if (diff < 86400) return `${Math.round(diff / 3600)} h ago`;
      return `${Math.round(diff / 86400)} d ago`;
    },
    count(value) { return value === null || value === undefined || value < 0 ? '?' : Number(value).toLocaleString(); },
  };

  // Pages -----------------------------------------------------------------------------------------------------

  const ORDER = ['overview', 'wizard', 'containers', 'database', 'mobile', 'tasks', 'git', 'ports'];
  const TITLES = { overview: 'Overview', wizard: 'Project setup', containers: 'Containers', database: 'Database', mobile: 'Phone & emulator', tasks: 'Scripts', git: 'Git', ports: 'Ports', docker: 'Docker', setup: 'Setup' };
  // Pages for the whole computer, not one project: always in the menu under "This computer".
  const GLOBAL = ['docker', 'setup'];

  function page(def) { state.pages[def.key] = def; }

  function drawNav() {
    const nav = document.getElementById('nav');
    const keys = state.project ? state.project.pages : [];
    const link = (key) => {
      const def = state.pages[key];
      const plugin = key.startsWith('plugin:');
      if (!def && !plugin) return null;
      const title = def ? def.title : key.slice(7);
      return h('a', { class: state.page === key ? 'on' : '', onclick: () => go(key) },
        icon(def && def.icon ? def.icon : (plugin ? 'plugin' : key)), h('span', null, title));
    };
    clear(nav,
      keys.length ? h('div', { class: 'group' }, 'This project') : null,
      keys.map(link),
      h('div', { class: 'group' }, 'This computer'),
      GLOBAL.map(link));
  }

  function go(key, { keepHash } = {}) {
    if (!state.pages[key]) key = 'overview';
    if (state.ctx && state.pages[state.page] && state.pages[state.page].leave) {
      try { state.pages[state.page].leave(state.ctx); } catch (_) { /* leaving must not fail */ }
    }
    clearTimeout(state.timer);
    state.page = key;
    const main = document.getElementById('main');
    const root = h('div', { class: 'page' });
    clear(main, root);
    const ctx = { project: state.project, el: root, page: key, alive: true, data: {} };
    if (state.ctx) state.ctx.alive = false;
    state.ctx = ctx;
    drawNav();
    if (!keepHash && state.project) history.replaceState(null, '', `#${state.project.id}/${key}`);
    const def = state.pages[key];
    try { def.render(ctx); } catch (error) { append(root, [h('div', { class: 'note error' }, String(error))]); console.error(error); }
    schedule(ctx, 0);
  }

  function schedule(ctx, delay) {
    const def = state.pages[ctx.page];
    if (!def.refresh) return;
    clearTimeout(state.timer);
    state.timer = setTimeout(async () => {
      if (!ctx.alive) return;
      if (!document.hidden) {
        ctx.refreshing = true;
        try { await def.refresh(ctx); ctx.error = null; }
        catch (error) { if (ctx.error !== error.message) { ctx.error = error.message; toast(error.message, 'error'); } }
        finally { ctx.refreshing = false; }
      }
      if (ctx.alive && def.interval) schedule(ctx, def.interval);
    }, delay);
  }

  function refreshNow() {
    if (state.ctx && !state.ctx.refreshing) schedule(state.ctx, 0);
  }

  // Projects --------------------------------------------------------------------------------------------------

  async function loadWorkspaces() {
    const data = await api.get('/api/workspaces');
    state.workspaces = data.workspaces;
    return data;
  }

  async function openProject(id, pageKey, { rescan } = {}) {
    if (!id) { state.project = null; drawTop(); drawNav(); drawWelcome(); return; }
    state.project = await api.get('/api/project', { project: id, rescan: rescan ? 1 : undefined });
    drawTop();
    logs.reset();
    const wanted = pageKey && (state.project.pages.includes(pageKey) || GLOBAL.includes(pageKey)) ? pageKey : 'overview';
    go(wanted);
  }

  async function addFolder() {
    const picked = await api.post('/api/workspaces/pick', { start: state.project ? state.project.path : null });
    let path = picked.path;
    if (!picked.dialog) path = await folderBrowser(picked.home);
    if (!path) return;
    const added = await api.post('/api/workspaces/add', { path });
    await loadWorkspaces();
    await openProject(added.project.id);
    toast(`Added ${added.project.name}`, 'ok');
  }

  /** The app's own folder browser, for systems without a "choose folder" window. */
  function folderBrowser(start) {
    let current = start;
    const input = h('input', { type: 'text', style: { flex: 1 } });
    const list = h('div', { class: 'folder-list' });
    async function show(path) {
      try {
        const data = await api.get('/api/fs/list', { path });
        current = data.path; input.value = data.path;
        clear(list,
          data.parent ? h('div', { onclick: () => show(data.parent) }, icon('folder'), '..') : null,
          data.folders.map((f) => h('div', { onclick: () => show(f.path) }, icon('folder'), f.name, f.project ? h('span', { class: 'tag accent' }, f.project) : null)));
      } catch (error) { toast(error.message, 'error'); }
    }
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter') show(input.value); });
    return modal({
      title: 'Pick a project folder',
      body: h('div', null, h('div', { class: 'row nowrap' }, input, button('Go', () => show(input.value), { small: true })), list),
      buttons: [{ label: 'Cancel', value: null }, { label: 'Use this folder', kind: 'primary', value: () => current }],
      onOpen: () => show(start),
    });
  }

  function drawWelcome() {
    const main = document.getElementById('main');
    const step = (title, text) => h('div', null, h('b', null, title), h('span', { class: 'small muted' }, text));
    clear(main, h('div', { class: 'page welcome' },
      h('span', { class: 'logo' }, icon('logo', 30)),
      h('h1', null, 'Add your first project folder'),
      h('p', { class: 'sub' }, 'Pick any folder with code: one repo or a folder holding several. The app finds its Docker Compose stacks, databases, scripts, git repos and mobile apps on its own.'),
      button('Add a folder…', addFolder, { kind: 'primary', icon: 'plus' }),
      h('div', { class: 'steps' },
        step('1. Add a folder', 'Nothing is written into it unless you ask.'),
        step('2. See what it holds', 'Overview lists stacks, databases, apps and repos.'),
        step('3. Start and connect', 'Start the stack, open the database, connect a phone.'))));
  }

  // Header ----------------------------------------------------------------------------------------------------

  function drawTop() {
    const top = document.getElementById('top');
    const select = h('select', { title: state.project ? `Project folder: ${state.project.path}` : 'Project folder', onchange: (e) => openProject(e.target.value) },
      state.workspaces.map((w) => h('option', { value: w.id, selected: state.project && w.id === state.project.id }, w.name + (w.exists ? '' : ' (missing)'))));
    if (!state.workspaces.length) select.appendChild(h('option', null, 'No folders yet'));
    clear(top,
      h('div', { class: 'brand' }, h('span', { class: 'logo' }, icon('logo', 17)), h('span', { class: 'name' }, 'Ervin Dev Tools')),
      h('div', { class: 'project-pick' }, select,
        button(null, addFolder, { icon: 'plus', kind: 'ghost icon', title: 'Add a project folder' }),
        state.project ? button(null, async () => { await openProject(state.project.id, state.page, { rescan: true }); toast('Folder scanned again', 'ok'); },
          { icon: 'refresh', kind: 'ghost icon', title: 'Scan the folder again (after adding a compose file, an app, a repo…)' }) : null),
      h('div', { class: 'spacer' }),
      h('div', { class: 'indicators', id: 'indicators' }));
    drawIndicators();
  }

  function drawIndicators() {
    const el = document.getElementById('indicators');
    const s = state.system;
    if (!el || !s) return;
    const items = [];
    if (s.memory) {
      const free = s.memory.available, total = s.memory.total;
      const used = 1 - free / total;
      items.push(h('div', { class: 'ind', title: `Memory: ${fmt.mb(free)} free of ${fmt.mb(total)}` + (s.memory.swap_used ? `, ${fmt.mb(s.memory.swap_used)} in swap` : '') },
        h('span', { class: 'label' }, 'Memory'),
        h('div', { class: `meter ${free < 1500 ? 'bad' : free < 3000 ? 'warn' : ''}` }, h('i', { style: { width: `${Math.round(used * 100)}%` } })),
        `${fmt.mb(free)} free`));
    }
    items.push(h('div', { class: 'ind', title: s.engine.detail }, lamp(s.engine.ok ? 'green' : 'amber'), h('span', { class: 'label' }, s.engine.name || 'Containers')));
    if (s.light_mode) items.push(h('span', { class: 'tag', title: 'Memory saver: dev servers, Metro, Gradle and emulators get a memory cap and a lower priority (Setup)' }, 'Memory saver'));
    clear(el, items);
  }

  async function pollSystem() {
    try { state.system = await api.get('/api/system'); drawIndicators(); }
    catch (_) { /* shown by the page's own error */ }
    setTimeout(pollSystem, document.hidden ? 15000 : 5000);
  }

  // Log drawer ------------------------------------------------------------------------------------------------

  const logs = (() => {
    let jobs = [], followed = null, offset = 0, open = false, timer = null, listTimer = null, stick = true, ticking = false, generation = 0;
    let parts = null;

    /** The drawer's three parts are made once, so the log keeps its scroll position while the bar above it updates. */
    function build() {
      const box = document.getElementById('log');
      const pre = h('pre');
      pre.addEventListener('scroll', () => { stick = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 30; });
      const resize = h('div', { class: 'resize' });
      resize.addEventListener('mousedown', (event) => {
        const startY = event.clientY, startH = pre.getBoundingClientRect().height;
        const move = (e) => document.documentElement.style.setProperty('--log-height', `${Math.max(90, Math.min(window.innerHeight - 200, startH + startY - e.clientY))}px`);
        const up = () => { document.removeEventListener('mousemove', move); document.removeEventListener('mouseup', up); };
        document.addEventListener('mousemove', move); document.addEventListener('mouseup', up);
      });
      const bar = h('div', { class: 'bar' });
      clear(box, resize, bar, pre);
      parts = { box, pre, bar };
    }

    function draw() {
      if (!parts) build();
      const job = jobs.find((j) => j.key === followed);
      clear(parts.bar,
        h('span', { class: 'title', onclick: toggle, title: open ? 'Hide the log' : 'Show the log' }, icon('logs', 15), 'Log',
          h('span', { style: { transform: open ? 'none' : 'rotate(180deg)', display: 'inline-flex' } }, icon('chevron', 14))),
        jobs.length ? jobs.slice(0, 12).map((j) => h('span', { class: `chip ${j.key === followed ? 'on' : ''}`, title: j.title + (j.running ? ' (running)' : ' (finished)'), onclick: () => follow(j.key, true) },
          lamp(j.running ? 'green' : (j.exit ? 'red' : ''), null, false), j.title)) : h('span', { class: 'faint small' }, 'Output of what you start shows here.'),
        h('div', { style: { flex: 1 } }),
        job && job.url ? button('Open', () => api.post('/api/open', { kind: 'url', target: job.url }), { small: true, icon: 'external', title: job.url }) : null,
        job && job.running ? button('Stop', () => run('/api/jobs/stop', { key: job.key }), { small: true, icon: 'stop', kind: 'danger' }) : null,
        job && !job.running ? button(null, async () => { await run('/api/jobs/forget', { key: job.key }); followed = null; parts.pre.textContent = ''; listJobs(); },
          { small: true, icon: 'trash', kind: 'ghost', title: 'Remove this finished job from the list' }) : null);
      parts.box.classList.toggle('closed', !open);
    }

    function toggle() { open = !open; draw(); if (open) tick(); }

    async function listJobs() {
      clearTimeout(listTimer);
      if (state.project) {
        try { jobs = (await api.get('/api/jobs', { project: state.project.id })).jobs; } catch (_) { jobs = []; }
        if (!followed && jobs.length && jobs[0].running) followed = jobs[0].key;
        draw();
      }
      clearTimeout(listTimer);
      listTimer = setTimeout(listJobs, document.hidden ? 15000 : 3000);
    }

    async function tick() {
      clearTimeout(timer);
      if (!open || !followed || !state.project || ticking) return;
      ticking = true;
      const mine = generation;
      let delay = 4000;
      try {
        const data = await api.get('/api/jobs/log', { project: state.project.id, key: followed, offset });
        if (mine !== generation) return;  // another job was picked meanwhile: this answer is for the old one
        if (data.reset) parts.pre.textContent = '';
        if (data.text) {
          parts.pre.appendChild(document.createTextNode(data.text));
          // Keep the drawer light: only the last ~400 KB of text stay on the page.
          if (parts.pre.textContent.length > 400000) parts.pre.textContent = parts.pre.textContent.slice(-300000);
          if (stick) parts.pre.scrollTop = parts.pre.scrollHeight;
        }
        offset = data.offset;
        delay = data.running ? 900 : 4000;
      } catch (_) { /* tried again below */ }
      finally {
        ticking = false;
        if (mine === generation) { clearTimeout(timer); timer = setTimeout(tick, delay); } else tick();
      }
    }

    function follow(key, show) {
      if (followed !== key) {
        followed = key; offset = 0; stick = true; generation += 1;
        if (parts) parts.pre.textContent = '';
      }
      if (show) open = true;
      draw();
      listJobs().then(tick);
    }

    function reset() {
      jobs = []; followed = null; offset = 0; generation += 1;
      if (parts) parts.pre.textContent = '';
      draw(); listJobs();
    }
    return { follow, reset, draw, listJobs, get jobs() { return jobs; } };
  })();

  // Start -----------------------------------------------------------------------------------------------------

  async function start() {
    logs.draw();
    pollSystem();
    let data;
    try { data = await loadWorkspaces(); }
    catch (error) {
      clear(document.getElementById('main'), h('div', { class: 'note error', style: { margin: '30px' } }, error.message));
      return;
    }
    const [hashProject, hashPage] = location.hash.slice(1).split('/');
    const id = state.workspaces.some((w) => w.id === hashProject) ? hashProject : (data.last || (state.workspaces[0] && state.workspaces[0].id));
    drawTop();
    await openProject(id, hashPage);
    document.addEventListener('visibilitychange', () => { if (!document.hidden) refreshNow(); });
  }

  return { h, append, clear, icon, lamp, button, busy, api, run, toast, modal, confirm, ask, table, card, fmt, page, go,
    refreshNow, openProject, loadWorkspaces, addFolder, logs, start, state, TITLES, ORDER, GLOBAL };
})();
