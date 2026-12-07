/* Docker: the engine, every container, images, volumes and networks of this computer (not only this project's).
   What keeps data safe is checked again in the server: in-use volumes, images and networks, running containers
   and the engine's own networks are never removed, and nothing gets -f or -v. */
'use strict';

(() => {
  const { h, clear, button, card, lamp, api, run, confirm, modal, table, toast, fmt } = DP;
  const TABS = [['containers', 'Containers'], ['images', 'Images'], ['volumes', 'Volumes'], ['networks', 'Networks']];
  const STORE = 'edt.docker';
  // Icons the shell has no name for.
  const MORE_ICONS = {
    inspect: '<path d="M8 4c-2 0-3 1-3 3v2c0 1.5-1 3-2 3 1 0 2 1.5 2 3v2c0 2 1 3 3 3M16 4c2 0 3 1 3 3v2c0 1.5 1 3 2 3-1 0-2 1.5-2 3v2c0 2-1 3-3 3"/>',
    backup: '<path d="M12 4v11M7 10l5 5 5-5M5 20h14"/>',
    restore: '<path d="M12 20V9M7 14l5-5 5 5M5 4h14"/>',
  };

  function svg(paths, size) {
    const span = document.createElement('span');
    span.innerHTML = `<svg width="${size}" height="${size}" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round">${paths}</svg>`;
    return span.firstChild;
  }

  function btn(label, onclick, opts = {}) {
    const extra = opts.icon && MORE_ICONS[opts.icon];
    const el = button(label, onclick, { ...opts, icon: extra ? 'plugin' : opts.icon });
    if (extra) el.replaceChild(svg(extra, opts.small ? 14 : 15), el.firstChild);
    return el;
  }

  function saved() { try { return JSON.parse(localStorage.getItem(STORE) || '{}'); } catch (_) { return {}; } }
  function remember(values) { try { localStorage.setItem(STORE, JSON.stringify({ ...saved(), ...values })); } catch (_) { /* private mode */ } }

  const params = (ctx, extra) => ({ project: ctx.project.id, ...extra });
  const openUrl = (url) => api.post('/api/open', { kind: 'url', target: url });
  const when = (seconds) => seconds ? h('span', { class: 'small muted', title: new Date(seconds * 1000).toLocaleString() }, fmt.ago(seconds)) : '';
  const names = (list, none = '—') => list && list.length ? h('span', { class: 'small', title: list.join('\n') }, list.length > 3 ? `${list.slice(0, 3).join(', ')} +${list.length - 3}` : list.join(', ')) : h('span', { class: 'faint' }, none);

  /** Redraw only when the answer changed, so inputs keep their focus and nothing flickers. */
  function changed(ctx, part, data) {
    const sig = JSON.stringify(data);
    if (ctx.data.sig[part] === sig) return false;
    ctx.data.sig[part] = sig;
    return true;
  }

  async function act(ctx, path, body, opts) {
    const result = await run(path, body, opts);
    ctx.data.fresh = true;
    return result;
  }

  // Engine --------------------------------------------------------------------------------------------------------

  function engineControls(ctx, e) {
    const c = e.control || {};
    const engineRun = async (body, question) => {
      if (question && !(await confirm(question, { ok: body.action === 'stop' ? 'Stop' : 'Start', danger: body.action === 'stop' }))) return;
      await act(ctx, '/api/docker/engine', body);
      ctx.data.forceEngine = true;
    };
    if (c.kind === 'colima') {
      if (c.running) {
        return [button('Stop Colima', () => engineRun({ action: 'stop' }, 'Stop Colima? Every container stops with it. Volumes and images stay; containers with a restart policy start again with Colima.'), { icon: 'stop', small: true, kind: 'danger' })];
      }
      const f = ctx.data.colima || (ctx.data.colima = {
        cpu: h('input', { type: 'number', min: 1, max: c.cpus || 16, value: c.settings.cpu, class: 'dk-num', title: 'CPUs for the Colima VM' }),
        memory: h('input', { type: 'number', min: 1, value: c.settings.memory, class: 'dk-num', title: 'Memory for the Colima VM, in GB' }),
        disk: h('input', { type: 'number', min: 10, value: c.settings.disk, class: 'dk-num', title: 'Disk for the Colima VM, in GB (it can grow, not shrink)' }),
      });
      return [h('label', { class: 'small muted' }, 'CPUs ', f.cpu), h('label', { class: 'small muted' }, 'Memory GB ', f.memory), h('label', { class: 'small muted' }, 'Disk GB ', f.disk),
        button('Start Colima', () => engineRun({ action: 'start', cpu: f.cpu.value, memory: f.memory.value, disk: f.disk.value }), { icon: 'play', small: true, kind: 'primary' })];
    }
    if (c.kind === 'podman-machine') {
      return [c.running
        ? button('Stop the Podman machine', () => engineRun({ action: 'stop' }, 'Stop the Podman machine? Every container stops with it. Volumes and images stay.'), { icon: 'stop', small: true, kind: 'danger' })
        : button('Start the Podman machine', () => engineRun({ action: 'start' }), { icon: 'play', small: true, kind: 'primary' })];
    }
    if (c.kind === 'systemd' || c.kind === 'wsl') {
      return [button(c.kind === 'wsl' ? 'Start Docker in WSL' : 'Start Docker', () => engineRun({ action: 'start' }), { icon: 'terminal', small: true, kind: 'primary', title: `Opens a terminal running: ${c.command}. Type your password there.` })];
    }
    if (c.kind === 'systemd-user') return [button('Start Docker', () => engineRun({ action: 'start' }), { icon: 'play', small: true, kind: 'primary', title: c.command })];
    return [];
  }

  function drawEngine(ctx, e) {
    const disk = e.disk || [];
    const title = h('div', { class: 'row grow' }, lamp(e.ok ? 'green' : 'red'), h('h2', null, 'Engine'),
      e.ok ? null : h('span', { class: 'muted' }, e.name ? `${e.name}: not answering` : 'none found'),
      h('div', { class: 'grow' }), engineControls(ctx, e));
    const c = card(title,
      !e.ok ? h('div', { class: 'note error', style: { marginBottom: '10px' } }, h('div', null, e.detail), e.hint ? h('div', { style: { marginTop: '6px' } }, e.hint) : null) : null,
      (e.control || {}).kind === 'systemd' && !e.ok ? h('div', { class: 'note', style: { marginBottom: '10px' } }, 'Start Docker opens a terminal running ', h('code', null, e.control.command), ': type your password there. The panel never runs sudo itself.') : null,
      e.ok ? h('div', { class: 'dk-engine' },
        h('div', { class: 'kv' },
          h('div', null, 'Engine'), h('div', null, e.name),
          h('div', null, 'Server'), h('div', { class: 'mono' }, e.server || '?'),
          h('div', null, 'Compose'), h('div', { class: 'mono' }, e.compose || h('span', { class: 'faint' }, 'not found')),
          e.context ? [h('div', null, 'Context'), h('div', { class: 'mono' }, e.context)] : null),
        disk.length ? h('table', { class: 'grid compact dk-disk' },
          h('thead', null, h('tr', null, ['Disk use', 'Count', 'In use', 'Size', 'Reclaimable'].map((t) => h('th', null, t)))),
          h('tbody', null, disk.map((d) => h('tr', null, h('td', null, d.type), h('td', { class: 'num' }, d.total), h('td', { class: 'num' }, d.active),
            h('td', { class: 'num' }, d.size), h('td', { class: 'num muted' }, d.reclaimable))))) : null) : null);
    clear(ctx.data.engineEl, c);
  }

  // Containers ----------------------------------------------------------------------------------------------------

  function stateOf(r) {
    if (r.state === 'running') return r.health === 'unhealthy' ? ['amber', r.status] : ['green', r.status];
    if (['restarting', 'paused', 'created', 'removing'].includes(r.state)) return ['amber', r.status || r.state];
    const code = /Exited \((\d+)\)/.exec(r.status || '');
    if (r.state === 'dead' || (code && code[1] !== '0' && code[1] !== '137' && code[1] !== '143')) return ['red', r.status || r.state];
    return ['', r.status || r.state];
  }

  function ports(r) {
    return (r.ports || []).map((p) => {
      const tip = `${p.host_ip || '0.0.0.0'}:${p.published} → ${p.target}/${p.protocol}`;
      if (!p.published) return h('span', { class: 'mono small faint', style: { marginRight: '8px' }, title: `${p.target}/${p.protocol}, not published on this computer` }, p.target);
      return r.state === 'running' && p.protocol === 'tcp'
        ? h('a', { href: '#', class: 'mono small', style: { marginRight: '8px' }, title: `Open http://localhost:${p.published} (${tip})`, onclick: (e) => { e.preventDefault(); openUrl(`http://localhost:${p.published}`); } }, p.published)
        : h('span', { class: 'mono small muted', style: { marginRight: '8px' }, title: tip }, p.published);
    });
  }

  async function inspect(ctx, r) {
    const data = await api.get('/api/docker/container/inspect', params(ctx, { id: r.id }));
    await modal({
      title: `Inspect ${data.name}`, wide: true,
      body: h('div', null,
        h('div', { class: 'small muted', style: { marginBottom: '8px' } }, 'Values of variables whose name holds PASS, SECRET, TOKEN, KEY or PWD, and passwords in URLs, are hidden.'),
        h('pre', { class: 'cell-view dk-json' }, JSON.stringify(data.data, null, 2))),
      buttons: [{ label: 'Close', value: null }],
    });
  }

  function containerColumns(ctx) {
    const post = (action, r) => act(ctx, '/api/docker/container', { action, id: r.id });
    return [
      { key: 'lamp', title: '', render: (r) => lamp(stateOf(r)[0]), width: '18px' },
      { key: 'name', title: 'Name', render: (r) => h('div', null, h('b', null, r.name), r.service && r.service !== r.name ? h('span', { class: 'tag accent', style: { marginLeft: '6px' } }, r.service) : null,
        h('div', { class: 'faint mono small', title: r.id }, r.short)) },
      { key: 'image', title: 'Image', render: (r) => h('span', { class: 'mono small muted' }, r.image) },
      { key: 'status', title: 'State', render: (r) => h('span', { class: 'small' }, stateOf(r)[1]) },
      { key: 'ports', title: 'Ports', render: ports },
      { key: 'created', title: 'Created', render: (r) => when(r.created) },
      { key: 'actions', title: '', cls: 'actions', render: (r) => {
        const active = ['running', 'restarting', 'paused'].includes(r.state);
        return [
          r.state === 'running'
            ? button(null, () => post('stop', r), { icon: 'stop', small: true, title: 'Stop' })
            : button(null, () => post('start', r), { icon: 'play', small: true, title: 'Start' }),
          button(null, () => post('restart', r), { icon: 'restart', small: true, title: 'Restart', disabled: r.state !== 'running' }),
          button(null, () => act(ctx, '/api/docker/container/logs', { id: r.id }, { refresh: false }), { icon: 'logs', small: true, title: 'Follow its log below' }),
          button(null, () => act(ctx, '/api/docker/container/shell', { id: r.id }, { refresh: false }), { icon: 'terminal', small: true, title: 'A shell inside it, in a terminal window', disabled: r.state !== 'running' }),
          btn(null, () => inspect(ctx, r), { icon: 'inspect', small: true, title: 'Inspect (secret values hidden)' }),
          button(null, async () => {
            if (await confirm(`Remove the container ${r.name}? Its volumes stay, so data in them is kept.${r.project ? `\n\nIt belongs to the Compose project ${r.project}: its "up" makes it again.` : ''}`, { ok: 'Remove', danger: true }))
              await post('remove', r);
          }, { icon: 'trash', small: true, kind: 'ghost', title: active ? 'Stop it first: only stopped containers can be removed' : 'Remove (its volumes stay)', disabled: active }),
        ];
      } },
    ];
  }

  function drawContainers(ctx, data) {
    const d = ctx.data;
    const f = (d.filter || '').toLowerCase();
    const groups = data.groups.map((g) => ({ ...g, containers: g.containers.filter((r) => (!d.onlyRunning || r.state === 'running')
      && (!f || [r.name, r.image, r.project, r.service, r.short].join(' ').toLowerCase().includes(f))) })).filter((g) => g.containers.length);
    const cards = groups.map((g) => {
      let entry = d.groupTables.get(g.title);
      if (!entry) {
        entry = { table: table({ key: (r) => r.id, cls: 'compact', columns: containerColumns(ctx), empty: 'No containers.' }), head: h('div', { class: 'row grow' }) };
        entry.card = card(entry.head, entry.table.el);
        entry.card.body.classList.add('flush');
        d.groupTables.set(g.title, entry);
      }
      const total = g.containers.length;
      clear(entry.head, lamp(g.running === 0 ? '' : g.running === total ? 'green' : 'amber'), h('h2', null, g.title),
        g.compose ? h('span', { class: 'tag' }, 'Compose') : null,
        g.dir ? h('span', { class: 'faint mono small', title: g.dir, style: { overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap', minWidth: 0, maxWidth: '50%' } }, g.dir) : null,
        h('div', { class: 'grow' }), h('span', { class: 'small muted' }, `${g.running} of ${total} running`));
      entry.table.update(g.containers);
      return entry.card;
    });
    clear(d.listEl,
      data.error ? h('div', { class: 'note warn' }, data.error) : null,
      h('div', { class: 'small muted' }, `${data.count} containers, ${data.running} running.`),
      cards.length ? h('div', { class: 'stack' }, cards) : h('div', { class: 'empty' }, data.count ? 'No container matches.' : 'No containers on this computer.'));
  }

  // Images --------------------------------------------------------------------------------------------------------

  async function pruneDangling(ctx) {
    const found = await api.get('/api/docker/images/dangling', params(ctx));
    if (!found.count) { toast('There are no unused dangling images.', 'ok'); return; }
    if (await confirm(`Remove ${found.count} unused dangling image${found.count === 1 ? '' : 's'} (${found.size_text})?\n\nThey have no name (<none>) and no container, running or stopped, uses them. Named images stay.`, { ok: 'Remove', danger: true }))
      await act(ctx, '/api/docker/images/prune', {});
  }

  function imageTable(ctx) {
    return table({
      key: (r) => r.key, cls: 'compact', sortable: true, empty: 'No images.',
      columns: [
        { key: 'name', title: 'Repository:tag', render: (r) => r.dangling ? h('span', { class: 'faint mono small' }, '<none>') : h('b', { class: 'mono small' }, r.name) },
        { key: 'short', title: 'ID', render: (r) => h('span', { class: 'mono small muted', title: r.id }, r.short) },
        { key: 'size', title: 'Size', render: (r) => r.size_text, cls: 'num' },
        { key: 'created', title: 'Created', render: (r) => when(r.created) },
        { key: 'containers', title: 'Used by', render: (r) => names(r.used_by, 'no container') },
        { key: 'actions', title: '', cls: 'actions', sort: false, render: (r) => button(null, async () => {
          if (await confirm(`Remove the image ${r.name || r.short}? No container uses it; it can be pulled or built again.`, { ok: 'Remove', danger: true }))
            await act(ctx, '/api/docker/image/remove', { id: r.id, name: r.name });
        }, { icon: 'trash', small: true, kind: 'ghost', disabled: r.containers > 0, title: r.containers ? `Used by ${r.used_by.join(', ')}: remove those containers first` : 'Remove this image' }) },
      ],
    });
  }

  function drawImages(ctx, data) {
    const d = ctx.data;
    const f = (d.filter || '').toLowerCase();
    d.imageTable.update(data.images.filter((r) => !f || [r.name, r.short].join(' ').toLowerCase().includes(f)));
    clear(d.listEl,
      data.error ? h('div', { class: 'note warn' }, data.error) : null,
      h('div', { class: 'row dk-toolbar' },
        d.pullInput, button('Pull', async () => {
          const name = d.pullInput.value.trim();
          if (!name) { d.pullInput.focus(); return; }
          await act(ctx, '/api/docker/image/pull', { name });
        }, { small: true, kind: 'primary', title: 'Download the image (shows in the log below)' }),
        h('div', { class: 'grow' }),
        h('span', { class: 'small muted' }, `${data.images.length} images`),
        button('Remove unused dangling images', () => pruneDangling(ctx), { icon: 'trash', small: true, title: 'image prune: only <none> images no container uses' })),
      h('div', { class: 'card' }, h('div', { class: 'body flush' }, d.imageTable.el)));
  }

  // Volumes -------------------------------------------------------------------------------------------------------

  async function removeVolume(ctx, r) {
    const input = h('input', { type: 'text', placeholder: r.name, style: { width: '100%' }, autocomplete: 'off', spellcheck: 'false' });
    const typed = await modal({
      title: `Remove the volume ${r.name}?`,
      body: h('div', { class: 'stack' },
        h('div', null, 'This deletes the data in it for good. Databases keep their data in volumes; back it up first if you are not sure.'),
        r.project ? h('div', { class: 'note warn' }, `It belongs to the Compose project ${r.project}.`) : null,
        h('div', { class: 'muted' }, 'Type the volume name to confirm:', h('div', { class: 'mono', style: { marginTop: '4px', userSelect: 'all' } }, r.name)), input),
      buttons: [{ label: 'Cancel', value: null }, {
        label: 'Remove volume', kind: 'danger', value: () => input.value,
        check: async () => { if (input.value === r.name) return true; toast('Type the volume name exactly.', 'error'); input.focus(); return false; },
      }],
      onOpen: () => input.focus(),
    });
    if (typed === r.name) await act(ctx, '/api/docker/volume/remove', { name: r.name, confirm: typed });
  }

  function restoreName(file) {
    return `${file.replace(/\.(tar\.gz|tgz)$/i, '').replace(/-\d{8}-\d{6}$/, '')}-restored`;
  }

  async function restoreVolume(ctx) {
    const folder = ctx.data.folderInput.value.trim();
    const found = await api.get('/api/docker/backups', params(ctx, { folder }));
    const path = h('input', { type: 'text', value: found.files.length ? found.files[0].path : '', placeholder: 'Path of a .tar.gz backup', style: { width: '100%' } });
    const name = h('input', { type: 'text', value: found.files.length ? restoreName(found.files[0].name) : '', placeholder: 'new-volume-name', style: { width: '100%' }, spellcheck: 'false' });
    const pick = found.files.length ? h('select', { style: { width: '100%' }, onchange: (e) => {
      const file = found.files.find((f) => f.path === e.target.value);
      path.value = file.path; name.value = restoreName(file.name);
    } }, found.files.map((f) => h('option', { value: f.path }, `${f.name}  ·  ${f.size_text}  ·  ${new Date(f.modified * 1000).toLocaleString()}`))) : h('div', { class: 'faint small' }, `No backups in ${found.folder} yet.`);
    const result = await modal({
      title: 'Restore a backup into a new volume',
      body: h('div', { class: 'stack' },
        h('div', { class: 'muted' }, 'The backup is unpacked into a volume that does not exist yet. An existing volume is never overwritten.'),
        h('div', null, h('div', { class: 'small muted' }, `Backups in ${found.folder}`), pick),
        h('div', null, h('div', { class: 'small muted' }, 'Backup file'), path),
        h('div', null, h('div', { class: 'small muted' }, 'New volume name'), name)),
      buttons: [{ label: 'Cancel', value: null }, { label: 'Restore', kind: 'primary', value: () => ({ file: path.value.trim(), name: name.value.trim() }) }],
    });
    if (result) await act(ctx, '/api/docker/volume/restore', result);
  }

  function volumeTable(ctx) {
    return table({
      key: (r) => r.name, cls: 'compact', sortable: true, empty: 'No volumes.',
      columns: [
        { key: 'name', title: 'Name', render: (r) => h('div', null, h('b', { class: 'mono small', title: r.name }, r.name.length > 40 ? `${r.name.slice(0, 12)}…` : r.name), r.anonymous ? h('span', { class: 'tag', style: { marginLeft: '6px' } }, 'anonymous') : null) },
        { key: 'project', title: 'Project', render: (r) => r.project ? h('span', { class: 'tag accent' }, r.project) : '' },
        { key: 'driver', title: 'Driver', render: (r) => h('span', { class: 'small muted' }, r.driver) },
        { key: 'size', title: 'Size', render: (r) => r.size_text || h('span', { class: 'faint' }, '?'), cls: 'num' },
        { key: 'used', title: 'Used by', render: (r) => names(r.used_by, 'no container') },
        { key: 'actions', title: '', cls: 'actions', sort: false, render: (r) => [
          btn(null, () => act(ctx, '/api/docker/volume/backup', { name: r.name, folder: ctx.data.folderInput.value.trim() }), { icon: 'backup', small: true, title: 'Back up to a .tar.gz in the backup folder' }),
          button(null, () => removeVolume(ctx, r), { icon: 'trash', small: true, kind: 'ghost', disabled: r.used_by.length > 0,
            title: r.used_by.length ? `Used by ${r.used_by.join(', ')}: remove those containers first` : 'Remove (you type its name to confirm)' }),
        ] },
      ],
    });
  }

  function drawVolumes(ctx, data) {
    const d = ctx.data;
    const f = (d.filter || '').toLowerCase();
    if (!d.folderInput.value) d.folderInput.value = saved().folder || data.backup_folder;
    d.volumeTable.update(data.volumes.map((r) => ({ ...r, used: r.used_by.length })).filter((r) => !f || [r.name, r.project].join(' ').toLowerCase().includes(f)));
    clear(d.listEl,
      data.error ? h('div', { class: 'note warn' }, data.error) : null,
      h('div', { class: 'row dk-toolbar' },
        h('span', { class: 'small muted' }, 'Backups go to'), d.folderInput,
        button(null, () => api.post('/api/open', { kind: 'folder', target: d.folderInput.value.trim() }).catch(() => toast('The folder is made with the first backup.', 'info')), { icon: 'folder', small: true, kind: 'ghost', title: 'Open the folder' }),
        btn('Restore a backup…', () => restoreVolume(ctx), { icon: 'restore', small: true }),
        h('div', { class: 'grow' }), h('span', { class: 'small muted' }, `${data.volumes.length} volumes`)),
      h('div', { class: 'card' }, h('div', { class: 'body flush' }, d.volumeTable.el)));
  }

  // Networks ------------------------------------------------------------------------------------------------------

  function networkTable(ctx) {
    return table({
      key: (r) => r.name, cls: 'compact', sortable: true, empty: 'No networks.',
      columns: [
        { key: 'name', title: 'Name', render: (r) => h('div', null, h('b', { class: 'mono small' }, r.name), r.default ? h('span', { class: 'tag', style: { marginLeft: '6px' } }, 'the engine\'s own') : null) },
        { key: 'driver', title: 'Driver', render: (r) => h('span', { class: 'small muted' }, r.driver) },
        { key: 'scope', title: 'Scope', render: (r) => h('span', { class: 'small muted' }, r.scope) },
        { key: 'project', title: 'Project', render: (r) => r.project ? h('span', { class: 'tag accent' }, r.project) : '' },
        { key: 'count', title: 'Containers', render: (r) => names(r.containers, 'none') },
        { key: 'actions', title: '', cls: 'actions', sort: false, render: (r) => button(null, async () => {
          if (await confirm(`Remove the network ${r.name}? No container is on it. Compose makes its networks again on "up".`, { ok: 'Remove', danger: true }))
            await act(ctx, '/api/docker/network/remove', { name: r.name });
        }, { icon: 'trash', small: true, kind: 'ghost', disabled: r.default || r.containers.length > 0,
          title: r.default ? 'The engine\'s own network: it stays' : r.containers.length ? `Containers on it: ${r.containers.join(', ')}` : 'Remove this network' }) },
      ],
    });
  }

  function drawNetworks(ctx, data) {
    const d = ctx.data;
    const f = (d.filter || '').toLowerCase();
    d.networkTable.update(data.networks.map((r) => ({ ...r, count: r.containers.length })).filter((r) => !f || [r.name, r.project, r.driver].join(' ').toLowerCase().includes(f)));
    clear(d.listEl,
      data.error ? h('div', { class: 'note warn' }, data.error) : null,
      h('div', { class: 'card' }, h('div', { class: 'body flush' }, d.networkTable.el)));
  }

  const DRAW = { containers: drawContainers, images: drawImages, volumes: drawVolumes, networks: drawNetworks };

  // Page ----------------------------------------------------------------------------------------------------------

  function drawTabs(ctx) {
    const d = ctx.data;
    clear(d.tabsEl, TABS.map(([key, title]) => h('a', { class: d.tab === key ? 'on' : '', onclick: () => {
      if (d.tab === key) return;
      d.tab = key; d.sig.list = null; remember({ tab: key });
      clear(d.listEl, h('div', { class: 'faint' }, 'Asking the engine…'));
      drawTabs(ctx); DP.refreshNow();
    } }, title)));
  }

  DP.page({
    key: 'docker', title: 'Docker', icon: 'docker', interval: 5000,
    render(ctx) {
      const d = ctx.data;
      const start = saved();
      d.tab = TABS.some(([key]) => key === start.tab) ? start.tab : 'containers';
      d.sig = {};
      d.filter = '';
      d.onlyRunning = !!start.onlyRunning;
      d.groupTables = new Map();
      d.imageTable = imageTable(ctx);
      d.volumeTable = volumeTable(ctx);
      d.networkTable = networkTable(ctx);
      d.pullInput = h('input', { type: 'text', placeholder: 'Image to pull, e.g. postgres:17', style: { width: '260px' }, spellcheck: 'false',
        onkeydown: (e) => { if (e.key === 'Enter') e.target.parentNode.querySelector('.btn.primary').click(); } });
      d.folderInput = h('input', { type: 'text', style: { width: '320px' }, spellcheck: 'false', onchange: (e) => remember({ folder: e.target.value.trim() }) });
      d.engineEl = h('div', null, h('div', { class: 'faint' }, 'Asking the engine…'));
      d.tabsEl = h('div', { class: 'tabs', style: { flex: 1, marginBottom: 0, borderBottom: 0 } });
      d.listEl = h('div', { class: 'stack' });
      clear(ctx.el,
        h('div', { class: 'row', style: { marginBottom: '12px' } },
          h('div', { class: 'grow' }, h('h1', null, 'Docker'),
            h('div', { class: 'muted' }, 'Every container, image, volume and network on this computer, not only this project\'s. Nothing in use is removed, and a volume only after you type its name.'))),
        d.engineEl,
        h('div', { class: 'row nowrap dk-tabbar' }, d.tabsEl,
          h('label', { class: 'check small dk-running', title: 'Containers tab: hide stopped containers' },
            h('input', { type: 'checkbox', checked: d.onlyRunning, onchange: (e) => { d.onlyRunning = e.target.checked; remember({ onlyRunning: d.onlyRunning }); d.sig.list = null; DP.refreshNow(); } }), 'Only running'),
          h('input', { type: 'search', placeholder: 'Filter', style: { width: '200px' }, oninput: (e) => { d.filter = e.target.value; d.sig.list = null; if (d.last && d.last.tab === d.tab) DRAW[d.tab](ctx, d.last.data); } })),
        d.listEl);
      drawTabs(ctx);
    },
    async refresh(ctx) {
      const d = ctx.data;
      const tab = d.tab;
      const fresh = d.fresh ? 1 : undefined;
      const [engine, data] = await Promise.all([
        api.get('/api/docker/engine', params(ctx, { refresh: d.forceEngine ? 1 : undefined })),
        api.get(`/api/docker/${tab}`, params(ctx, { fresh })),
      ]);
      d.forceEngine = false; d.fresh = false;
      if (!ctx.alive) return;
      if (changed(ctx, 'engine', engine)) drawEngine(ctx, engine);
      if (tab !== d.tab) return;
      d.last = { tab, data };
      if (!engine.ok) {
        if (changed(ctx, 'list', { off: true, tab })) clear(d.listEl, h('div', { class: 'empty' }, 'Nothing to list while the engine is not answering.'));
        return;
      }
      if (changed(ctx, 'list', { tab, data })) DRAW[tab](ctx, data);
    },
  });
})();
