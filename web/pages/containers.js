/* Containers: every Compose stack, a row per service with its state, ports, CPU and memory, and the actions. */
'use strict';

(() => {
  const { h, clear, button, card, lamp, api, run, confirm, table } = DP;

  function stateOf(row) {
    if (row.state === 'running' && (row.health === '' || row.health === 'healthy')) return ['green', row.health === 'healthy' ? 'running · healthy' : 'running'];
    if (row.state === 'running') return ['amber', `running · ${row.health}`];
    if (['restarting', 'created', 'starting', 'paused'].includes(row.state)) return ['amber', row.state];
    if (row.state === 'exited' || row.state === 'dead') {
      // Stopped is idle (grey); only a crash (a non-zero exit code other than a stop signal, or dead) is red.
      const code = /\((\d+)\)/.exec(row.status || '');
      const failed = row.state === 'dead' || (code && !['0', '137', '143'].includes(code[1]));
      return [failed ? 'red' : '', failed ? `failed · exit ${code ? code[1] : row.state}` : 'stopped'];
    }
    return ['', row.profiles && row.profiles.length ? 'tool, not started by Start all' : 'not created'];
  }

  function ports(row) {
    return (row.ports || []).map((p) => {
      const local = `${p.published}`;
      const web = p.protocol === 'tcp' && !['postgres', 'mysql', 'redis', 'mongo', 'sqlserver'].includes(row.kind) && p.target !== 1025;
      return web && row.state === 'running'
        ? h('a', { href: '#', class: 'mono small', style: { marginRight: '8px' }, title: `localhost:${p.published} → ${p.target}`, onclick: (e) => { e.preventDefault(); api.post('/api/open', { kind: 'url', target: `http://localhost:${p.published}` }); } }, local)
        : h('span', { class: 'mono small muted', style: { marginRight: '8px' }, title: `${p.host_ip || '0.0.0.0'}:${p.published} → ${p.target}` }, local);
    });
  }

  function stackCard(ctx, stack, data) {
    const ok = data.engine.ok;
    const running = stack.services.filter((s) => s.state === 'running').length;
    const t = table({
      key: (r) => r.service, cls: 'compact',
      columns: [
        { key: 'lamp', title: '', render: (r) => lamp(stateOf(r)[0], null, r.busy), width: '18px' },
        { key: 'service', title: 'Service', render: (r) => h('div', null, h('b', null, r.service), r.kind ? h('span', { class: 'tag accent', style: { marginLeft: '6px' } }, r.kind) : null,
          (r.profiles || []).map((p) => h('span', { class: 'tag', style: { marginLeft: '6px' } }, p)), r.orphan ? h('span', { class: 'tag amber', style: { marginLeft: '6px' } }, 'not in the file') : null) },
        { key: 'image', title: 'Image', render: (r) => h('span', { class: 'mono small muted' }, r.image) },
        { key: 'ports', title: 'Ports', render: ports },
        { key: 'state', title: 'State', render: (r) => h('span', { class: 'small' }, stateOf(r)[1]) },
        { key: 'cpu', title: 'CPU', render: (r) => r.cpu || '', cls: 'num' },
        { key: 'memory', title: 'Memory', render: (r) => r.memory || '', cls: 'num' },
        { key: 'actions', title: '', cls: 'actions', render: (r) => [
          r.state === 'running'
            ? button(null, () => run('/api/containers/action', { action: 'stop', dir: stack.dir, service: r.service }), { icon: 'stop', small: true, title: 'Stop', disabled: !ok || r.busy })
            : button(null, () => run('/api/containers/action', { action: 'up', dir: stack.dir, service: r.service }), { icon: 'play', small: true, title: 'Start (with what it depends on)', disabled: !ok || r.busy || r.orphan }),
          button(null, () => run('/api/containers/action', { action: 'restart', dir: stack.dir, service: r.service }), { icon: 'restart', small: true, title: 'Restart', disabled: !ok || r.state !== 'running' }),
          button(null, () => run('/api/containers/logs', { dir: stack.dir, service: r.service }, { refresh: false }), { icon: 'logs', small: true, title: 'Follow its log below' }),
          button(null, () => run('/api/containers/shell', { dir: stack.dir, service: r.service }, { refresh: false }), { icon: 'terminal', small: true, title: 'A shell inside the container, in a terminal window', disabled: r.state !== 'running' }),
        ] },
      ],
      rows: stack.services,
      empty: 'This compose file has no services.',
    });
    const c = card(h('div', { class: 'row grow' },
      lamp(!ok ? '' : running === 0 ? '' : running === stack.services.filter((s) => !(s.profiles || []).length).length ? 'green' : 'amber', null, stack.busy),
      h('h2', null, stack.name), h('span', { class: 'faint mono small' }, stack.rel), h('div', { class: 'grow' }),
      button('Start all', () => run('/api/containers/action', { action: 'up', dir: stack.dir }), { icon: 'play', small: true, kind: 'primary', disabled: !ok || stack.busy }),
      button('Stop all', () => run('/api/containers/action', { action: 'stop', dir: stack.dir }), { icon: 'stop', small: true, disabled: !ok || stack.busy || !running }),
      button('Down', async () => {
        if (await confirm('Remove the containers of this stack? Volumes stay, so databases keep their data. Start all brings them back.', { ok: 'Down', danger: true }))
          await run('/api/containers/action', { action: 'down', dir: stack.dir });
      }, { small: true, kind: 'ghost', disabled: !ok || stack.busy, title: 'docker compose down (never -v: data stays)' }),
      button('Pull', () => run('/api/containers/action', { action: 'pull', dir: stack.dir }), { small: true, kind: 'ghost', disabled: !ok || stack.busy, title: 'Download newer images' }),
      button('Build', () => run('/api/containers/action', { action: 'build', dir: stack.dir }), { small: true, kind: 'ghost', disabled: !ok || stack.busy, title: 'Build the images made here' })),
    stack.error ? h('div', { class: 'note error', style: { marginBottom: '8px', whiteSpace: 'pre-wrap' } }, stack.error) : null,
    stack.ps_error ? h('div', { class: 'note warn', style: { marginBottom: '8px' } }, stack.ps_error) : null,
    t.el);
    c.body.classList.add('flush');
    return c;
  }

  DP.page({
    key: 'containers', title: 'Containers', icon: 'containers', interval: 4000,
    render(ctx) {
      ctx.data.stats = false;
      ctx.data.top = h('div');
      ctx.data.list = h('div', { class: 'stack' }, h('div', { class: 'faint' }, 'Asking Docker…'));
      clear(ctx.el,
        h('div', { class: 'row', style: { marginBottom: '12px' } },
          h('div', { class: 'grow' }, h('h1', null, 'Containers'), h('div', { class: 'muted' }, 'Docker Compose stacks of this folder. Down and Stop never delete volumes, so databases keep their data.')),
          h('label', { class: 'check small', title: 'docker stats takes about two seconds, so it is off by default' },
            h('input', { type: 'checkbox', onchange: (e) => { ctx.data.stats = e.target.checked; DP.refreshNow(); } }), 'CPU and memory')),
        ctx.data.top, ctx.data.list);
    },
    async refresh(ctx) {
      const data = await api.get('/api/containers', { project: ctx.project.id, stats: ctx.data.stats ? 1 : undefined });
      if (!ctx.alive) return;
      const custom = data.custom;
      clear(ctx.data.top,
        !data.engine.ok ? h('div', { class: 'note warn', style: { marginBottom: '12px' } }, h('b', null, 'No container engine answers. '), data.engine.detail,
          h('div', null, button('Start the engine', () => run('/api/containers/engine', {}), { small: true, kind: 'primary', icon: 'play' }))) : null,
        custom.has_start || custom.has_stop ? h('div', { class: 'card', style: { marginBottom: '12px' } }, h('div', { class: 'body row' },
          h('div', { class: 'grow' }, h('b', null, 'This project\'s own scripts'), h('div', { class: 'small muted' }, 'From .edt.json: they start and stop the stack the project\'s way.')),
          custom.has_start ? button(custom.start_label || 'Start containers', () => run('/api/containers/action', { action: 'custom_start' }), { icon: 'play', kind: 'primary' }) : null,
          custom.has_stop ? button(custom.stop_label || 'Stop all', async () => {
            if (await confirm(custom.stop_warning || 'Stops the whole stack the project\'s way.', { ok: 'Stop all', danger: true })) await run('/api/containers/action', { action: 'custom_stop' });
          }, { icon: 'stop', kind: 'danger' }) : null)) : null);
      clear(ctx.data.list, data.stacks.length ? data.stacks.map((s) => stackCard(ctx, s, data)) : h('div', { class: 'empty' }, 'No compose file in this folder.'));
    },
  });
})();
