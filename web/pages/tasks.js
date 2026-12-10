/* Scripts: package.json, Composer, Makefile, Django and the project's own tasks, one click each. */
'use strict';

(() => {
  const { h, clear, button, lamp, api, run, card, table } = DP;

  DP.page({
    key: 'tasks', title: 'Scripts', icon: 'tasks', interval: 4000,
    render(ctx) {
      ctx.data.filter = '';
      const search = h('input', { type: 'search', placeholder: 'Filter scripts…', style: { width: '240px' },
        oninput: (e) => { ctx.data.filter = e.target.value.toLowerCase(); draw(ctx); } });
      ctx.data.list = h('div', { class: 'stack' }, h('div', { class: 'faint' }, 'Reading…'));
      ctx.data.note = h('div');
      clear(ctx.el,
        h('div', { class: 'row', style: { marginBottom: '12px' } },
          h('div', { class: 'grow' }, h('h1', null, 'Scripts'), h('div', { class: 'muted' }, 'Dev servers, builds, tests and Make targets of every package in the folder. Output goes to the log below.')),
          search),
        ctx.data.note, ctx.data.list);
    },
    async refresh(ctx) {
      ctx.data.result = await api.get('/api/tasks', { project: ctx.project.id });
      if (ctx.alive) draw(ctx);
    },
  });

  function draw(ctx) {
    const data = ctx.data.result;
    if (!data) return;
    clear(ctx.data.note, data.light_mode ? h('div', { class: 'faint small', style: { marginBottom: '10px' } }, 'Memory saver is on: scripts run at a lower priority' + (navigator.platform.startsWith('Linux') ? ' with a memory cap' : '') + ', so the laptop stays usable. Setup turns it off.') : null);
    const filter = ctx.data.filter;
    const groups = data.groups.map((g) => ({ ...g, tasks: g.tasks.filter((t) => !filter || t.name.toLowerCase().includes(filter) || String(t.command).toLowerCase().includes(filter) || g.title.toLowerCase().includes(filter)) }))
      .filter((g) => g.tasks.length);
    if (!groups.length) { clear(ctx.data.list, h('div', { class: 'empty' }, filter ? 'No script matches.' : 'No scripts found.')); return; }
    clear(ctx.data.list, groups.map((g) => {
      const t = table({
        key: (r) => r.name, cls: 'compact',
        columns: [
          { key: 'lamp', title: '', width: '18px', render: (r) => lamp(r.running ? 'green' : r.exit ? 'red' : '', r.running ? 'running' : r.exit ? `ended with exit code ${r.exit}` : '') },
          { key: 'name', title: 'Script', render: (r) => h('span', null, h('b', { class: 'mono' }, r.name),
            r.risk ? h('span', { class: 'tag amber', style: { marginLeft: '6px' }, title: `It says “${r.risk}”: it asks before it runs` }, 'changes data') : null) },
          { key: 'command', title: g.kind === 'make' ? 'What it does' : 'Command', render: (r) => h('span', { class: 'mono small muted', title: r.command, style: { display: 'inline-block', maxWidth: '560px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', verticalAlign: 'bottom' } }, r.command) },
          { key: 'actions', title: '', cls: 'actions', render: (r) => [
            r.url ? button(r.url.replace(/^https?:\/\//, ''), () => api.post('/api/open', { kind: 'url', target: r.url }), { icon: 'external', small: true }) : null,
            r.running || r.exit !== null ? button(null, () => DP.logs.follow(r.key, true), { icon: 'logs', small: true, title: 'Show its output' }) : null,
            r.running
              ? button('Stop', () => run('/api/tasks/stop', { group: g.id, name: r.name }), { icon: 'stop', small: true, kind: 'danger' })
              : button('Run', async () => {
                if (r.risk && !(await DP.confirm(`“${r.name}” may change or delete data (it says “${r.risk}”).` + (r.recipe ? `\n\n${r.recipe}` : `\n\n${r.command}`) + '\n\nRun it?', { title: 'This script changes data', ok: 'Run it', danger: true }))) return;
                await run('/api/tasks/run', { group: g.id, name: r.name, confirmed: !!r.risk });
              }, { icon: 'play', small: true, disabled: !g.tool_found }),
          ] },
        ],
        rows: g.tasks,
      });
      const c = card(h('div', { class: 'row grow' }, h('h2', null, g.title), h('span', { class: 'faint mono small' }, g.rel),
        g.tool ? h('span', { class: `tag ${g.tool_found ? '' : 'red'}`, title: g.tool_found ? '' : `${g.tool} is not installed: the Setup page says how to get it` }, g.tool_found ? g.tool : `${g.tool} missing`) : null,
        (g.labels || []).map((l) => h('span', { class: 'tag accent' }, l)), h('div', { class: 'grow' }),
        button(null, () => api.post('/api/open', { kind: 'terminal', target: g.dir }), { icon: 'terminal', small: true, kind: 'ghost', title: 'Terminal in this folder' })), t.el);
      c.body.classList.add('flush');
      return c;
    }));
  }
})();
