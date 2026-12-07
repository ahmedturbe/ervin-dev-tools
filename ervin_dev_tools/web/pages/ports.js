/* Ports: what listens on this computer and whose it is. */
'use strict';

(() => {
  const { h, clear, button, api, table } = DP;

  DP.page({
    key: 'ports', title: 'Ports', icon: 'ports', interval: 5000,
    render(ctx) {
      ctx.data.filter = '';
      ctx.data.table = table({
        key: (r) => r.port, sortable: true,
        columns: [
          { key: 'port', title: 'Port', render: (r) => h('b', { class: 'mono' }, r.port), cls: 'num' },
          { key: 'known', title: 'Usually', render: (r) => h('span', { class: 'muted small' }, r.known) },
          { key: 'container', title: 'Container', render: (r) => r.container ? h('span', { class: 'tag accent' }, r.container) : '' },
          { key: 'process', title: 'Process', render: (r) => r.process ? h('span', { class: 'mono small' }, r.process, r.pid ? h('span', { class: 'faint' }, ` · ${r.pid}`) : null) : h('span', { class: 'faint small', title: 'Another user\'s process (root or a service): its name is hidden' }, '—') },
          { key: 'addresses', title: 'Reachable from', render: (r) => r.local_only ? h('span', { class: 'tag' }, 'this computer') : h('span', { class: 'tag amber', title: r.addresses.join(', ') }, 'the network too') },
          { key: 'actions', title: '', cls: 'actions', sort: false, render: (r) => button(null, () => api.post('/api/open', { kind: 'url', target: `http://localhost:${r.port}` }), { icon: 'external', small: true, title: `Open http://localhost:${r.port}` }) },
        ],
        empty: 'Reading…',
      });
      clear(ctx.el,
        h('div', { class: 'row', style: { marginBottom: '12px' } },
          h('div', { class: 'grow' }, h('h1', null, 'Ports'), h('div', { class: 'muted' }, 'Everything listening on this computer, for “port already in use”. Read only: the panel doesn\'t stop processes it didn\'t start.')),
          h('input', { type: 'search', placeholder: 'Filter: 8081, node, postgres…', style: { width: '230px' }, oninput: (e) => { ctx.data.filter = e.target.value.toLowerCase(); draw(ctx); } })),
        h('div', { class: 'card' }, h('div', { class: 'body flush' }, ctx.data.table.el)));
    },
    async refresh(ctx) {
      ctx.data.result = await api.get('/api/ports');
      if (ctx.alive) draw(ctx);
    },
  });

  function draw(ctx) {
    const f = ctx.data.filter;
    const rows = (ctx.data.result ? ctx.data.result.ports : []).filter((r) => !f || [r.port, r.known, r.container, r.process].join(' ').toLowerCase().includes(f));
    ctx.data.table.setEmpty(f ? 'No port matches.' : 'Nothing is listening.');
    ctx.data.table.update(rows);
  }
})();
