/* Database page: every database of the project (Compose services, .env connections, SQLite files), its tables,
   a table's rows and structure, and a SQL box. Read only: the app never changes data. */
(() => {
  const { h, clear, button, api, toast, modal, fmt } = DP;
  const SHOW_CHARS = 140;

  function remember(ctx, values) {
    const key = `dp.db.${ctx.project.id}`;
    const saved = JSON.parse(localStorage.getItem(key) || '{}');
    if (values) localStorage.setItem(key, JSON.stringify({ ...saved, ...values }));
    return { ...saved, ...(values || {}) };
  }

  function simpleName(name) { return /^[a-z_][a-z0-9_]*$/.test(name); }

  function qualified(engine, schema, name) {
    const quote = (part) => {
      if (engine === 'mysql') return simpleName(part) ? part : '`' + part.replace(/`/g, '``') + '`';
      return simpleName(part) ? part : '"' + part.replace(/"/g, '""') + '"';
    };
    if (engine === 'sqlite' || !schema || (engine === 'postgres' && schema === 'public')) return quote(name);
    return `${quote(schema)}.${quote(name)}`;
  }

  function preview(value) {
    if (value === null || value === undefined) return null;
    const oneLine = String(value).replace(/\s*\n\s*/g, ' ⏎ ');
    return oneLine.length > SHOW_CHARS ? oneLine.slice(0, SHOW_CHARS) + '…' : oneLine;
  }

  function showValue(column, value) {
    const text = value === null ? 'NULL' : String(value);
    const cut = /… \[cut: ([\d,.]+) characters in all\]$/.exec(text);
    const copy = h('button', { class: 'btn small', type: 'button' }, 'Copy');
    copy.addEventListener('click', async () => {
      try { await navigator.clipboard.writeText(text); toast('Copied', 'ok', 1500); }
      catch (_) { toast('The browser did not allow copying; select the text instead.', 'error'); }
    });
    let shown = text;
    if (/^\s*[[{]/.test(text)) { try { shown = JSON.stringify(JSON.parse(text), null, 2); } catch (_) { /* not JSON */ } }
    modal({
      title: column, wide: true,
      body: h('div', { class: 'stack' },
        h('div', { class: 'row' }, h('span', { class: 'muted small' }, cut ? `The first ${(10000).toLocaleString()} of ${cut[1]} characters: read the rest with SQL (substring).` : `${text.length.toLocaleString()} characters`),
          h('div', { class: 'grow' }), copy),
        h('pre', { class: 'cell-view' }, shown)),
    });
  }

  /** The data grid: header click orders by that column (when onOrder is given), a cell click shows the whole value. */
  function grid(columns, rows, { order = [], descending = false, onOrder } = {}) {
    if (!columns.length) return h('div', { class: 'empty' }, rows.length ? '' : 'No columns in this answer.');
    const head = h('tr', null, columns.map((name) => {
      const on = order.length === 1 && order[0] === name;
      const th = h('th', { class: onOrder ? 'sortable' : null, title: onOrder ? `Order by ${name}` : null }, name, on ? (descending ? ' ▼' : ' ▲') : '');
      if (onOrder) th.addEventListener('click', () => onOrder(name, on ? !descending : false));
      return th;
    }));
    const body = h('tbody', null, rows.map((row) => h('tr', null, row.map((value, index) => {
      const td = value === null
        ? h('td', { class: 'null' }, 'NULL')
        : h('td', { class: /^-?\d+(\.\d+)?$/.test(value) ? 'num' : null, title: String(value).length > SHOW_CHARS ? 'Click to see all of it' : null }, preview(value));
      td.addEventListener('click', () => { if (value === null || String(value).length > 40 || /\n/.test(value)) showValue(columns[index], value); });
      return td;
    }))));
    return h('div', { class: 'table-wrap', style: { maxHeight: 'calc(100vh - 330px)', border: '1px solid var(--line)', borderRadius: '6px' } },
      h('table', { class: 'grid data compact' }, h('thead', null, head), body),
      rows.length ? null : h('div', { class: 'empty' }, 'No rows.'));
  }

  DP.page({
    key: 'database', title: 'Database', icon: 'database',

    render(ctx) {
      const s = ctx.data;
      Object.assign(s, { sources: [], source: null, databases: [], db: null, tables: [], table: null, tab: 'data',
        where: '', order: null, descending: false, offset: 0, limit: 100, sql: {}, seq: 0, filter: '' });

      s.sourceSelect = h('select', { style: { width: '100%' }, onchange: (e) => pickSource(ctx, e.target.value) });
      s.sourceInfo = h('div', { class: 'small muted', style: { margin: '6px 2px 0', wordBreak: 'break-word' } });
      s.dbSelect = h('select', { style: { width: '100%' }, onchange: (e) => pickDatabase(ctx, e.target.value) });
      s.filterInput = h('input', { type: 'search', placeholder: 'Find a table', style: { width: '100%' } });
      s.filterInput.addEventListener('input', () => { s.filter = s.filterInput.value; if (!isRedis(s)) drawTree(ctx); });
      s.filterInput.addEventListener('keydown', (e) => { if (e.key === 'Enter' && isRedis(s)) loadTables(ctx); });
      s.tree = h('div', { class: 'db-tree' });
      s.treeNote = h('div', { class: 'small faint', style: { padding: '4px 8px' } });
      s.right = h('div', { class: 'card', style: { minWidth: 0 } });

      const left = h('div', { class: 'card', style: { minWidth: 0, alignSelf: 'start' } },
        h('div', { class: 'body stack', style: { gap: '8px' } },
          h('div', null, h('div', { class: 'small muted', style: { marginBottom: '3px' } }, 'Database server'), s.sourceSelect, s.sourceInfo),
          h('div', null, h('div', { class: 'small muted', style: { marginBottom: '3px' } }, 'Database'), s.dbSelect),
          s.filterInput),
        h('div', { style: { padding: '0 6px 8px' } }, s.tree, s.treeNote));

      clear(ctx.el,
        h('div', { class: 'row', style: { marginBottom: '12px' } },
          h('div', { class: 'grow' },
            h('div', { class: 'row' }, h('h1', null, 'Database'), h('span', { class: 'tag green', title: 'Every query runs in a read-only session with a 15 s limit; writing statements are refused before they are sent.' }, 'read only')),
            h('div', { class: 'muted' }, 'Databases of this folder: Compose services, connections in .env files and SQLite files. The app never changes data.')),
          button('Reload', () => loadSources(ctx, true), { icon: 'refresh', small: true, title: 'Find the databases again and reload the tables' })),
        h('div', { class: 'split' }, left, s.right));
      drawRight(ctx);
      loadSources(ctx);
    },
  });

  function isRedis(s) { return s.source && s.source.engine === 'redis'; }

  function fresh(ctx) { ctx.data.seq += 1; const seq = ctx.data.seq; return () => ctx.alive && ctx.data.seq === seq; }

  function params(ctx, extra) {
    const s = ctx.data;
    return { project: ctx.project.id, source: s.source && s.source.id, db: s.db, ...(extra || {}) };
  }

  // Sources and databases ------------------------------------------------------------------------------------

  async function loadSources(ctx, keepTable) {
    const s = ctx.data;
    let data;
    try { data = await api.get('/api/db/sources', { project: ctx.project.id }); }
    catch (error) { showError(ctx, error.message); return; }
    if (!ctx.alive) return;
    s.sources = data.sources;
    for (const problem of data.errors || []) toast(problem, 'error');
    clear(s.sourceSelect, s.sources.map((src) => h('option', { value: src.id, disabled: !src.supported },
      `${src.engine_title} · ${src.label}${src.running === false ? ' (stopped)' : ''}${src.supported ? '' : ' (not available)'}`)));
    if (!s.sources.length) {
      s.source = null;
      clear(s.dbSelect); clear(s.tree); s.treeNote.textContent = '';
      clear(s.sourceInfo);
      clear(s.right, h('div', { class: 'body' }, h('div', { class: 'empty' },
        'No databases found in this folder. The app looks for database services in Docker Compose files, connections in .env files (DB_*, DATABASE_URL, REDIS_HOST…) and SQLite files.')));
      return;
    }
    const saved = remember(ctx);
    const usable = s.sources.filter((src) => src.supported);
    const wanted = s.sources.find((src) => src.id === (s.source && s.source.id)) || s.sources.find((src) => src.id === saved.source && src.supported) || usable[0] || s.sources[0];
    s.sourceSelect.value = wanted.id;
    await pickSource(ctx, wanted.id, { keepTable: keepTable || wanted.id === saved.source });
  }

  async function pickSource(ctx, id, { keepTable } = {}) {
    const s = ctx.data;
    s.source = s.sources.find((src) => src.id === id) || null;
    if (!s.source) return;
    if (!keepTable) { s.table = null; s.where = ''; s.order = null; s.offset = 0; }
    remember(ctx, { source: id });
    const src = s.source;
    clear(s.sourceInfo,
      DP.lamp(src.running === true ? 'green' : '', src.running === false ? 'Stopped' : null), ' ',
      src.where, src.user ? ` · user ${src.user}` : '',
      src.notes && src.notes.length ? h('div', { class: 'faint' }, 'Also in ', src.notes.join(', ')) : null);
    s.filterInput.placeholder = src.engine === 'redis' ? 'Key pattern, e.g. user:* (Enter)' : 'Find a table';
    s.filterInput.value = ''; s.filter = '';
    clear(s.dbSelect); clear(s.tree); s.treeNote.textContent = '';
    if (!src.supported) { showError(ctx, src.hint); return; }
    if (src.running === false) {
      // Needs you (amber), with the fix right here: start that one service and open it once it runs.
      clear(s.right, h('div', { class: 'body' }, h('div', { class: 'note warn' },
        h('b', null, `The ${src.service} container is not running.`), ' Start it to see its databases; its data is kept in its volume.',
        h('div', { class: 'row' },
          src.compose_dir ? button(`Start ${src.service}`, () => startContainer(ctx, src), { kind: 'primary', icon: 'play', small: true }) : null,
          button('Containers', () => DP.go('containers'), { icon: 'containers', small: true, kind: 'ghost' })))));
      return;
    }
    s.treeNote.textContent = 'Loading…';
    const ok = fresh(ctx);
    let data;
    try { data = await api.get('/api/db/databases', { project: ctx.project.id, source: src.id }); }
    catch (error) { if (ok()) { s.treeNote.textContent = ''; showError(ctx, error.message); } return; }
    if (!ok()) return;
    s.databases = data.databases;
    const saved = remember(ctx);
    const db = keepTable && saved.db && data.databases.includes(saved.db) ? saved.db : data.default;
    clear(s.dbSelect, data.databases.map((name) => h('option', { value: name }, src.engine === 'redis' ? `db ${name}` : name)));
    s.dbSelect.value = db;
    await pickDatabase(ctx, db, { keepTable });
  }

  async function pickDatabase(ctx, db, { keepTable } = {}) {
    const s = ctx.data;
    s.db = db;
    if (!keepTable) { s.table = null; s.where = ''; s.order = null; s.offset = 0; }
    remember(ctx, { db });
    await loadTables(ctx, keepTable);
  }

  async function loadTables(ctx, keepTable) {
    const s = ctx.data;
    s.treeNote.textContent = 'Loading…';
    const ok = fresh(ctx);
    let pattern;
    if (isRedis(s) && s.filter.trim()) pattern = /[*?[]/.test(s.filter) ? s.filter.trim() : `*${s.filter.trim()}*`;
    let data;
    try { data = await api.get('/api/db/tables', params(ctx, { pattern })); }
    catch (error) { if (ok()) { s.treeNote.textContent = ''; clear(s.tree); showError(ctx, error.message); } return; }
    if (!ok()) return;
    s.tables = data.tables;
    s.tablesMore = data.more;
    drawTree(ctx);
    const saved = remember(ctx);
    const keep = keepTable && saved.table && s.tables.find((t) => t.schema === saved.table.schema && t.name === saved.table.name);
    if (keep) openTable(ctx, keep, { tab: saved.tab, keepView: s.table && s.table.name === keep.name });
    else if (!s.table) drawRight(ctx);
  }

  // Tree -----------------------------------------------------------------------------------------------------

  function drawTree(ctx) {
    const s = ctx.data;
    const filter = isRedis(s) ? '' : s.filter.trim().toLowerCase();
    const shown = s.tables.filter((t) => !filter || t.name.toLowerCase().includes(filter) || `${t.schema}.${t.name}`.toLowerCase().includes(filter));
    const schemas = [...new Set(shown.map((t) => t.schema))];
    const glyph = { table: '▦', view: '◫', matview: '◧', foreign: '⇄', key: '⚿' };
    clear(s.tree, schemas.map((schema) => [
      schemas.length > 1 || (schema && schema !== 'public' && schema !== 'main' && schema !== s.db) ? h('div', { class: 'schema' }, schema || 'keys') : null,
      shown.filter((t) => t.schema === schema).map((t) => {
        const on = s.table && s.table.name === t.name && s.table.schema === t.schema;
        // A table picked in the list opens on its data, also when the SQL tab was showing.
        return h('div', { class: `item${on ? ' on' : ''}`, title: `${t.kind}${t.size ? ' · ' + fmt.bytes(t.size) : ''}`, onclick: () => openTable(ctx, t, { tab: s.tab === 'sql' ? 'data' : s.tab }) },
          h('span', { class: 'faint' }, glyph[t.kind] || '▦'), h('span', { style: { overflow: 'hidden', textOverflow: 'ellipsis' } }, t.name),
          t.rows !== null && t.rows !== undefined ? h('span', { class: 'count', title: 'Estimated rows' }, `~${fmt.count(t.rows)}`) : null);
      }),
    ]));
    const word = isRedis(s) ? 'keys' : 'tables';
    s.treeNote.textContent = !s.tables.length ? (isRedis(s) ? 'No keys match.' : 'No tables in this database.')
      : (shown.length !== s.tables.length ? `${shown.length} of ${s.tables.length} ${word}` : `${s.tables.length} ${word}`)
        + (s.tablesMore ? ' (the first 1000: narrow with a pattern)' : '');
  }

  /** Starts a stopped database container, then shows it once Compose says it runs (the log shows the start). */
  async function startContainer(ctx, src) {
    await DP.run('/api/containers/action', { action: 'up', dir: src.compose_dir, service: src.service }, { refresh: false });
    for (let i = 0; i < 60 && ctx.alive; i++) {
      await new Promise((done) => setTimeout(done, 1500));
      const data = await api.get('/api/db/sources', { project: ctx.project.id });
      const now = data.sources.find((x) => x.id === src.id);
      if (now && now.running) { if (ctx.alive) await loadSources(ctx); return; }
    }
  }

  // Right side -----------------------------------------------------------------------------------------------

  function showError(ctx, message) {
    const s = ctx.data;
    const toContainers = /Containers page/.test(message || '');
    clear(s.right, h('div', { class: 'body' },
      h('div', { class: `note ${toContainers ? 'warn' : 'error'}`, style: { whiteSpace: 'pre-wrap' } }, message),
      toContainers ? h('div', { style: { marginTop: '10px' } }, button('Open Containers', () => DP.go('containers'), { icon: 'containers' })) : null));
  }

  function openTable(ctx, table, { tab, keepView } = {}) {
    const s = ctx.data;
    const same = s.table && s.table.name === table.name && s.table.schema === table.schema;
    s.table = table;
    if (!same && !keepView) { s.where = ''; s.order = null; s.descending = false; s.offset = 0; s.count = null; s.structure = null; }
    s.tab = tab || s.tab || 'data';
    remember(ctx, { table: { schema: table.schema, name: table.name }, tab: s.tab });
    drawTree(ctx);
    drawRight(ctx);
  }

  function drawRight(ctx) {
    const s = ctx.data;
    const sqlName = isRedis(s) ? 'Commands' : 'SQL';
    const tabs = [['data', isRedis(s) ? 'Value' : 'Data'], ['structure', isRedis(s) ? 'Key' : 'Structure'], ['sql', sqlName]];
    if (!s.table && s.tab !== 'sql') s.tab = 'data';
    const t = s.table;
    s.body = h('div', { class: 'body', style: { minWidth: 0 } });
    clear(s.right,
      h('div', { class: 'head' },
        t ? h('h2', { class: 'mono', style: { fontSize: '14px' } }, t.schema && !isRedis(s) ? `${t.schema}.${t.name}` : t.name) : h('h2', null, s.source ? 'Pick a table' : 'Database'),
        t ? h('span', { class: 'tag' }, t.kind) : null,
        t && t.rows !== null && t.rows !== undefined ? h('span', { class: 'muted small' }, `about ${fmt.count(t.rows)} rows`) : null,
        h('div', { class: 'grow' }),
        h('div', { class: 'tabs', style: { margin: '-10px 0 -11px', borderBottom: 0 } },
          tabs.map(([key, title]) => h('a', { class: s.tab === key ? 'on' : '', onclick: () => { s.tab = key; remember(ctx, { tab: key }); drawRight(ctx); } }, title)))),
      s.body);
    if (s.tab === 'sql') drawSql(ctx);
    else if (!t) clear(s.body, h('div', { class: 'empty' }, s.source ? `Pick a ${isRedis(s) ? 'key' : 'table'} on the left, or write a query under ${sqlName}.` : ''));
    else if (s.tab === 'structure') loadStructure(ctx);
    else loadRows(ctx);
  }

  // Data -----------------------------------------------------------------------------------------------------

  async function loadRows(ctx) {
    const s = ctx.data;
    const redis = isRedis(s);
    const whereInput = h('input', { type: 'text', value: s.where, placeholder: "Filter: a condition, e.g. email LIKE '%@gmail.com'", style: { flex: 1, minWidth: '200px', fontFamily: 'var(--mono)', fontSize: '12.5px' } });
    const apply = () => { s.where = whereInput.value.trim(); s.offset = 0; s.count = null; loadRows(ctx); };
    whereInput.addEventListener('keydown', (e) => { if (e.key === 'Enter') apply(); });
    const limitSelect = h('select', { title: 'Rows per page', onchange: (e) => { s.limit = Number(e.target.value); s.offset = 0; loadRows(ctx); } },
      [50, 100, 250, 500, 1000].map((n) => h('option', { value: n, selected: n === s.limit }, `${n} rows`)));
    const countText = h('span', { class: 'muted small' }, s.count !== null && s.count !== undefined ? `${fmt.count(s.count)} rows${s.where ? ' match' : ''}` : '');
    const pager = h('div', { class: 'row nowrap' });
    const info = h('span', { class: 'faint small' });
    const area = h('div', { style: { marginTop: '10px' } }, h('div', { class: 'empty' }, 'Loading…'));
    clear(s.body,
      redis ? null : h('div', { class: 'row nowrap' }, whereInput, button('Apply', apply, { small: true }),
        s.where ? button('Clear', () => { s.where = ''; s.offset = 0; s.count = null; loadRows(ctx); }, { small: true, kind: 'ghost' }) : null),
      h('div', { class: 'row', style: { marginTop: redis ? 0 : '8px' } },
        pager, limitSelect, h('div', { class: 'grow' }), info, countText,
        redis ? null : button('Count rows', async () => {
          const data = await api.get('/api/db/count', params(ctx, { schema: s.table.schema, table: s.table.name, where: s.where }));
          s.count = data.count;
          countText.textContent = `${fmt.count(data.count)} rows${s.where ? ' match' : ''}`;
        }, { small: true, title: 'Exact count (can take a moment on a big table)' })),
      area);
    const ok = fresh(ctx);
    let data;
    try {
      data = await api.get('/api/db/rows', params(ctx, { schema: s.table.schema, table: s.table.name, where: s.where, order: s.order || undefined,
        desc: s.descending ? 1 : undefined, limit: s.limit, offset: s.offset }));
    } catch (error) {
      if (ok()) clear(area, h('div', { class: 'note error', style: { whiteSpace: 'pre-wrap' } }, error.message));
      return;
    }
    if (!ok()) return;
    const first = data.rows.length ? data.offset + 1 : 0;
    const last = data.offset + data.rows.length;
    clear(pager,
      button('‹ Prev', () => { s.offset = Math.max(0, s.offset - s.limit); loadRows(ctx); }, { small: true, disabled: data.offset === 0 }),
      h('span', { class: 'small', style: { padding: '0 4px' } }, data.rows.length ? `${first.toLocaleString()}–${last.toLocaleString()}` : 'none'),
      button('Next ›', () => { s.offset += s.limit; loadRows(ctx); }, { small: true, disabled: !data.more }));
    info.textContent = `${data.elapsed} ms`;
    info.title = data.sql || '';
    clear(area, grid(data.columns, data.rows, {
      order: data.order || [], descending: data.descending,
      onOrder: redis ? null : (name, descending) => { s.order = name; s.descending = descending; s.offset = 0; loadRows(ctx); },
    }));
  }

  // Structure ------------------------------------------------------------------------------------------------

  async function loadStructure(ctx) {
    const s = ctx.data;
    clear(s.body, h('div', { class: 'empty' }, 'Loading…'));
    const ok = fresh(ctx);
    let data;
    try { data = await api.get('/api/db/structure', params(ctx, { schema: s.table.schema, table: s.table.name })); }
    catch (error) { if (ok()) clear(s.body, h('div', { class: 'note error', style: { whiteSpace: 'pre-wrap' } }, error.message)); return; }
    if (!ok()) return;
    s.structure = data;
    if (data.redis) {
      const r = data.redis;
      const ttl = r.ttl === -1 ? 'never expires' : r.ttl === -2 ? 'gone' : `${fmt.count(r.ttl)} s`;
      clear(s.body, h('div', { class: 'kv' },
        h('span', null, 'Type'), h('b', null, r.kind),
        h('span', null, 'Length'), h('span', null, r.length === null ? '' : fmt.count(r.length)),
        h('span', null, 'Expires'), h('span', null, ttl),
        h('span', null, 'Memory'), h('span', null, r.memory === null ? '' : fmt.bytes(r.memory)),
        h('span', null, 'Encoding'), h('span', null, r.encoding || '')));
      return;
    }
    const columns = DP.table({
      columns: [
        { key: 'name', title: 'Column', render: (c) => h('span', { class: 'mono', style: { fontWeight: c.pk ? 650 : 400 } }, c.name) },
        { key: 'type', title: 'Type', render: (c) => h('span', { class: 'mono small' }, c.type) },
        { key: 'nullable', title: 'Null', render: (c) => (c.nullable ? 'yes' : h('span', { class: 'muted' }, 'no')) },
        { key: 'default', title: 'Default', render: (c) => (c.default === null || c.default === undefined ? '' : h('span', { class: 'mono small' }, preview(c.default))) },
        { key: 'key', title: 'Key', render: (c) => [c.pk ? h('span', { class: 'tag accent' }, 'PK') : null, c.fk ? h('span', { class: 'small' }, ' → ', h('span', { class: 'mono' }, c.fk)) : null,
          c.extra ? h('span', { class: 'faint small' }, ` ${c.extra}`) : null] },
      ],
      rows: data.columns || [], key: (c) => c.name, cls: 'compact', empty: 'No columns.',
    });
    const list = (title, items, render) => (items && items.length ? h('div', { style: { marginTop: '16px' } }, h('h3', null, title),
      h('div', { class: 'stack', style: { gap: '4px' } }, items.map(render))) : null);
    const jump = (ref) => {
      const target = s.tables.find((t) => t.name === ref.table && (!ref.schema || t.schema === ref.schema || !t.schema));
      if (target) openTable(ctx, target, { tab: 'structure' });
      else toast(`${ref.table} is not in this list (another database or schema).`);
    };
    clear(s.body,
      h('div', { class: 'muted small', style: { marginBottom: '8px' } }, `${(data.columns || []).length} columns`,
        data.primary_key && data.primary_key.length ? ` · primary key ${data.primary_key.join(', ')}` : ' · no primary key'),
      columns.el,
      list('Indexes', data.indexes, (i) => h('div', null, h('b', { class: 'mono small' }, i.name), ' ', i.primary ? h('span', { class: 'tag accent' }, 'primary') : i.unique ? h('span', { class: 'tag' }, 'unique') : null,
        h('div', { class: 'mono small muted', style: { wordBreak: 'break-word' } }, i.definition))),
      list('Foreign keys', data.foreign_keys, (f) => h('div', null, h('b', { class: 'mono small' }, f.name), h('div', { class: 'mono small muted' }, f.definition))),
      list('Referenced by', data.referenced_by, (r) => h('div', null,
        h('a', { href: '#', class: 'mono', onclick: (e) => { e.preventDefault(); jump(r); } }, r.schema && r.schema !== 'public' && r.schema !== 'main' ? `${r.schema}.${r.table}` : r.table),
        h('span', { class: 'muted small' }, ` · ${r.name}`), h('div', { class: 'mono small muted' }, r.definition))),
      data.definition ? h('div', { style: { marginTop: '16px' } }, h('h3', null, 'Definition'), h('pre', { class: 'cell-view' }, data.definition)) : null,
      data.sql ? h('div', { style: { marginTop: '16px' } }, h('h3', null, 'CREATE statement'), h('pre', { class: 'cell-view' }, data.sql)) : null,
      data.comment ? h('div', { class: 'note', style: { marginTop: '16px' } }, data.comment) : null);
  }

  // SQL / Commands -------------------------------------------------------------------------------------------

  function starter(s) {
    if (!s.source) return '';
    if (isRedis(s)) return s.table ? `TYPE ${s.table.name.includes(' ') ? JSON.stringify(s.table.name) : s.table.name}\nINFO keyspace` : 'INFO keyspace\nSCAN 0 COUNT 100';
    if (!s.table) return s.source.engine === 'sqlite' ? 'SELECT name, type FROM sqlite_master;' : 'SELECT 1;';
    return `SELECT * FROM ${qualified(s.source.engine, s.table.schema, s.table.name)} LIMIT 100;`;
  }

  function drawSql(ctx) {
    const s = ctx.data;
    if (!s.source) { clear(s.body, h('div', { class: 'empty' }, 'No database picked.')); return; }
    const key = `${s.source.id}/${s.db}`;
    const redis = isRedis(s);
    const box = h('textarea', { rows: 7, spellcheck: 'false', style: { width: '100%' }, placeholder: redis ? 'One command per line, as in redis-cli' : 'SELECT …' });
    box.value = s.sql[key] !== undefined ? s.sql[key] : starter(s);
    box.addEventListener('input', () => { s.sql[key] = box.value; });
    const results = h('div', { style: { marginTop: '12px' } });
    const status = h('span', { class: 'faint small' });
    const runIt = async () => {
      s.sql[key] = box.value;
      status.textContent = 'Running…';
      clear(results);
      const started = Date.now();
      try {
        const data = await DP.api.post('/api/db/query', { project: ctx.project.id, source: s.source.id, db: s.db, sql: box.value });
        if (!ctx.alive) return;
        status.textContent = `${data.results.length} ${data.results.length === 1 ? 'answer' : 'answers'} · ${data.elapsed} ms`;
        clear(results, data.results.map((r) => h('div', { style: { marginBottom: '14px' } },
          data.results.length > 1 ? h('div', { class: 'mono small muted', style: { marginBottom: '4px', whiteSpace: 'pre-wrap' } }, r.statement) : null,
          grid(r.columns, r.rows),
          h('div', { class: 'faint small', style: { marginTop: '4px' } }, `${r.rows.length.toLocaleString()} ${r.rows.length === 1 ? 'row' : 'rows'}`, r.more ? ' (only the first 1000 are shown)' : '', r.elapsed !== undefined ? ` · ${r.elapsed} ms` : ''))));
      } catch (error) {
        if (!ctx.alive) return;
        status.textContent = `${Date.now() - started} ms`;
        clear(results, h('div', { class: 'note error', style: { whiteSpace: 'pre-wrap' } }, error.message));
      }
    };
    box.addEventListener('keydown', (e) => {
      if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) { e.preventDefault(); runBtn.click(); }
    });
    const runBtn = button('Run', runIt, { kind: 'primary', icon: 'play', small: true });
    clear(s.body,
      box,
      h('div', { class: 'row', style: { marginTop: '8px' } }, runBtn, h('span', { class: 'faint small' }, 'Ctrl+Enter'),
        h('div', { class: 'grow' }), status,
        h('span', { class: 'tag green', title: redis ? 'Only reading commands are run.' : 'Only SELECT, WITH, SHOW, EXPLAIN… run, in a read-only session with a 15 s limit.' }, 'read only')),
      results);
    box.focus();
  }
})();
