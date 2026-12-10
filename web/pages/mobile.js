/* Phone & emulator: Android phones and emulators over adb (no Android Studio), Metro, the debug build, the project's
   own phone scripts, iPhones and the iOS Simulator (macOS), and the tools behind all of it. */
'use strict';

(() => {
  const { h, clear, button, card, lamp, api, run, confirm, ask, modal, toast, fmt } = DP;

  const KIND = { usb: 'USB', wifi: 'Wi-Fi', emulator: 'Emulator' };

  function tag(text, cls) { return h('span', { class: `tag ${cls || ''}` }, text); }

  function tunnelState(device, wanted) {
    const have = device.tunnels || [];
    const ports = wanted.map((p) => p.port);
    if (!ports.length) return ['', 'no ports to tunnel'];
    const on = ports.filter((p) => have.includes(p));
    if (on.length === ports.length) return ['green', `tunnels ${on.join(', ')}`];
    if (on.length) return ['amber', `tunnels ${on.join(', ')} of ${ports.join(', ')}`];
    return ['red', 'no tunnels'];
  }

  async function showScreenshot(device) {
    const data = await api.post('/api/mobile/screenshot', { project: DP.state.project.id, serial: device.serial });
    await modal({
      title: `${device.model || device.serial}: screen`,
      body: h('div', { style: { textAlign: 'center' } }, h('img', { src: data.image, style: { maxWidth: '100%', maxHeight: '70vh', borderRadius: '8px', border: '1px solid var(--line)' } })),
      buttons: [
        { label: 'Close', value: null },
        { label: 'Save to Pictures', kind: 'primary', value: null, check: async () => { await run('/api/mobile/screenshot', { serial: device.serial, save: true, name: device.model || device.serial }, { refresh: false }); return true; } },
      ],
    });
  }

  async function installApk(device, apks) {
    const input = h('input', { type: 'text', style: { width: '100%' }, placeholder: '/path/to/app.apk', value: apks.length ? apks[0].path : '' });
    const list = apks.length ? h('div', { class: 'folder-list' }, apks.map((a) => h('div', { onclick: () => { input.value = a.path; } },
      h('span', { class: 'mono small' }, a.name), h('span', { class: 'tag' }, `${fmt.bytes(a.size)} · ${fmt.ago(a.modified)}`)))) : h('div', { class: 'muted small' }, 'No APK built in this folder yet: Build & install makes one, or paste a path.');
    const path = await modal({
      title: `Install an APK on ${device.model || device.serial}`,
      body: h('div', { class: 'stack' }, list, input),
      buttons: [{ label: 'Cancel', value: null }, { label: 'Install', kind: 'primary', value: () => input.value.trim() }],
    });
    if (path) await run('/api/mobile/install', { serial: device.serial, path });
  }

  function deviceBlock(ctx, d, data) {
    const ready = d.state === 'device';
    const booting = ready && d.kind === 'emulator' && !d.booted;
    const color = !ready ? (d.state === 'offline' ? 'red' : 'amber') : booting ? 'amber' : 'green';
    const [tColor, tText] = ready ? tunnelState(d, data.tunnel_ports) : ['', ''];
    const app = d.app;
    const wanted = data.app_id;
    const hasRn = data.metro.framework === 'expo' || data.metro.framework === 'react-native';
    const on = (key) => d.jobs && d.jobs[key] && d.jobs[key].running;
    const title = d.kind === 'emulator' ? (d.avd ? d.avd.replace(/_/g, ' ') : d.model || d.serial) : (d.model || d.serial);
    const info = h('div', { class: 'grow' },
      h('div', { class: 'row' }, lamp(color, d.state, booting), h('b', null, title), tag(KIND[d.kind] || d.kind),
        d.android ? tag(`Android ${d.android}`) : null, d.battery !== null && d.battery !== undefined && d.kind !== 'emulator' ? tag(`battery ${d.battery}%`) : null,
        h('span', { class: 'faint mono small' }, d.serial)),
      !ready ? h('div', { class: 'note warn small', style: { marginTop: '6px' } }, `${d.state}: ${d.hint || 'not ready'}`) : null,
      booting ? h('div', { class: 'muted small', style: { marginTop: '4px' } }, 'Booting… the buttons work once Android is up.') : null,
      ready && !booting ? h('div', { class: 'row small', style: { marginTop: '4px' } },
        lamp(tColor), h('span', null, tText),
        wanted ? [h('span', { class: 'faint' }, '·'), lamp(app && app.running ? 'green' : app && app.installed ? '' : 'amber'),
          h('span', null, `${wanted}: ${app && app.running ? 'open' : app && app.installed ? 'installed, closed' : 'not installed'}`)] : null) : null);
    const buttons = ready && !booting ? h('div', { class: 'row', style: { marginTop: '8px' } },
      tColor === 'green'
        ? button('Tunnels off', () => run('/api/mobile/tunnels', { serial: d.serial, on: false }), { small: true, icon: 'ports', title: 'adb reverse --remove' })
        : button('Tunnels on', () => run('/api/mobile/tunnels', { serial: d.serial, on: true }), { small: true, icon: 'ports', kind: 'primary',
          disabled: !data.tunnel_ports.length, title: `The device reaches ${data.tunnel_ports.map((p) => p.port).join(', ')} as its own localhost` }),
      wanted ? button('Open app', () => run('/api/mobile/app', { serial: d.serial, action: 'open', app: ctx.data.app }), { small: true, icon: 'play', disabled: app && !app.installed }) : null,
      wanted && app && app.running ? button('Stop app', () => run('/api/mobile/app', { serial: d.serial, action: 'stop', app: ctx.data.app }), { small: true, icon: 'stop' }) : null,
      button('Screen', () => run('/api/mobile/screen', { serial: d.serial, mode: 'mirror' }), { small: true, icon: 'screen', disabled: on('screen'),
        title: 'The device screen in a window on this computer (scrcpy): mouse = finger, right click = Back' }),
      wanted && d.kind !== 'emulator' && Number(d.sdk) >= 29 ? button('App screen', () => run('/api/mobile/screen', { serial: d.serial, mode: 'app', app: ctx.data.app }),
        { small: true, icon: 'mobile', disabled: on('app_screen'), title: 'The app alone on a second, virtual screen of the phone; the phone stays free' }) : null,
      button(null, () => showScreenshot(d), { small: true, icon: 'camera', title: 'Screenshot' }),
      button(on('logcat') ? 'Logcat (on)' : 'Logcat', () => run('/api/mobile/logcat', { serial: d.serial, app: ctx.data.app }, { refresh: false }), { small: true, icon: 'logs',
        title: hasRn ? 'JS log and crashes of the React Native app, below' : 'The app\'s log, below' }),
      hasRn ? button('Dev menu', () => run('/api/mobile/app', { serial: d.serial, action: 'devmenu' }, { refresh: false }), { small: true, title: 'React Native developer menu (Reload…), like shaking the phone' }) : null,
      button('Install APK…', () => installApk(d, data.apks), { small: true, disabled: on('install') }),
      data.apps.some((a) => ['expo', 'react-native', 'android'].includes(a.framework))
        ? button('Build & install', async () => {
          if (await confirm('Builds the debug app with Gradle and installs it on this device. The first build takes several minutes and a few GB of memory; The memory saver caps it.', { title: 'Build & install', ok: 'Build' }))
            await run('/api/mobile/build', { serial: d.serial, app: ctx.data.app });
        }, { small: true, disabled: on('build') }) : null,
      d.kind === 'usb' ? button('Use over Wi-Fi', () => run('/api/mobile/wifi', { serial: d.serial, action: 'connect' }), { small: true, title: 'adb over Wi-Fi: after this the cable can go (same network)' }) : null,
      d.kind === 'wifi' ? button('Disconnect Wi-Fi', () => run('/api/mobile/wifi', { serial: d.serial, action: 'disconnect' }), { small: true }) : null,
      d.kind === 'emulator' && d.avd ? button('Stop emulator', () => run('/api/mobile/emulator', { name: d.avd, action: 'stop' }), { small: true, kind: 'danger', icon: 'stop' }) : null) : null;
    return h('div', { style: { padding: '10px 12px', borderBottom: '1px solid var(--line)' } }, h('div', { class: 'row nowrap' }, info), buttons);
  }

  function scriptsCard(data) {
    const o = data.overrides;
    if (o.builtin) {
      const ready = data.android.devices.filter((d) => d.state === 'device');
      const metro = data.metro.running || (data.metro.job && data.metro.job.running);
      const tunnelsOn = ready.some((d) => (d.tunnels || []).length);
      return card(h('div', { class: 'row grow' }, h('h2', null, 'Connect phone'), h('span', { class: 'muted small' }, 'tunnels, Metro and the app in one click'), h('div', { class: 'grow' }),
        button('Connect phone', () => run('/api/mobile/connect', { action: 'connect' }), { small: true, kind: 'primary', icon: 'play', disabled: ready.length !== 1,
          title: ready.length === 1 ? '' : (ready.length ? 'More than one device: use the buttons on its row' : 'Plug the phone in first') }),
        button('Disconnect phone', () => run('/api/mobile/connect', { action: 'disconnect' }), { small: true, icon: 'stop', disabled: !metro && !tunnelsOn })),
      h('div', { class: 'muted small' }, ready.length ? 'Puts the tunnels on, starts Metro (memory saver) and opens the app once Metro answers. Disconnect closes the app, removes the tunnels and stops Metro; the containers keep running.'
        : 'Plug the phone in, unlock it and allow USB debugging; then Connect phone.') ,
      o.needs_service ? h('div', { class: 'faint small' }, `Needs the ${o.needs_service} container running (Containers → Start all).`) : null);
    }
    if (!o.connect && !o.disconnect) return null;
    const connecting = o.connect_job && o.connect_job.running;
    return card(h('div', { class: 'row grow' }, h('h2', null, 'This project\'s phone scripts'), h('span', { class: 'muted small' }, 'from .edt.json (mobile.connect / mobile.disconnect)'), h('div', { class: 'grow' }),
      o.connect ? button(connecting ? 'Connected (script running)' : 'Connect phone', () => run('/api/mobile/connect', { action: 'connect' }), { small: true, kind: 'primary', icon: 'play', disabled: connecting }) : null,
      o.disconnect ? button('Disconnect phone', () => run('/api/mobile/connect', { action: 'disconnect' }), { small: true, icon: 'stop', disabled: o.disconnect_job && o.disconnect_job.running }) : null),
    h('div', { class: 'muted small' }, 'The project\'s own way to connect a phone (tunnels, Metro, opening the app). Its output shows in the log below.'));
  }

  function devicesCard(ctx, data) {
    const list = data.android.devices;
    const c = card(h('div', { class: 'row grow' }, h('h2', null, 'Phones and emulators'), h('span', { class: 'muted small' }, `${list.length} connected`),
      data.tunnel_ports.length ? h('span', { class: 'faint small', title: 'Set "tunnels" under "mobile" in .edt.json to change them' },
        `tunnels: ${data.tunnel_ports.map((p) => p.port + (p.label ? ` ${p.label}` : '')).join(', ')}`) : null),
    !data.android.adb ? h('div', { class: 'note warn', style: { margin: '10px 12px' } }, 'adb is not installed: see Tools below.') : null,
    data.android.error && data.android.adb ? h('div', { class: 'note warn', style: { margin: '10px 12px' } }, data.android.error) : null,
    list.length ? list.map((d) => deviceBlock(ctx, d, data))
      : h('div', { class: 'empty' }, 'No phone or emulator. Plug in an Android phone with USB debugging on (Settings → Developer options), or start an emulator below.'));
    c.body.classList.add('flush');
    return c;
  }

  function metroCard(ctx, data) {
    const rn = data.apps.filter((a) => a.framework === 'expo' || a.framework === 'react-native');
    const flutter = data.apps.filter((a) => a.framework === 'flutter');
    if (!data.apps.length) return null;
    const m = data.metro;
    const job = m.job && m.job.running;
    const picker = data.apps.length > 1 ? h('select', { onchange: (e) => { ctx.data.app = e.target.value; ctx.data.last = null; DP.refreshNow(); } },
      data.apps.map((a) => h('option', { value: a.rel, selected: a.rel === data.app }, `${a.name} (${a.framework}, ${a.rel})`))) : null;
    return card(h('div', { class: 'row grow' }, h('h2', null, rn.length ? 'Metro (JS for the app)' : 'App'), picker, h('div', { class: 'grow' }),
      rn.length ? [lamp(m.running ? 'green' : job ? 'amber' : '', null, job && !m.running), h('span', { class: 'small' }, m.running ? 'running on 8081' : job ? 'starting…' : 'stopped'),
        job || m.running
          ? button('Stop Metro', () => run('/api/mobile/metro', { action: 'stop' }), { small: true, icon: 'stop', disabled: !job, title: job ? '' : 'Started outside the app' })
          : button('Start Metro', () => run('/api/mobile/metro', { action: 'start', app: ctx.data.app }), { small: true, icon: 'play', kind: 'primary' })] : null),
    h('div', { class: 'muted small' },
      rn.length ? (data.light_mode ? 'Memory saver: 4 workers, a memory cap and a lower priority; the cache stays between restarts. ' : '')
        + 'With the tunnels on, the app on the device loads its JS from here; press Reload in the dev menu after a change it misses.' : '',
      flutter.length ? ' Flutter: run `flutter run` in the app folder (Scripts or a terminal); devices and emulators here are the same ones Flutter sees.' : '',
      data.app_id ? h('div', { class: 'faint', style: { marginTop: '4px' } }, `App id: ${data.app_id}`) : h('div', { class: 'note warn', style: { marginTop: '6px' } },
        'No Android app id found: set "app_id" under "mobile" in .edt.json to open and stop the app from here.')));
  }

  /** Asks the server how much memory is free right now; below about 5 GB the user confirms with the numbers. */
  async function startEmulator(a, extra = {}) {
    const project = DP.state.project.id;
    const check = await api.post('/api/mobile/emulator', { project, action: 'check', name: a.name });
    if (check.warn && !(await confirm(check.text, { title: `Start ${a.display}?`, ok: 'Start anyway' }))) return;
    await run('/api/mobile/emulator', { action: 'start', name: a.name, confirm_memory: true, ...extra });
  }

  async function newEmulator(data) {
    const images = data.emulators.images;
    if (!images.length) { toast(`No system image installed. Install a light one (${data.emulators.recommended_package}) with the command-line tools (Tools below).`, 'error'); return; }
    const name = h('input', { type: 'text', value: 'Light_Phone', style: { width: '100%' } });
    const label = (i) => i.label + (i.light ? ' · recommended, light' : '') + (i.notes.length ? ` · ${i.notes.join(', ')}` : '');
    const image = h('select', { style: { width: '100%' } }, images.map((i) => h('option', { value: i.dir }, label(i))));
    const hasLight = images.some((i) => i.light);
    const advice = h('div', { class: hasLight ? 'muted small' : 'note warn small' }, hasLight
      ? 'Light images (Android 14–15, Google APIs without the Play Store, this computer\'s CPU type) run in 2 GB. Newer and Play Store images take more.'
      : ['None of the installed images is a light one: newer images (Android 16+) run with 4 GB whatever you pick below. A light one is ',
        h('span', { class: 'mono' }, data.emulators.recommended_package),
        data.emulators.sdkmanager ? [' ', button('Install it', () => run('/api/mobile/tools', { action: 'install', package: data.emulators.recommended_package }), { small: true })]
          : ' (install the command-line tools first, in Tools).']);
    const screen = h('select', { style: { width: '100%' } }, Object.entries(data.emulators.screens).map(([k, s]) => h('option', { value: k, selected: k === 'light' }, s.label)));
    const ram = h('select', { style: { width: '100%' } }, [1536, 2048, 3072, 4096].map((r) => h('option', { value: r, selected: r === 2048 }, `${r} MB`)));
    const ok = await modal({
      title: 'New emulator (no Android Studio)',
      body: h('div', { class: 'kv', style: { alignItems: 'center', gap: '10px 14px' } },
        h('span', null, 'Name'), name, h('span', null, 'System image'), image, h('span'), advice, h('span', null, 'Screen'), screen, h('span', null, 'Memory'), ram,
        h('span'), h('div', { class: 'muted small' }, `Written straight into ${data.emulators.avd_home}, like avdmanager does. 2 CPU cores, 6 GB of storage, no camera or sound.`)),
      buttons: [{ label: 'Cancel', value: false }, { label: 'Make it', kind: 'primary', value: true }],
    });
    if (ok) await run('/api/mobile/emulator', { action: 'create', name: name.value.trim(), image: image.value, screen: screen.value, ram: Number(ram.value) });
  }

  function emulatorsCard(ctx, data) {
    const e = data.emulators;
    const accel = data.tools.find((t) => t.key === 'hypervisor');
    const rows = e.avds.map((a) => {
      const status = a.serial ? (a.booted ? ['green', `running · ${a.serial}`] : ['amber', 'booting…']) : a.job ? ['amber', 'starting…'] : ['', 'off'];
      const raised = a.ram_used && a.ram && a.ram_used > Math.min(a.ram, data.light_mode ? 2048 : a.ram);
      const notes = (a.memory_notes || []).length ? a.memory_notes
        : raised ? [`Runs with ${a.ram_used} MB: this Android image raises the memory it is given (learned at an earlier start).`] : [];
      return [h('tr', null,
        h('td', null, lamp(status[0], null, status[0] === 'amber')),
        h('td', null, h('b', null, a.display), h('div', { class: 'faint mono small' }, a.name)),
        h('td', null, a.api ? `API ${a.api}` : '', a.tag ? h('div', { class: 'faint small' }, a.tag) : null),
        h('td', { class: 'num' }, a.ram ? `${a.ram} MB` : '', raised ? h('div', { class: 'small', style: { color: 'var(--amber)' } }, `runs with ${a.ram_used} MB`) : null),
        h('td', null, a.screen),
        h('td', { class: 'small' }, status[1]),
        h('td', { class: 'actions' },
          a.running
            ? button('Stop', () => run('/api/mobile/emulator', { action: 'stop', name: a.name }), { small: true, icon: 'stop', kind: 'danger' })
            : [button('Start', () => startEmulator(a), { small: true, icon: 'play', kind: 'primary', disabled: !e.emulator,
              title: data.light_mode ? 'Light: at most 2048 MB, 2 cores, no sound, a memory cap; quick boot from its last state' : 'Quick boot from its last state' }),
            button('Cold boot', () => startEmulator(a, { cold: true }), { small: true, kind: 'ghost', disabled: !e.emulator, title: 'Start fresh, ignoring the saved state' }),
            button(null, async () => {
              const typed = await ask({ title: `Wipe ${a.display}?`, label: `Everything installed and saved on this emulator is deleted. Type its name (${a.name}) to wipe and start it.`, ok: 'Wipe and start' });
              if (typed) await startEmulator(a, { wipe: true, confirm: typed.trim() });
            }, { small: true, kind: 'ghost', icon: 'restart', title: 'Wipe data and start', disabled: !e.emulator }),
            button(null, async () => {
              const typed = await ask({ title: `Delete ${a.display}?`, label: `The emulator and its data are deleted for good. Type its name (${a.name}) to delete it.`, ok: 'Delete' });
              if (typed) await run('/api/mobile/emulator', { action: 'delete', name: a.name, confirm: typed.trim() });
            }, { small: true, kind: 'ghost', icon: 'trash', title: 'Delete this emulator' })])),
      notes.length ? h('tr', null, h('td'), h('td', { colspan: 6 }, h('div', { class: 'note warn small' }, notes.join(' ')))) : null];
    });
    const c = card(h('div', { class: 'row grow' }, h('h2', null, 'Emulators'), h('span', { class: 'muted small' }, 'run next to the phone, no Android Studio'), h('div', { class: 'grow' }),
      accel ? h('span', { class: 'small', title: accel.detail }, lamp(accel.ok ? 'green' : 'amber'), ' ', accel.ok ? 'acceleration ok' : 'no acceleration') : null,
      button('New emulator…', () => newEmulator(data), { small: true, icon: 'plus', disabled: !e.images.length })),
    !e.emulator ? h('div', { class: 'note warn', style: { margin: '10px 12px' } }, 'The emulator is not installed: download the command-line tools (Tools), then install "emulator" and a system image.') : null,
    accel && !accel.ok ? h('div', { class: 'note warn', style: { margin: '10px 12px' } }, accel.hint || accel.detail) : null,
    e.avds.length ? h('div', { class: 'table-wrap' }, h('table', { class: 'grid compact' },
      h('thead', null, h('tr', null, ['', 'Emulator', 'Android', 'Memory', 'Screen', 'State', ''].map((t) => h('th', null, t)))), h('tbody', null, rows)))
      : h('div', { class: 'empty' }, e.images.length ? 'No emulator yet: New emulator… makes one from an installed system image.' : 'No emulator and no system image yet (see Tools).'),
    data.light_mode ? h('div', { class: 'faint small', style: { padding: '8px 12px' } }, 'Memory saver: an emulator gets at most 2 GB, 2 cores, no sound, a lower priority and a memory cap, so the laptop slows down instead of freezing.') : null);
    c.body.classList.add('flush');
    return c;
  }

  function iosCard(ctx, data) {
    const s = data.ios;
    const pieces = [];
    if (s.mac) {
      const req = s.requirements || [];
      if (req.length) {
        pieces.push(h('div', { class: 'checks' }, req.map((r) => [lamp(r.ok ? 'green' : 'amber'), h('span', null, r.name),
          h('span', { class: `small ${r.ok ? 'faint mono' : 'muted'}` }, r.ok ? (r.detail || 'ok') : r.hint)])));
      }
      if (!s.xcode.ok) pieces.push(h('div', { class: 'note warn' }, s.xcode.detail));
      else {
        const building = (udid) => s.build_jobs && s.build_jobs[udid] && s.build_jobs[udid].running;
        const buildButton = (udid, target) => s.framework ? button(building(udid) ? 'Building…' : 'Build & run', () => run('/api/mobile/ios', { action: 'build', udid, target, app: ctx.data.app }),
          { small: true, kind: 'primary', icon: 'play', disabled: building(udid), title: 'Builds the app on this Mac and opens it there (first build: several minutes)' }) : null;
        const phones = s.devices || [];
        pieces.push(h('div', null, h('b', null, 'iPhones: '), phones.length ? null : h('span', { class: 'muted small' }, 'none paired. Plug the iPhone in, unlock it, tap Trust; Developer Mode must be on.')));
        phones.forEach((d) => pieces.push(h('div', { class: 'row' }, lamp(d.hint ? 'amber' : 'green'), h('span', null, `${d.name}${d.ios ? ` (iOS ${d.ios})` : ''}`),
          d.connection ? tag(d.connection === 'localNetwork' ? 'Wi-Fi' : d.connection) : null,
          d.hint ? h('span', { class: 'muted small' }, d.hint) : buildButton(d.udid, 'device'))));
        const sims = s.simulators || [];
        pieces.push(h('div', { class: 'row' }, h('span', { class: 'muted small grow' }, 'Simulators run from here; Xcode stays closed.'),
          button('Open Simulator', () => run('/api/mobile/ios', { action: 'open-simulator' }), { small: true, icon: 'external' })));
        pieces.push(sims.length ? h('div', { class: 'table-wrap' }, h('table', { class: 'grid compact' },
          h('thead', null, h('tr', null, ['', 'Simulator', 'iOS', ''].map((t) => h('th', null, t)))),
          h('tbody', null, sims.slice(0, 40).map((x) => h('tr', null,
            h('td', null, lamp(x.booted ? 'green' : '')), h('td', null, x.name), h('td', null, x.runtime),
            h('td', { class: 'actions' }, x.booted ? [
              button('Open URL…', async () => {
                const url = await ask({ title: 'Open a URL in the simulator', label: 'Expo: exp://127.0.0.1:8081 opens the app from this computer\'s Metro.', value: 'exp://127.0.0.1:8081' });
                if (url) await run('/api/mobile/ios', { action: 'openurl', udid: x.udid, url });
              }, { small: true }),
              button('Install .app…', async () => {
                const path = await ask({ title: 'Install a simulator build', label: 'The path of a .app folder built for the simulator.', placeholder: '/path/to/MyApp.app' });
                if (path) await run('/api/mobile/ios', { action: 'install', udid: x.udid, path });
              }, { small: true, kind: 'ghost' }),
              button(null, async () => {
                const shot = await api.post('/api/mobile/ios', { project: DP.state.project.id, action: 'screenshot', udid: x.udid });
                await modal({ title: x.name, body: h('div', { style: { textAlign: 'center' } }, h('img', { src: shot.image, style: { maxWidth: '100%', maxHeight: '70vh' } })) });
              }, { small: true, kind: 'ghost', icon: 'camera', title: 'Screenshot' }),
              buildButton(x.udid, 'simulator'),
              button('Shut down', () => run('/api/mobile/ios', { action: 'shutdown', udid: x.udid }), { small: true, kind: 'danger' })]
              : button('Boot', () => run('/api/mobile/ios', { action: 'boot', udid: x.udid }), { small: true, icon: 'play', kind: 'primary' }))))))) : h('div', { class: 'muted' }, 'No simulator: add one in Xcode\'s Devices window once, or with xcrun simctl create.'));
      }
    } else {
      pieces.push(h('div', { class: 'note' }, 'The iOS Simulator exists only on macOS (Apple ships it inside Xcode). Here a real iPhone works: its screen on the desktop with UxPlay, its log over USB, and an Expo / React Native app loading its JS from this computer over Wi-Fi. The iOS app itself is built on a Mac or in the cloud (EAS Build).'));
      const phones = s.iphones || [];
      pieces.push(h('div', { class: 'row' }, h('b', null, 'iPhone on USB:'),
        !s.idevice ? h('span', { class: 'muted small' }, `not detectable yet: ${s.idevice_hint}`)
          : phones.length ? phones.map((p) => h('span', { class: 'row' }, lamp(p.trusted ? 'green' : 'amber'), `${p.name}${p.ios ? ` (iOS ${p.ios})` : ''}`,
            p.hint ? h('span', { class: 'muted small' }, p.hint) : button(p.syslog_job && p.syslog_job.running ? 'Log (on)' : 'Log', () => run('/api/mobile/ios', { action: 'syslog', udid: p.udid }, { refresh: false }), { small: true, icon: 'logs' })))
            : h('span', { class: 'muted small' }, 'none plugged in')));
      pieces.push(h('div', { class: 'row' }, h('b', null, 'iPhone screen here:'),
        s.uxplay ? button(s.mirror_job && s.mirror_job.running ? 'Receiver running' : 'Start receiver', () => run('/api/mobile/ios', { action: 'mirror' }),
          { small: true, icon: 'screen', disabled: s.mirror_job && s.mirror_job.running, title: `UxPlay: then on the iPhone Control Centre → Screen Mirroring → ${s.receiver}` })
          : h('span', { class: 'muted small' }, s.uxplay_hint)));
    }
    if ((s.metro_urls || []).length) {
      pieces.push(h('div', { class: 'small' }, h('b', null, 'On an iPhone over Wi-Fi: '), 'Expo Go or the dev build opens ',
        h('span', { class: 'mono' }, s.metro_urls[0]), h('span', { class: 'muted' }, ` (this computer is ${s.lan_ip}). iPhones have no USB tunnels, so the app's API address must be this computer's ${s.lan_ip}, not localhost.`)));
    }
    return card(h('div', { class: 'row grow' }, h('h2', null, 'iPhone & iOS Simulator'), s.bundle ? h('span', { class: 'faint mono small' }, s.bundle) : null), h('div', { class: 'stack' }, pieces));
  }

  function toolsCard(data) {
    const sdkmanager = data.emulators.sdkmanager;
    const action = (t) => {
      if (!t.action) return null;
      if (t.action === 'get-cmdline-tools') {
        return button(t.action_label, async () => {
          if (await confirm('Downloads Google\'s Android SDK command-line tools (sdkmanager, avdmanager, about 150 MB) into the SDK folder, checked against Google\'s own checksum. Using them means accepting the Android SDK License (developer.android.com/studio/terms).', { title: 'Android command-line tools', ok: 'Download' }))
            await run('/api/mobile/tools', { action: t.action });
        }, { small: true });
      }
      return button(t.action_label, () => run('/api/mobile/tools', { action: t.action }), { small: true, title: 'The official release, its SHA-256 checked' });
    };
    const grid = h('div', { class: 'checks' }, data.tools.map((t) => [
      lamp(t.ok ? 'green' : 'amber'), h('span', null, t.name),
      h('div', { class: 'row nowrap' }, h('span', { class: `small ${t.ok ? 'faint mono' : 'muted'} grow`, style: { overflow: 'hidden', textOverflow: 'ellipsis' }, title: t.detail || t.hint || '' }, t.ok ? (t.detail || 'ok') : (t.hint || 'missing')), action(t)),
    ]));
    const pkg = h('input', { type: 'text', value: data.emulators.recommended_package, style: { flex: 1, minWidth: '260px' }, class: 'mono',
      title: 'A light system image is suggested: Android 15, Google APIs, no Play Store' });
    return card(h('div', { class: 'row grow' }, h('h2', null, 'Tools'), h('span', { class: 'muted small' }, 'what this page uses, and where to get what is missing'), h('div', { class: 'grow' }),
      button(null, async () => { await api.get('/api/mobile/tools', { project: DP.state.project.id }); DP.refreshNow(); }, { small: true, kind: 'ghost', icon: 'refresh', title: 'Check again' })),
    grid,
    sdkmanager ? h('div', { class: 'row', style: { marginTop: '12px' } }, h('span', { class: 'small' }, 'SDK package:'), pkg,
      button('Install', () => run('/api/mobile/tools', { action: 'install', package: pkg.value.trim() }), { small: true, title: 'sdkmanager --install (a system image, emulator, platform-tools…)' }),
      button('Licenses', () => run('/api/mobile/tools', { action: 'licenses' }, { refresh: false }), { small: true, kind: 'ghost', title: 'Read and accept the SDK licenses in a terminal' })) : null);
  }

  function draw(ctx, data) {
    clear(ctx.data.body, scriptsCard(data), devicesCard(ctx, data), metroCard(ctx, data), emulatorsCard(ctx, data), iosCard(ctx, data), toolsCard(data));
  }

  DP.page({
    key: 'mobile', title: 'Phone & emulator', icon: 'mobile', interval: 4000,
    render(ctx) {
      ctx.data.body = h('div', { class: 'stack' }, h('div', { class: 'faint' }, 'Looking for phones and emulators…'));
      clear(ctx.el,
        h('div', { style: { marginBottom: '12px' } }, h('h1', null, 'Phone & emulator'),
          h('div', { class: 'muted' }, 'Android phones and emulators through adb, without Android Studio; iPhones and the iOS Simulator as far as this system allows.')),
        ctx.data.body);
    },
    async refresh(ctx) {
      const data = await api.get('/api/mobile', { project: ctx.project.id, app: ctx.data.app });
      const text = JSON.stringify(data);
      // Redraw only when something changed, so buttons don't flicker under the mouse every few seconds.
      if (text === ctx.data.last) return;
      ctx.data.last = text;
      if (!ctx.data.app) ctx.data.app = data.app;
      draw(ctx, data);
    },
  });
})();
