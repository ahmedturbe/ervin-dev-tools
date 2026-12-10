/* Overview: what the folder holds, its stacks, the pages to open and what runs right now. */
'use strict';

(() => {
  const { h, clear, button, card, lamp, api, run, confirm, ask, toast, icon, fmt } = DP;

  const openUrl = (url) => api.post('/api/open', { kind: 'url', target: url });

  function found(project) {
    const f = project.facts;
    const rows = [];
    const add = (label, items) => { if (items.length) rows.push(h('div', null, label), h('div', null, items)); };
    add('Docker Compose', f.compose.map((c) => h('div', { class: 'mono small' }, c.rel === '.' ? c.files.join(', ') : `${c.rel}/${c.files[0]}`)));
    add('Mobile apps', f.mobile.map((m) => h('div', null, h('b', null, m.name), ' ', h('span', { class: 'tag accent' }, { expo: 'Expo', 'react-native': 'React Native', flutter: 'Flutter', android: 'Android', ios: 'iOS' }[m.framework] || m.framework),
      m.android_id ? h('span', { class: 'faint small mono' }, ` ${m.android_id}`) : null)));
    add('Node packages', f.node.map((n) => h('div', null, h('span', { class: 'mono small' }, n.rel === '.' ? n.name : n.rel), ' ', h('span', { class: 'tag' }, n.manager), ' ', n.kinds.slice(0, 3).map((k) => h('span', { class: 'tag accent', style: { marginLeft: '3px' } }, k)))));
    add('PHP', f.composer.map((c) => h('div', null, h('span', { class: 'mono small' }, c.rel), c.laravel ? h('span', { class: 'tag accent', style: { marginLeft: '6px' } }, 'Laravel') : null)));
    add('Python', f.python.map((p) => h('div', null, h('span', { class: 'mono small' }, p.rel), ' ', h('span', { class: 'tag' }, p.kind))));
    add('Makefiles', f.make.map((m) => h('div', { class: 'mono small' }, `${m.rel}/${m.file} · ${m.targets.length} targets`)));
    add('Databases in .env', f.env_dbs.map((d) => h('div', { class: 'small' }, h('span', { class: 'tag' }, d.engine), ' ', h('span', { class: 'mono' }, d.rel), d.host ? h('span', { class: 'faint' }, ` → ${d.host}${d.port ? ':' + d.port : ''}`) : null)));
    add('SQLite files', f.sqlite.map((s) => h('div', { class: 'mono small' }, `${s.rel} (${fmt.bytes(s.size)})`)));
    add('Git repos', f.git.map((g) => h('div', { class: 'mono small' }, g.rel === '.' ? 'this folder' : g.rel)));
    if (!rows.length) {
      return h('div', { class: 'empty stack', style: { alignItems: 'center' } },
        h('div', null, 'Nothing to run in this folder yet.'),
        button('Set up this project', () => DP.go('wizard'), { icon: 'wizard', kind: 'primary' }),
        h('div', { class: 'small faint' }, 'Pick the apps and where they go (e.g. a Laravel API, a React Native app), a database and the phone: the setup makes the containers.'));
    }
    return h('div', { class: 'kv' }, rows);
  }

  /** The one thing to do now, as a highlighted line with its button: blue = a next step, amber = needs you, green = all set. */
  function nextStep(ctx, data) {
    const stacks = data.stacks.filter((s) => !s.error);
    if (!stacks.length) return null;
    const line = (kind, iconName, title, text, ...buttons) => h('div', { class: `next ${kind}` },
      h('span', { class: 'step-icon' }, icon(iconName, 17)),
      h('div', { class: 'grow' }, h('b', null, title), text ? h('span', { class: 'small muted' }, text) : null),
      buttons);
    if (!data.engine.ok) {
      return line('warn', 'docker', 'The container engine is not running', data.engine.detail,
        button('Start the engine', () => run('/api/containers/engine', {}), { kind: 'primary', icon: 'play' }));
    }
    const stopped = stacks.find((s) => s.running.length < s.total);
    if (stopped) {
      const name = stopped.rel === '.' ? 'the stack' : `${stopped.rel}`;
      return line('', 'play', `Start ${name}`,
        `${stopped.running.length} of ${stopped.total} services run. Starting brings up the rest; data in volumes is kept.`,
        button(`Start ${name}`, () => run('/api/containers/action', { action: 'up', dir: stopped.dir }), { kind: 'primary', icon: 'play' }));
    }
    const pages = ctx.project.pages || [];
    return line('done', 'check', 'Everything is running',
      data.links.length ? 'Open a local page on the right, or go on to the database or the phone.' : 'Go on to the database or the phone.',
      pages.includes('database') ? button('Database', () => DP.go('database'), { icon: 'database' }) : null,
      pages.includes('mobile') ? button('Phone & emulator', () => DP.go('mobile'), { icon: 'mobile' }) : null);
  }

  DP.page({
    key: 'overview', title: 'Overview', icon: 'overview', interval: 5000,
    render(ctx) {
      const p = ctx.project;
      const actions = h('div', { class: 'row' },
        button('Folder', () => api.post('/api/open', { kind: 'folder', target: p.path }), { icon: 'folder', small: true }),
        button('Editor', () => api.post('/api/open', { kind: 'editor', target: p.path }), { icon: 'external', small: true, title: 'Open the folder in VS Code (or another editor on PATH)' }),
        button('Terminal', () => api.post('/api/open', { kind: 'terminal', target: p.path }), { icon: 'terminal', small: true }),
        button('Rename', async () => {
          const name = await ask({ title: 'Rename', label: 'The name shown in the app (the folder keeps its name).', value: p.name });
          if (name) { await api.post('/api/workspaces/rename', { project: p.id, name }); await DP.loadWorkspaces(); await DP.openProject(p.id, 'overview', { rescan: true }); }
        }, { small: true, kind: 'ghost' }),
        button('Remove from list', async () => {
          if (!(await confirm(`Take ${p.name} off the app's list? Nothing in the folder is changed or deleted.`, { ok: 'Remove', danger: true }))) return;
          const data = await api.post('/api/workspaces/remove', { project: p.id });
          await DP.loadWorkspaces();
          await DP.openProject(data.workspaces[0] && data.workspaces[0].id);
        }, { small: true, kind: 'ghost' }));
      ctx.data.next = h('div');
      ctx.data.stacks = h('div', { class: 'stack' }, h('div', { class: 'faint' }, 'Reading…'));
      ctx.data.links = h('div', { class: 'stack' });
      ctx.data.running = h('div', { class: 'stack' });
      clear(ctx.el,
        h('div', { class: 'row', style: { alignItems: 'flex-start', marginBottom: '14px' } },
          h('div', { class: 'grow' }, h('h1', null, p.name), h('div', { class: 'muted mono small' }, p.path)), actions),
        p.error ? h('div', { class: 'note error', style: { marginBottom: '12px' } }, p.error) : null,
        ctx.data.next,
        p.facts.truncated ? h('div', { class: 'note warn', style: { marginBottom: '12px' } }, 'This folder is very big; the scan stopped early. Add a .edt.json with "scan_depth": 2, or add the subfolder you work in.') : null,
        h('div', { class: 'cols' },
          card('Stacks', ctx.data.stacks),
          card('Open', ctx.data.links),
          card('Running now', ctx.data.running),
          Object.assign(card('In this folder', found(p)), { style: 'grid-column: 1 / -1' })),
        p.preset ? h('p', { class: 'faint small', style: { marginTop: '14px' } }, `Built-in settings for ${p.name} are on: its containers, phone tunnels and pages need no setup.`) : null,
        p.has_config || p.preset ? null : h('p', { class: 'faint small', style: { marginTop: '14px' } },
          'Everything here is found on its own. For what can\'t be guessed (your own start scripts, more links, phone tunnels) add a .edt.json to the folder; the Setup page has an example.'));
    },
    async refresh(ctx) {
      const data = await api.get('/api/overview', { project: ctx.project.id });
      if (!ctx.alive) return;
      clear(ctx.data.stacks, data.stacks.length ? data.stacks.map((s) => {
        const color = s.error ? 'red' : s.unhealthy.length ? 'amber' : s.running.length === 0 ? '' : s.running.length >= s.total ? 'green' : 'amber';
        return h('div', { class: 'row nowrap' }, lamp(data.engine.ok ? color : ''),
          h('div', { class: 'grow' }, h('b', { class: 'mono' }, s.rel === '.' ? 'this folder' : s.rel), h('div', { class: 'small muted' },
            !data.engine.ok ? data.engine.detail : s.error ? s.error.split('\n')[0] : `${s.running.length} of ${s.total} running` + (s.unhealthy.length ? `, unhealthy: ${s.unhealthy.join(', ')}` : ''))),
          s.running.length < s.total
            ? button('Start', () => run('/api/containers/action', { action: 'up', dir: s.dir }), { icon: 'play', small: true, disabled: !data.engine.ok })
            : null,
          s.running.length
            ? button('Stop', () => run('/api/containers/action', { action: 'stop', dir: s.dir }), { icon: 'stop', small: true, disabled: !data.engine.ok, title: 'Stop the containers; data in volumes is kept' })
            : null);
      }) : h('div', { class: 'faint' }, 'No Docker Compose here.'));
      clear(ctx.data.next, nextStep(ctx, data));
      clear(ctx.data.links, data.links.length ? data.links.map((l) => h('div', { class: 'row nowrap' },
        h('a', { href: '#', onclick: (e) => { e.preventDefault(); openUrl(l.url); }, class: 'grow' }, l.label), h('span', { class: 'faint small mono' }, l.url.replace(/^https?:\/\//, ''))))
        : h('div', { class: 'faint' }, 'Local pages show here once their containers or dev servers run.'));
      clear(ctx.data.running, data.running_jobs.length ? data.running_jobs.map((j) => h('div', { class: 'row nowrap' }, lamp('green'),
        h('a', { href: '#', class: 'grow', onclick: (e) => { e.preventDefault(); DP.logs.follow(j.key, true); } }, j.title),
        j.url ? button(null, () => openUrl(j.url), { icon: 'external', small: true, title: j.url }) : null,
        button(null, () => run('/api/jobs/stop', { key: j.key }), { icon: 'stop', small: true, kind: 'danger', title: 'Stop' })))
        : h('div', { class: 'faint' }, 'Nothing started from the app is running.'));
    },
  });
})();
