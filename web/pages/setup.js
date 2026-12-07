/* Setup: light mode, the window, the tools this computer has, the folder list and the panel itself. */
'use strict';

(() => {
  const { h, clear, button, card, lamp, api, toast, confirm, table } = DP;

  const EXAMPLE = `{
  "name": "Shop",
  "containers": {
    "compose_dirs": ["infra"],
    "services": ["postgres", "redis", "api", "worker"],
    "start": "scripts/up.sh",
    "stop": "scripts/down.sh",
    "stop_warning": "Stops the API and the database. Data is kept."
  },
  "mobile": {
    "app_id": "com.example.shop",
    "tunnels": [8000, 8081, 8025],
    "connect": "scripts/phone-on.sh",
    "disconnect": "scripts/phone-off.sh"
  },
  "tasks": [
    {"name": "seed demo data", "command": "docker compose -f infra/docker-compose.yml exec -T api php artisan db:seed"}
  ],
  "links": [
    {"label": "Mailpit", "url": "http://localhost:8025"}
  ]
}`;

  DP.page({
    key: 'setup', title: 'Setup', icon: 'setup',
    render(ctx) {
      ctx.data.settings = h('div', null, h('div', { class: 'faint' }, 'Reading…'));
      ctx.data.tools = h('div', null, h('div', { class: 'faint' }, 'Checking the tools… (a few seconds)'));
      ctx.data.folders = h('div');
      ctx.data.about = h('div');
      clear(ctx.el, h('h1', null, 'Setup'), h('p', { class: 'sub' }, 'The panel\'s own settings and what this computer has for it.'),
        h('div', { class: 'cols' }, card('Settings', ctx.data.settings), card('Project folders', ctx.data.folders), card('This panel', ctx.data.about)),
        h('div', { style: { height: '12px' } }),
        card('Tools on this computer', ctx.data.tools),
        h('div', { style: { height: '12px' } }),
        card('.edt.json (optional, in a project folder)', h('p', { class: 'muted', style: { marginTop: 0 } },
          'Everything is found on its own; this file only adds what can\'t be guessed. Paths are relative to the folder; every part is optional.'),
        h('pre', { class: 'cell-view' }, EXAMPLE)));
      load(ctx);
    },
  });

  async function load(ctx) {
    const [settings, workspaces] = await Promise.all([api.get('/api/settings'), api.get('/api/workspaces')]);
    if (!ctx.alive) return;
    const light = h('input', { type: 'checkbox', checked: settings.light_mode, onchange: async (e) => {
      await api.post('/api/settings', { light_mode: e.target.checked }); toast(e.target.checked ? 'Light mode on' : 'Light mode off', 'ok');
    } });
    const windowMode = h('select', { onchange: async (e) => { await api.post('/api/settings', { window: e.target.value }); toast('Used the next time the panel opens.', 'ok'); } },
      h('option', { value: 'app', selected: settings.window === 'app' }, 'its own window (Chrome / Edge app mode)'),
      h('option', { value: 'browser', selected: settings.window === 'browser' }, 'a tab in the default browser'));
    clear(ctx.data.settings, h('div', { class: 'stack' },
      h('label', { class: 'check' }, light, h('b', null, 'Light mode')),
      h('div', { class: 'small muted', style: { marginTop: '-6px' } }, 'Dev servers, Metro, Gradle and emulators run at a lower priority and, on Linux, with a memory cap, so a laptop with little memory slows down instead of freezing. Metro uses 4 workers and Gradle 4 GB.'),
      h('div', null, h('div', { class: 'small muted' }, 'Open the panel in'), windowMode)));

    clear(ctx.data.folders, workspaces.workspaces.length ? workspaces.workspaces.map((w) => h('div', { class: 'row nowrap', style: { marginBottom: '6px' } },
      lamp(w.exists ? 'green' : 'red', w.exists ? '' : 'The folder is missing'),
      h('div', { class: 'grow' }, h('b', null, w.name), h('div', { class: 'faint mono small', style: { overflow: 'hidden', textOverflow: 'ellipsis' } }, w.path)),
      button(null, async () => {
        if (!(await confirm(`Take ${w.name} off the list? The folder is not touched.`, { ok: 'Remove', danger: true }))) return;
        await api.post('/api/workspaces/remove', { project: w.id });
        await DP.loadWorkspaces();
        if (DP.state.project && DP.state.project.id === w.id) await DP.openProject((DP.state.workspaces[0] || {}).id, 'setup'); else load(ctx);
      }, { icon: 'trash', small: true, kind: 'ghost', title: 'Remove from the list' })))
      : h('div', { class: 'faint' }, 'No folders yet.'),
    h('div', { style: { marginTop: '8px' } }, button('Add folder…', () => DP.addFolder(), { icon: 'plus', small: true })));

    clear(ctx.data.about, h('div', { class: 'kv small' },
      h('div', null, 'Version'), h('div', null, settings.version),
      h('div', null, 'Built with'), h('div', null, settings.go),
      h('div', null, 'System'), h('div', null, settings.system),
      h('div', null, 'Address'), h('div', { class: 'mono' }, location.host),
      h('div', null, 'Settings'), h('div', { class: 'mono' }, settings.paths.config),
      h('div', null, 'Logs'), h('div', { class: 'mono' }, settings.paths.cache),
      h('div', null, 'Downloaded tools'), h('div', { class: 'mono' }, settings.paths.tools)),
    h('div', { style: { marginTop: '10px' } }, button('Stop the panel', async () => {
      if (!(await confirm('Stop the panel\'s server? Containers, Metro, dev servers and emulators keep running. Open the panel again from its launcher.', { ok: 'Stop', danger: true }))) return;
      await api.post('/api/quit', {});
      document.body.innerHTML = '<p style="padding:40px;font:15px system-ui">The panel is stopped. Open it again from its launcher.</p>';
    }, { small: true, kind: 'danger' })));

    const tools = await api.get('/api/tools');
    if (!ctx.alive) return;
    const t = table({
      key: (r) => r.name, cls: 'compact',
      columns: [
        { key: 'lamp', title: '', width: '18px', render: (r) => lamp(r.found ? 'green' : '') },
        { key: 'name', title: 'Tool', render: (r) => h('b', null, r.name) },
        { key: 'version', title: 'Version', render: (r) => r.found ? h('span', { class: 'mono small' }, r.version || 'found') : h('span', { class: 'faint small' }, 'not installed') },
        { key: 'for', title: 'For', render: (r) => h('span', { class: 'small muted' }, r.for) },
        { key: 'hint', title: 'How to get it', render: (r) => !r.found && r.hint ? h('code', { class: 'small', style: { userSelect: 'all' } }, r.hint) : (r.found ? h('span', { class: 'faint mono small' }, r.path) : '') },
      ],
      rows: tools.tools,
    });
    clear(ctx.data.tools,
      h('div', { class: `note ${tools.engine.ok ? '' : 'warn'}`, style: { marginBottom: '10px' } },
        h('b', null, 'Containers: '), tools.engine.ok ? tools.engine.detail : `${tools.engine.detail}. ${tools.engine_hint}`,
        tools.engine.ok ? null : h('div', { class: 'small', style: { marginTop: '4px' } }, 'Docker Desktop is not needed: any engine that answers the docker command works.')),
      t.el,
      h('p', { class: 'faint small' }, 'Android (adb, emulator, SDK tools, scrcpy) and iPhone tools are checked on the Phone & emulator page.'));
  }
})();
