/* Project setup: pick the parts of a project (apps in their folders, a database, Redis, mail, the phone), see the
   files and the commands it will run, then create. The preview follows every change in the form. */
'use strict';

(() => {
  const { h, clear, button, card, api, run, confirm, toast } = DP;

  const S = {
    label: { display: 'flex', flexDirection: 'column', gap: '3px', minWidth: '120px' },
    grid: { display: 'grid', gridTemplateColumns: 'repeat(auto-fill, minmax(150px, 1fr))', gap: '10px', alignItems: 'end' },
    pre: { margin: '6px 0 0', padding: '8px 10px', background: 'var(--code)', color: 'var(--code-text)', borderRadius: '6px',
      maxHeight: '340px', overflow: 'auto', whiteSpace: 'pre' },
  };

  function field(label, control, hint) {
    return h('label', { style: S.label }, h('span', { class: 'small muted' }, label), control, hint ? h('span', { class: 'small faint' }, hint) : null);
  }

  function input(value, onchange, attrs = {}) {
    const el = h('input', { type: attrs.type || 'text', value: value === undefined || value === null ? '' : value, placeholder: attrs.placeholder,
      style: { width: attrs.width || '100%' }, min: attrs.min, max: attrs.max });
    el.addEventListener('input', () => onchange(attrs.type === 'number' ? Number(el.value) : el.value));
    return el;
  }

  function select(options, value, onchange, attrs = {}) {
    const el = h('select', { style: { width: '100%' }, disabled: attrs.disabled },
      options.map(([v, label, disabled]) => h('option', { value: v, disabled: !!disabled }, label)));
    el.value = value;
    el.addEventListener('change', () => onchange(el.value));
    return el;
  }

  function check(label, value, onchange, hint) {
    const box = h('input', { type: 'checkbox', checked: value });
    box.addEventListener('change', () => onchange(box.checked));
    return h('label', { class: 'row', style: { gap: '6px', alignItems: 'flex-start' } }, box,
      h('span', null, h('b', null, label), hint ? h('span', { class: 'muted' }, ` · ${hint}`) : null));
  }

  // The form ------------------------------------------------------------------------------------------------------

  function freePort(spec, wanted) {
    const used = new Set(spec.apps.map((a) => a.port));
    let port = wanted;
    while (used.has(port)) port += 1;
    return port;
  }

  function freeFolder(spec, wanted) {
    const used = new Set(spec.apps.map((a) => a.folder).concat([spec.infra]));
    if (!used.has(wanted)) return wanted;
    let n = 2;
    while (used.has(`${wanted}-${n}`)) n += 1;
    return `${wanted}-${n}`;
  }

  function addApp(ctx, type) {
    const spec = ctx.data.spec;
    const meta = ctx.data.catalog.apps[type];
    spec.apps.push({ type, folder: freeFolder(spec, meta.folder), mode: 'new', version: (meta.versions || [''])[0] || '',
      port: type === 'expo' ? meta.port : freePort(spec, meta.port) });
    if (type === 'expo' && spec.phone.target === 'none') spec.phone.target = 'android';
    if (type === 'laravel' && spec.database.type === 'none') spec.database = { type: 'postgres', version: '17' };
    if (type === 'laravel') spec.vite = true;
    if (type === 'php' && spec.database.type === 'none') spec.database = { type: 'mariadb', version: '11.8' };
    changed(ctx, true);
  }

  function appCard(ctx, app, index) {
    const spec = ctx.data.spec;
    const meta = ctx.data.catalog.apps[app.type];
    const set = (key, redraw) => (value) => { app[key] = value; changed(ctx, redraw); };
    return h('div', { class: 'card', style: { padding: '10px 12px' } },
      h('div', { class: 'row', style: { marginBottom: '8px' } },
        h('b', null, meta.title),
        h('span', { class: `tag ${meta.runs === 'container' ? 'accent' : ''}` }, meta.runs === 'container' ? 'in a container' : 'on this computer'),
        h('div', { class: 'grow' }),
        button(null, () => { spec.apps.splice(index, 1); changed(ctx, true); }, { icon: 'trash', small: true, kind: 'ghost', title: 'Remove from the setup (nothing on disk is touched)' })),
      h('div', { style: S.grid },
        field('Folder', input(app.folder, set('folder')), app.folder === '.' ? 'the project folder itself' : null),
        field('Code', select([['new', `New (${meta.new})`], ['existing', 'Use the code in the folder']], app.mode, set('mode'))),
        meta.versions.length ? field(meta.version_label, select(meta.versions.map((v) => [v, `${meta.version_label} ${v}`]), app.version, set('version'))) : null,
        app.type === 'expo'
          ? field('Metro', h('span', { class: 'mono', style: { lineHeight: '30px' } }, '8081'), 'the Phone page starts it')
          : field('Port on this computer', input(app.port, set('port'), { type: 'number', min: 1024, max: 65535 }))),
      h('div', { class: 'small faint', style: { marginTop: '6px' } }, meta.about));
  }

  function drawForm(ctx) {
    const { spec, catalog, info } = ctx.data;
    const el = ctx.data.formEl;
    const laravel = spec.apps.some((a) => a.type === 'laravel');
    const expo = spec.apps.some((a) => a.type === 'expo');
    const dbMeta = catalog.databases[spec.database.type];
    clear(el,
      !info.engine.ok ? h('div', { class: 'note warn' }, `No container engine answers: ${info.engine.detail} `,
        h('a', { href: '#', onclick: (e) => { e.preventDefault(); DP.go('docker'); } }, 'Open the Docker page')) : null,
      info.has_compose ? h('div', { class: 'note' }, 'This folder already has a Compose stack. The setup only adds what is missing and never overwrites a file; a stack it makes goes to its own folder.',
        h('div', { style: { marginTop: '6px' } }, check('Write the stack\'s files again', !!spec.rewrite, (v) => { spec.rewrite = v; changed(ctx); },
          'compose.yaml and the Dockerfiles this setup made get the form below; the old ones stay as .bak, infra/.env keeps the passwords'))) : null,
      (info.suggestion.found || []).length ? card(h('div', { class: 'row grow' }, h('h2', null, 'Read from the project'),
        h('span', { class: 'muted small' }, 'the form below starts from this; change anything')),
        h('ul', { style: { margin: 0, paddingLeft: '20px' } }, info.suggestion.found.map((note) => h('li', { style: { padding: '2px 0' } }, note)))) : null,

      card('Project', h('div', { style: S.grid },
        field('Name', input(spec.name, (v) => { spec.name = v; changed(ctx); }), 'names the containers and volumes'),
        field('Infra folder', input(spec.infra, (v) => { spec.infra = v; changed(ctx); }), 'compose.yaml, .env and Dockerfiles go here'))),

      card(h('div', { class: 'row grow' }, h('h2', null, 'Apps'), h('span', { class: 'muted small' }, 'each in its own folder'), h('div', { class: 'grow' }),
        Object.entries(catalog.apps).map(([type, meta]) => button(meta.title, () => addApp(ctx, type), { icon: 'plus', small: true }))),
        spec.apps.length ? h('div', { class: 'stack' }, spec.apps.map((app, i) => appCard(ctx, app, i)))
          : h('div', { class: 'empty' }, 'No apps yet: add the ones this project has, e.g. a Laravel API and a React Native app.'),
        laravel ? h('div', { class: 'row', style: { marginTop: '10px', gap: '18px' } },
          check('Queue worker', spec.queue, (v) => { spec.queue = v; changed(ctx); }, 'php artisan queue:work'),
          check('Scheduler', spec.scheduler, (v) => { spec.scheduler = v; changed(ctx); }, 'php artisan schedule:work'),
          check('Vite', !!spec.vite, (v) => { spec.vite = v; changed(ctx); }, 'npm run dev in a Node container')) : null),

      card('Database and services', h('div', { class: 'stack' },
        h('div', { style: S.grid },
          field('Database', select([['none', 'None']].concat(Object.entries(catalog.databases).map(([k, m]) => [k, m.title])), spec.database.type, (v) => {
            spec.database = v === 'none' ? { type: 'none' } : { type: v, version: catalog.databases[v].versions[0], port: catalog.databases[v].port, copy: !!spec.database.copy };
            changed(ctx, true);
          })),
          dbMeta ? field('Version', select(dbMeta.versions.map((v) => [v, v]), spec.database.version, (v) => { spec.database.version = v; changed(ctx); })) : null,
          dbMeta ? field('Port on this computer', input(spec.database.port || dbMeta.port, (v) => { spec.database.port = v; changed(ctx); }, { type: 'number', min: 1024, max: 65535 })) : null),
        dbMeta && info.suggestion.copy_from ? check('Copy the data', !!spec.database.copy, (v) => { spec.database.copy = v; changed(ctx); },
          `from ${info.suggestion.copy_from}, only while the new database has no tables; the original is only read`) : null,
        Object.entries(catalog.extras).map(([key, meta]) => check(meta.title, spec.extras[key], (v) => { spec.extras[key] = v; changed(ctx); }, meta.about)))),

      expo ? card('Phone', h('div', { class: 'stack' },
        h('div', { class: 'row', style: { gap: '18px' } }, Object.entries(catalog.phones).map(([key, label]) => {
          const disabled = key === 'ios' && !catalog.mac;
          const radio = h('input', { type: 'radio', name: 'wz-phone', checked: spec.phone.target === key, disabled });
          radio.addEventListener('change', () => { spec.phone.target = key; changed(ctx); });
          return h('label', { class: 'row', style: { gap: '6px', opacity: disabled ? 0.5 : 1 }, title: disabled ? 'Apple ships the iOS Simulator only with Xcode on macOS.' : null }, radio, label);
        })),
        h('div', { style: S.grid }, field('App id (optional)', input(spec.phone.app_id, (v) => { spec.phone.app_id = v; changed(ctx); }, { placeholder: 'com.example.shop' }),
          'for development builds; Expo Go works without it')),
        h('div', { class: 'small faint' }, 'The app reaches the API as localhost: on Android through the tunnels the Phone page makes, in the iOS Simulator directly.'))) : null);
  }

  // The preview -----------------------------------------------------------------------------------------------

  function drawPreview(ctx) {
    const { preview, error, previewEl, info } = ctx.data;
    if (error) return clear(previewEl, h('div', { class: 'note error' }, error));
    if (!preview) return clear(previewEl, h('div', { class: 'empty' }, 'The files and commands show here.'));
    const fileRow = (f) => {
      const body = h('pre', { style: { ...S.pre, display: 'none' } }, f.content);
      const toggle = h('a', { href: '#', class: 'mono', onclick: (e) => { e.preventDefault(); body.style.display = body.style.display === 'none' ? 'block' : 'none'; } }, f.path);
      return h('div', { style: { padding: '4px 0' } }, h('div', { class: 'row' }, toggle,
        f.replace ? h('span', { class: 'tag amber', title: 'Written again; the old one is kept as .bak' }, 'rewritten')
          : f.exists ? h('span', { class: 'tag', title: 'Already there: kept as it is' }, 'kept') : h('span', { class: 'tag green' }, 'new')), body);
    };
    clear(previewEl,
      preview.warnings.map((w) => h('div', { class: 'note warn', style: { marginBottom: '8px' } }, w)),
      card(h('div', { class: 'row grow' }, h('h2', null, 'Files'), h('span', { class: 'muted small' }, 'click one to read it')),
        preview.files.map(fileRow)),
      card(h('div', { class: 'row grow' }, h('h2', null, 'Steps'), h('span', { class: 'muted small' }, 'run one by one in the log below; 1 is writing the files')),
        preview.steps.length ? h('ol', { style: { margin: 0, paddingLeft: '20px' } }, preview.steps.map((s) => h('li', { style: { padding: '4px 0' } },
          h('div', null, s.title), h('div', { class: 'mono small muted' }, s.command, h('span', { class: 'faint' }, `   in ${s.where}`)))))
          : h('div', { class: 'muted' }, 'Only files: nothing to run.')),
      h('div', { class: 'row' },
        button('Create', () => create(ctx), { icon: 'play', kind: 'primary', disabled: !preview.can_create || info.running }),
        info.running ? h('span', { class: 'muted' }, 'A setup is running: see the log below.') : null,
        !preview.can_create ? h('span', { class: 'muted' }, 'Fix the first warning above to create.') : null));
  }

  let timer = null;
  function changed(ctx, redraw) {
    if (redraw) drawForm(ctx);
    clearTimeout(timer);
    timer = setTimeout(() => refreshPreview(ctx), 450);
  }

  async function refreshPreview(ctx) {
    const asked = JSON.stringify(ctx.data.spec);
    try {
      const preview = await api.post('/api/wizard/preview', { project: ctx.project.id, spec: ctx.data.spec });
      if (!ctx.alive || asked !== JSON.stringify(ctx.data.spec)) return;
      ctx.data.preview = preview; ctx.data.error = null;
    } catch (error) {
      if (!ctx.alive) return;
      ctx.data.preview = null; ctx.data.error = error.message;
    }
    drawPreview(ctx);
  }

  async function create(ctx) {
    const { spec, preview } = ctx.data;
    const making = preview.files.filter((f) => !f.exists).length;
    const ok = await confirm(`Write ${making} file${making === 1 ? '' : 's'} and run ${preview.steps.length} step${preview.steps.length === 1 ? '' : 's'}?\n\n`
      + 'Nothing that exists is overwritten. Downloading the images and the installers can take a few minutes the first time; '
      + 'the log below shows each step.', { title: `Create ${spec.name}`, ok: 'Create' });
    if (!ok) return;
    await run('/api/wizard/create', { spec }, { refresh: false });
    ctx.data.info.running = true;
    drawPreview(ctx);
    watch(ctx);
  }

  /** When the setup job ends, the project is scanned again: its new stacks, apps and phone get their pages. */
  function watch(ctx) {
    const tick = async () => {
      if (!ctx.alive) return;
      try {
        const { jobs } = await api.get('/api/jobs', { project: ctx.project.id });
        const job = jobs.find((j) => j.key === 'setup');
        if (job && !job.running) {
          if (job.exit === 0) {
            toast('The project is set up. Its containers are on the Containers page.', 'ok', 7000);
            await DP.openProject(ctx.project.id, 'containers', { rescan: true });
          } else {
            toast('A setup step failed: the log below says which and why. Fix it and press Create again.', 'error');
            ctx.data.info.running = false;
            drawPreview(ctx);
          }
          return;
        }
      } catch (_) { /* try again */ }
      setTimeout(tick, 2500);
    };
    setTimeout(tick, 2500);
  }

  DP.page({
    key: 'wizard', title: 'Project setup', icon: 'wizard',
    async render(ctx) {
      ctx.data.formEl = h('div', { class: 'stack' });
      ctx.data.previewEl = h('div', { class: 'stack' });
      ctx.el.appendChild(h('div', { class: 'stack' },
        h('div', null, h('h1', { style: { margin: '0 0 4px' } }, 'Project setup'),
          h('p', { class: 'sub' }, 'Say what goes where: the apps and their folders, the database and the services, the phone. ',
            'The setup writes a plain Docker Compose stack and runs the usual installers; nothing is overwritten.')),
        h('div', { class: 'split', style: { gridTemplateColumns: 'minmax(420px, 1fr) minmax(380px, 1fr)', alignItems: 'start' } },
          ctx.data.formEl, ctx.data.previewEl)));
      clear(ctx.data.formEl, h('div', { class: 'empty' }, 'Looking at the folder…'));
      try {
        const info = await api.get('/api/wizard', { project: ctx.project.id });
        if (!ctx.alive) return;
        ctx.data.info = info;
        ctx.data.catalog = info.catalog;
        ctx.data.spec = JSON.parse(JSON.stringify(info.suggestion));
        drawForm(ctx);
        drawPreview(ctx);
        refreshPreview(ctx);
        if (info.running) watch(ctx);
      } catch (error) {
        clear(ctx.data.formEl, h('div', { class: 'note error' }, error.message));
      }
    },
  });
})();
