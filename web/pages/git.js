/* Git: every repo of the folder at a glance, fetch and fast-forward pull only. */
'use strict';

(() => {
  const { h, clear, button, api, run, table, fmt, modal, toast } = DP;

  async function showChanges(project, repo) {
    const data = await api.get('/api/git/changes', { project: project.id, dir: repo.dir });
    const block = (title, text) => [h('h3', { style: { marginTop: '10px' } }, title), h('pre', { class: 'cell-view' }, text.trim() || '(nothing)')];
    await modal({ title: `${repo.rel === '.' ? project.name : repo.rel} · ${repo.branch}`, wide: true,
      body: h('div', null, block('Status', data.status), block('Changed lines (against the last commit)', data.diffstat), block('Last commits', data.log)) });
  }

  DP.page({
    key: 'git', title: 'Git', icon: 'git', interval: 15000,
    render(ctx) {
      ctx.data.table = table({
        key: (r) => r.dir,
        columns: [
          { key: 'rel', title: 'Repo', render: (r) => h('b', { class: 'mono' }, r.rel === '.' ? ctx.project.name : r.rel) },
          { key: 'branch', title: 'Branch', render: (r) => r.error ? h('span', { class: 'tag red', title: r.error }, 'error') : h('span', null, h('span', { class: 'mono' }, r.branch),
            r.upstream ? null : h('span', { class: 'tag', style: { marginLeft: '6px' }, title: 'No upstream branch: pull and push need one' }, 'local only')) },
          { key: 'sync', title: 'Remote', render: (r) => r.upstream ? h('span', { class: 'mono small', title: `${r.upstream}\n${r.remote || ''}` },
            r.ahead || r.behind ? [r.ahead ? h('span', { class: 'tag amber' }, `↑ ${r.ahead} to push`) : null, ' ', r.behind ? h('span', { class: 'tag accent' }, `↓ ${r.behind} to pull`) : null] : h('span', { class: 'muted' }, 'up to date')) : '' },
          { key: 'changes', title: 'Changes', render: (r) => {
            const parts = [];
            if (r.conflicts) parts.push(h('span', { class: 'tag red' }, `${r.conflicts} conflicts`));
            if (r.staged) parts.push(h('span', { class: 'tag green' }, `${r.staged} staged`));
            if (r.changed) parts.push(h('span', { class: 'tag amber' }, `${r.changed} changed`));
            if (r.untracked) parts.push(h('span', { class: 'tag' }, `${r.untracked} new`));
            if (r.stashes) parts.push(h('span', { class: 'tag', title: 'git stash list' }, `${r.stashes} stashed`));
            return parts.length ? h('div', { class: 'row' }, parts) : h('span', { class: 'muted small' }, 'clean');
          } },
          { key: 'last', title: 'Last commit', render: (r) => r.last ? h('div', { class: 'small', style: { maxWidth: '380px', overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }, title: `${r.last.hash} ${r.last.subject}` },
            h('span', { class: 'mono faint' }, r.last.hash), ' ', r.last.subject, h('div', { class: 'faint' }, `${r.last.author} · ${fmt.ago(r.last.when)}`)) : '' },
          { key: 'actions', title: '', cls: 'actions', render: (r) => [
            button(null, () => showChanges(ctx.project, r), { icon: 'logs', small: true, title: 'Status, changed lines and last commits' }),
            button('Fetch', () => run('/api/git/action', { dir: r.dir, action: 'fetch' }), { small: true, disabled: !r.upstream }),
            button('Pull', () => run('/api/git/action', { dir: r.dir, action: 'pull' }), { small: true, disabled: !r.upstream || !r.behind, title: 'git pull --ff-only: never merges or rewrites, stops if the branches went apart' }),
            button(null, () => api.post('/api/open', { kind: 'editor', target: r.dir }), { icon: 'external', small: true, title: 'Open in the editor' }),
            button(null, () => api.post('/api/open', { kind: 'terminal', target: r.dir }), { icon: 'terminal', small: true, title: 'Terminal here' }),
          ] },
        ],
        empty: 'Reading…',
      });
      clear(ctx.el, h('h1', null, 'Git'), h('p', { class: 'sub' }, 'Every repo in the folder. Only safe actions here: fetch and a fast-forward pull.'),
        h('div', { class: 'card' }, h('div', { class: 'body flush' }, ctx.data.table.el)));
    },
    async refresh(ctx) {
      const data = await api.get('/api/git', { project: ctx.project.id });
      if (!ctx.alive) return;
      ctx.data.table.setEmpty('No git repos in this folder.');
      ctx.data.table.update(data.repos);
    },
  });
})();
