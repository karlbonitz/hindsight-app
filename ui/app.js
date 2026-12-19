'use strict';
// The Hindsight app window. It only talks to the Hindsight program on this computer (127.0.0.1),
// with the key the program opened it with.

const params = new URLSearchParams(location.hash.slice(1));
if (params.get('key')) sessionStorage.setItem('hsKey', params.get('key'));
const KEY = sessionStorage.getItem('hsKey') || '';
let page = params.get('page') || sessionStorage.getItem('hsPage') || 'overview';
history.replaceState(null, '', '/');

let status = null;
let rendered = false;
let handingOver = false; // installed: waiting for the installed copy to take over
let uninstalled = false;

// ---------------------------------------------------------------------------
// Helpers

const $ = (sel, root = document) => root.querySelector(sel);
const onMac = () => !!status && status.os === 'darwin';
// Where to start Hindsight again, in this system's words.
const startItFrom = () => (onMac() ? 'your Applications folder' : 'the Start menu');

function el(tag, attrs, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') node.className = v;
    else if (k === 'text') node.textContent = v;
    else if (k.startsWith('on')) node.addEventListener(k.slice(2), v);
    else node.setAttribute(k, v === true ? '' : v);
  }
  for (const c of children.flat(Infinity)) {
    if (c == null || c === false) continue;
    node.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return node;
}

class ApiError extends Error {
  constructor(message, status) { super(message); this.status = status; }
}

async function api(path, body) {
  const res = await fetch(path, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { 'X-Hindsight-Key': KEY, ...(body === undefined ? {} : { 'Content-Type': 'application/json' }) },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const type = res.headers.get('Content-Type') || '';
  const data = type.includes('json') ? await res.json() : await res.text();
  if (!res.ok) throw new ApiError((data && data.error) || `Hindsight answered ${res.status}`, res.status);
  return data;
}

const num = (n) => (n ?? 0).toLocaleString();

function ago(iso) {
  if (!iso) return 'never';
  const s = (Date.now() - new Date(iso).getTime()) / 1000;
  if (s < 60) return 'just now';
  if (s < 3600) return `${Math.floor(s / 60)} min ago`;
  if (s < 48 * 3600) return `${Math.floor(s / 3600)} h ago`;
  return new Date(iso).toLocaleDateString();
}

function duration(secs) {
  if (secs == null) return '';
  secs = Math.round(secs);
  if (secs < 60) return `${secs}s`;
  const m = Math.floor(secs / 60);
  if (m < 60) return `${m}:${String(secs % 60).padStart(2, '0')}`;
  return `${Math.floor(m / 60)}h ${String(m % 60).padStart(2, '0')}m`;
}

let toastTimer;
function toast(message, bad) {
  let t = $('#toast');
  if (!t) {
    t = el('div', { id: 'toast' });
    document.body.append(t);
  }
  t.className = 'toast' + (bad ? ' bad' : '');
  t.textContent = message;
  t.classList.remove('hidden');
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => t.classList.add('hidden'), bad ? 6000 : 3000);
}

// Runs an action from a button: the button is disabled meanwhile, and errors become a toast.
async function act(button, fn) {
  if (button) button.disabled = true;
  try {
    return await fn();
  } catch (e) {
    toast(e.message, true);
  } finally {
    if (button) button.disabled = false;
  }
}

function button(label, onclick, cls = 'btn') {
  const b = el('button', { class: cls, type: 'button' }, label);
  b.addEventListener('click', () => onclick(b));
  return b;
}

function toggle(name, help, onChange) {
  const input = el('input', { type: 'checkbox' });
  input.addEventListener('change', async () => {
    input.dataset.busy = '1';
    input.disabled = true;
    try {
      await onChange(input.checked);
    } catch (e) {
      input.checked = !input.checked;
      toast(e.message, true);
    } finally {
      input.disabled = false;
      delete input.dataset.busy;
    }
  });
  const row = el('div', { class: 'setting' },
    el('div', { class: 'text' }, el('div', { class: 'name' }, name), el('div', { class: 'help' }, help)),
    el('label', { class: 'switch' }, input, el('span')));
  row.input = input;
  row.set = (on) => { if (!input.dataset.busy) input.checked = !!on; };
  return row;
}

function tile(id, label) {
  return el('div', { class: 'tile' },
    el('div', { class: 'label' }, label),
    el('div', { class: 'value', id: id + '-v' }, '—'),
    el('div', { class: 'sub', id: id + '-s' }));
}

function setTile(id, value, sub) {
  const v = $('#' + id + '-v');
  if (!v) return;
  if (v.textContent !== String(value)) {
    if (v.textContent !== '—') {
      v.classList.remove('flash');
      void v.offsetWidth; // restart the animation
      v.classList.add('flash');
    }
    v.textContent = value;
  }
  $('#' + id + '-s').textContent = sub || '';
}

function pathList(items) {
  return el('ul', { class: 'paths' }, items.map((p) =>
    el('li', {}, el('div', { class: 'p mono' }, p.path), el('div', { class: 'muted' }, p.why || p.what))));
}

function jsonBlock(value) {
  return el('pre', { class: 'json mono' }, JSON.stringify(value, null, 2));
}

// A "Show the exact data" toggle that reveals a JSON block.
function revealJSON(label, value) {
  const wrap = el('div');
  let open = false;
  const b = button(label, () => {
    open = !open;
    wrap.replaceChildren(open ? jsonBlock(value) : '');
    b.textContent = open ? 'Hide the exact data' : label;
  }, 'link');
  return el('div', {}, b, wrap);
}

// ---------------------------------------------------------------------------
// Pages

const pages = {};

function go(name) {
  if (status && status.setup) name = 'install';
  if (!pages[name] || (name === 'install' && status && !status.setup)) name = 'overview';
  page = name;
  rendered = true;
  sessionStorage.setItem('hsPage', name);
  for (const b of document.querySelectorAll('nav button')) b.classList.toggle('active', b.dataset.page === name);
  const main = $('#main');
  main.replaceChildren();
  main.scrollTop = 0;
  pages[name].render(main);
  if (status) update();
}

function pillState(s) {
  if (s.setup) return ['Not installed yet', ''];
  if (s.busy) return ['Syncing...', 'busy'];
  if (s.error) return ['Problem', 'bad'];
  if (s.paused) return ['Paused', 'paused'];
  if (!s.folders.length) return ['No WoW folder', 'bad'];
  return ['Up to date', 'ok'];
}

function update() {
  const [text, cls] = pillState(status);
  const pill = $('#pill');
  pill.textContent = text;
  pill.className = 'pill ' + cls;
  if (pages[page].update) pages[page].update(status);
}

// ----- Overview

let feedLast = null; // the newest activity line shown

pages.overview = {
  render(main) {
    feedLast = null;
    main.append(
      el('h2', {}, 'Overview'),
      el('p', { class: 'lead' }, 'Hindsight shares the quests you finish with every Hindsight player, without names, and brings back what everyone\'s quests looked like. It works by itself after you log out or type /reload in game; this window shows what it\'s doing.'),
      el('div', { id: 'ov-banner' }),
      el('div', { class: 'tiles' },
        tile('ov-total', 'Records shared'), tile('ov-last', 'Last upload'),
        tile('ov-crowd', 'Crowd data'), tile('ov-folders', 'WoW folders')),
      el('div', { id: 'ov-stats' }),
      el('div', { class: 'row', id: 'ov-actions' },
        button('Sync now', (b) => act(b, async () => { await api('/api/sync', { what: 'all' }); toast('Syncing...'); }), 'btn primary'),
        button('See what will be sent', () => go('sync'))),
      el('h3', {}, 'Activity'),
      el('div', { class: 'card' }, el('ul', { class: 'feed', id: 'ov-feed' })),
    );
    $('#ov-actions').classList.add('spaced');
  },
  update(s) {
    const banner = $('#ov-banner');
    banner.replaceChildren();
    const missing = s.folders.filter((f) => !f.addon);
    if (s.error) {
      const detail = el('div', { class: 'mono faint hidden' }, s.errorDetail || '');
      banner.append(el('div', { class: 'banner bad' }, s.error, ' ',
        s.errorDetail && s.errorDetail !== s.error ? button('Details', () => detail.classList.toggle('hidden'), 'link') : '', detail));
    }
    if (!s.folders.length) {
      banner.append(el('div', { class: 'banner warn' }, 'Hindsight hasn\'t found WoW Forever on this computer. ',
        button('Add your WoW folder', () => go('folders'), 'link')));
    } else if (missing.length === s.folders.length) {
      banner.append(el('div', { class: 'banner warn' }, 'The Hindsight addon isn\'t installed in your WoW folder yet. ',
        button('Get it from the website', () => api('/api/open', { what: 'website' }), 'link')));
    }
    if (!s.sharing) {
      banner.append(el('div', { class: 'banner info' }, 'Sharing is off: nothing is uploaded from this computer. Crowd data still comes down. ',
        button('Change', () => go('settings'), 'link')));
    }
    if (s.paused) {
      banner.append(el('div', { class: 'banner warn' }, 'Automatic syncing is paused. ',
        button('Resume', () => act(null, async () => { await api('/api/settings', { paused: false }); toast('Syncing resumed'); }), 'link')));
    }

    // Each account's private stats page: its quests and levels against everyone's.
    const stats = $('#ov-stats');
    stats.replaceChildren();
    for (const link of s.statsLinks || []) {
      stats.append(el('div', { class: 'banner info' }, 'Your private stats page: ',
        button('Open', () => api('/api/open', { what: 'stats', path: link }), 'link'), ' · ',
        button('Copy link', () => act(null, async () => { await navigator.clipboard.writeText(link); toast('Link copied'); }), 'link'),
        el('div', { class: 'faint' }, 'Anyone with this link can see your stats: keep it to yourself. /hs newlink in game makes a new one.')));
    }
    setTile('ov-total', num(s.totalUploaded), 'all time, from this computer');
    setTile('ov-last', ago(s.lastUpload), s.lastUpload ? `${num(s.lastUploaded)} records` : 'after your next play session');
    setTile('ov-crowd', s.crowdBuild ? `Build ${s.crowdBuild}` : 'None yet', s.crowdBuild ? 'installed in the addon' : 'arrives with the first sync');
    setTile('ov-folders', String(s.folders.length), s.folders.map((f) => (f.addon ? 'addon ' + (f.addonVersion || 'installed') : 'no addon')).join(', '));

    const feed = $('#ov-feed');
    const lines = s.activity.slice(-80);
    const last = lines.length ? lines[lines.length - 1] : '';
    if (last === feedLast && feed.childElementCount) return;
    let fresh = 0; // lines that arrived since the last update, highlighted
    if (feedLast !== null) {
      const at = lines.lastIndexOf(feedLast);
      fresh = at === -1 ? lines.length : lines.length - 1 - at;
    }
    feedLast = last;
    feed.replaceChildren(...lines.slice().reverse().map((line, i) => {
      const m = line.match(/^(\d{4}\/\d\d\/\d\d) (\d\d:\d\d:\d\d) (.*)$/);
      return el('li', { class: i < fresh ? 'new' : '', title: m ? m[1] + ' ' + m[2] : '' },
        el('span', { class: 'time' }, m ? m[2] : ''), el('span', {}, m ? m[3] : line));
    }));
    if (!lines.length) feed.append(el('li', {}, el('span'), el('span', { class: 'muted' }, 'Nothing yet.')));
  },
};

// ----- Sync

function describeRecord(r) {
  if (r.t === 'q') {
    const what = r.out === 'abandon' ? 'Quest abandoned' : 'Quest done';
    return [what, r.title || `Quest ${r.q}`, duration(r.work ?? r.inlog)];
  }
  if (r.t === 'lvl') return ['Level time', `Level ${r.lvl}`, duration(r.secs)];
  if (r.t === 'death') return ['Death', `Level ${r.lvl}${r.zn ? ', ' + r.zn : ''}`, ''];
  return [r.t || 'Record', '', ''];
}

function recordTable(records) {
  const shown = records.slice(-40).reverse();
  return el('div', {},
    el('table', {},
      el('thead', {}, el('tr', {}, el('th', {}, 'Kind'), el('th', {}, 'What'), el('th', {}, 'Took'))),
      el('tbody', {}, shown.map((r) => {
        const [kind, what, took] = describeRecord(r);
        return el('tr', {}, el('td', {}, kind), el('td', {}, what), el('td', { class: 'num' }, took));
      }))),
    records.length > shown.length ? el('p', { class: 'muted' }, `And ${num(records.length - shown.length)} older ones.`) : '');
}

async function loadPreview() {
  const box = $('#sy-preview');
  if (!box) return;
  box.replaceChildren(el('p', { class: 'muted' }, 'Reading the addon\'s saved data...'));
  let data;
  try {
    data = await api('/api/preview');
  } catch (e) {
    box.replaceChildren(el('div', { class: 'banner bad' }, e.message));
    return;
  }
  box.replaceChildren();
  if (!data.files.length) {
    box.append(el('div', { class: 'card muted' }, 'No Hindsight saved data yet. It appears once you\'ve played with the addon and logged out or typed /reload.'));
    return;
  }
  for (const f of data.files) {
    const carried = f.carried.reduce((n, g) => n + g.records.length, 0);
    const card = el('div', { class: 'card' },
      el('div', { class: 'row' }, el('strong', {}, `Account folder ${f.account}`),
        f.install ? el('span', { class: 'tag' }, `install ${f.install}`) : '',
        f.sharingOff ? el('span', { class: 'tag warn' }, 'sharing is off in the addon for this account') : ''),
      el('div', { class: 'mono faint' }, f.file));
    if (f.problem) {
      card.append(el('div', { class: 'banner bad' }, f.problem));
    } else if (!f.own.length && !carried) {
      card.append(el('p', { class: 'muted' }, 'Nothing waiting: everything from this account has been sent.'));
    } else {
      card.append(el('p', {},
        el('strong', {}, `${num(f.own.length)} of your records`),
        carried ? ` and ${num(carried)} carried for ${f.carried.length} other player${f.carried.length === 1 ? '' : 's'}` : '',
        ` will go to ${data.server}.`));
      if (f.own.length) card.append(recordTable(f.own));
      card.append(revealJSON('Show the exact data', { install: f.install, records: f.own, relayed: f.carried }));
    }
    box.append(card);
  }
}

async function loadLastUpload() {
  const box = $('#sy-last');
  if (!box) return;
  let data;
  try {
    data = await api('/api/last-upload');
  } catch (e) {
    box.replaceChildren(el('div', { class: 'banner bad' }, e.message));
    return;
  }
  if (data.none) {
    box.replaceChildren(el('div', { class: 'card muted' }, 'Nothing uploaded from this computer since this version was installed.'));
    return;
  }
  const own = (data.body.records || []).length;
  const carried = (data.body.relayed || []).reduce((n, g) => n + g.records.length, 0);
  box.replaceChildren(el('div', { class: 'card' },
    el('p', {}, el('strong', {}, `${num(own)} records`), carried ? ` and ${num(carried)} carried for other players` : '',
      ` went to ${data.to} ${ago(data.sentAt)} (${new Date(data.sentAt).toLocaleString()}).`),
    revealJSON('Show the exact data that was sent', data.body)));
}

pages.sync = {
  render(main) {
    this.paused = toggle('Pause automatic syncing', 'Nothing is uploaded or downloaded by itself until you resume. The buttons above still work.',
      (on) => api('/api/settings', { paused: on }));
    const run = (what, msg) => (b) => act(b, async () => {
      const r = await api('/api/sync', { what });
      toast(r.queued ? msg : 'Hindsight is busy: try again in a moment', !r.queued);
      if (what !== 'crowd') setTimeout(() => { loadPreview(); loadLastUpload(); }, 4000);
    });
    main.append(
      el('h2', {}, 'Sync'),
      el('p', { class: 'lead' }, 'Hindsight syncs by itself after you log out or /reload. Use these to do it now, or to see exactly what is sent before it goes.'),
      el('div', { class: 'card' },
        el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'Sync now'),
          el('div', { class: 'help' }, 'Uploads anything new and checks for new crowd data.')), button('Sync now', run('all', 'Syncing...'), 'btn primary')),
        el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'Upload only'),
          el('div', { class: 'help' }, 'Sends the records waiting below, and nothing else.')), button('Upload now', run('upload', 'Uploading...'))),
        el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'Download crowd data'),
          el('div', { class: 'help' }, 'Gets the latest crowd data in full and puts it in the addon. Type /reload in game to see it.')),
          button('Download now', run('crowd', 'Downloading crowd data...'))),
        this.paused),
      el('div', { id: 'sy-sharing' }),
      el('h3', {}, 'Waiting to be sent'),
      el('div', { class: 'row' }, el('span', { class: 'muted' }, 'Read from the addon\'s saved data just now. Nothing is sent from this page.'),
        button('Read again', () => loadPreview(), 'link')),
      el('div', { id: 'sy-preview' }),
      el('h3', {}, 'Your last upload'),
      el('div', { id: 'sy-last' }),
    );
    loadPreview();
    loadLastUpload();
  },
  update(s) {
    this.paused.set(s.paused);
    $('#sy-sharing').replaceChildren(s.sharing ? '' : el('div', { class: 'banner info spaced' },
      'Sharing is off, so nothing below is sent. Upload now does nothing until you switch it back on in Settings.'));
  },
};

// ----- Game folders

function folderBrowser(box, start, mode, onPick) {
  const show = async (path) => {
    let r;
    try {
      r = await api('/api/browse?path=' + encodeURIComponent(path));
    } catch (e) {
      toast(e.message, true);
      return;
    }
    const up = r.path ? button('Up', () => show(r.parent || ''), 'btn') : '';
    const list = el('ul', {}, r.dirs.map((d) => el('li', {}, button(d.name, () => show(d.path), ''))));
    if (!r.dirs.length) list.append(el('li', { class: 'muted' }, el('span', {}, r.error || 'No folders in here.')));
    const parts = [el('div', { class: 'bar' }, up, el('span', { class: 'where mono' }, r.path || 'This computer'),
      button('Close', () => box.replaceChildren(), 'link')), list];
    if (mode === 'wow' && r.forever) {
      parts.push(el('div', { class: 'found row' }, el('span', {}, 'WoW Forever is here: ', el('span', { class: 'mono' }, r.forever)),
        button('Use this folder', () => { box.replaceChildren(); onPick(r.forever); }, 'btn primary')));
    }
    if (mode === 'any' && r.path) {
      parts.push(el('div', { class: 'found row' }, el('span', { class: 'mono' }, r.path),
        button('Choose this folder', () => { box.replaceChildren(); onPick(r.path); }, 'btn primary')));
    }
    box.replaceChildren(el('div', { class: 'browser' }, parts));
  };
  show(start || '');
}

let foldersShown = '';

pages.folders = {
  render(main) {
    foldersShown = '';
    const input = el('input', { type: 'text', id: 'fd-path', placeholder: 'C:\\Program Files (x86)\\World of Warcraft', spellcheck: 'false' });
    const add = (path) => act(null, async () => {
      await api('/api/folders', { action: 'add', path });
      input.value = '';
      toast('Folder added');
      foldersShown = '';
    });
    main.append(
      el('h2', {}, 'Game folders'),
      el('p', { class: 'lead' }, 'Hindsight finds WoW Forever by itself. If it missed yours, or lists one you don\'t play from, change it here. It only looks inside these folders.'),
      el('div', { id: 'fd-override' }),
      el('div', { id: 'fd-list' }),
      el('h3', {}, 'Add a folder'),
      el('div', { class: 'card' },
        el('p', { class: 'muted' }, 'Your "World of Warcraft" folder, or the "_forever_" folder inside it.'),
        el('div', { class: 'row' }, input,
          button('Add', (b) => act(b, () => add(input.value)), 'btn primary'),
          button('Browse...', () => folderBrowser($('#fd-browser'), '', 'wow', (p) => add(p)))),
        el('div', { id: 'fd-browser' })),
      el('div', { class: 'row', id: 'fd-more' }),
    );
  },
  update(s) {
    $('#fd-override').replaceChildren(s.wowOverride
      ? el('div', { class: 'banner info' }, `Hindsight was started with -wow "${s.wowOverride}", so its folder can't be changed here.`) : '');
    const key = JSON.stringify([s.folders, s.hidden]);
    if (key === foldersShown) return;
    foldersShown = key;
    const list = $('#fd-list');
    list.replaceChildren();
    if (!s.folders.length) list.append(el('div', { class: 'banner warn' }, 'No WoW Forever folder yet. Add yours below.'));
    for (const f of s.folders) {
      list.append(el('div', { class: 'card folder' },
        el('div', {},
          el('div', { class: 'path mono' }, f.path),
          el('div', { class: 'tags' },
            el('span', { class: 'tag' + (f.manual ? ' accent' : '') }, f.manual ? 'Added by you' : 'Found automatically'),
            f.addon ? el('span', { class: 'tag good' }, `Addon ${f.addonVersion || 'installed'}`) : el('span', { class: 'tag warn' }, 'Addon not installed here'),
            el('span', { class: 'tag' }, f.accounts.length ? `Saved data in ${f.accounts.length} account${f.accounts.length === 1 ? '' : 's'}` : 'No saved data yet'))),
        el('div', { class: 'row' },
          button('Open', () => api('/api/open', { what: 'folder', path: f.path })),
          s.wowOverride ? '' : button('Remove', (b) => act(b, async () => {
            await api('/api/folders', { action: 'remove', path: f.path });
            toast('Hindsight no longer watches that folder');
          })))));
    }
    const more = $('#fd-more');
    more.replaceChildren(
      button('Look for WoW again', (b) => act(b, async () => { await api('/api/folders', { action: 'rescan' }); toast('Looked again'); foldersShown = ''; })),
      s.hidden.length ? button(`Bring back ${s.hidden.length} removed folder${s.hidden.length === 1 ? '' : 's'}`,
        (b) => act(b, async () => { await api('/api/folders', { action: 'unhide' }); foldersShown = ''; })) : '');
    more.classList.add('spaced');
  },
};

// ----- Settings

pages.settings = {
  render(main) {
    this.login = toggle(onMac() ? 'Start Hindsight when you log in' : 'Start Hindsight when you sign in',
      (onMac() ? 'It runs in the background and uploads after you play.' : 'It waits quietly in the tray and uploads after you play.') +
      ' Recommended: otherwise nothing is shared until you start it.',
      (on) => api('/api/settings', { startAtLogin: on }));
    this.updates = toggle('Update automatically', 'Installs new versions by itself. Every update is signed with the Hindsight release key and checked before it is used.',
      (on) => api('/api/settings', { autoUpdate: on }));
    this.paused = toggle('Pause automatic syncing', 'Nothing is uploaded or downloaded by itself until you resume. Sync now still works.',
      (on) => api('/api/settings', { paused: on }));
    this.sharing = toggle('Share my finished quests', 'Anonymous quest timings, kills, drops and deaths go to the Hindsight server, which turns everyone\'s into the crowd data. Off: nothing is uploaded from this computer, and crowd data still comes down.',
      (on) => api('/api/settings', { sharing: on }));
    main.append(
      el('h2', {}, 'Settings'),
      el('p', { class: 'lead' }, 'How Hindsight runs on this computer.'),
      el('div', { class: 'card', id: 'st-card' }, this.sharing, this.login, this.updates,
        el('div', { class: 'row' }, button('Check for an update now', (b) => act(b, async () => {
          await api('/api/sync', { what: 'update' });
          toast('Checking for an update...');
        })), el('span', { class: 'muted', id: 'st-update' })),
        this.paused),
      el('h3', {}, 'Where things are'),
      el('div', { class: 'card', id: 'st-where' }),
      el('h3', {}, 'Stop or remove'),
      el('div', { class: 'card' },
        el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'Quit Hindsight'),
          el('div', { class: 'help' }, 'Stops it until you start it again (or until you next sign in, if it starts then).')),
          button('Quit', (b) => act(b, async () => { await api('/api/quit', {}); }))),
        el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'Uninstall Hindsight'),
          el('div', { class: 'help' }, 'Shows everything it would remove before removing anything.')),
          button('Uninstall...', () => go('uninstall'), 'btn danger'))),
    );
  },
  update(s) {
    this.login.classList.toggle('hidden', !s.supports.startAtLogin);
    this.login.set(s.startAtLogin);
    this.updates.set(s.autoUpdate);
    this.paused.set(s.paused);
    this.sharing.set(s.sharing);
    $('#st-update').textContent = s.updateStatus || '';
    const where = $('#st-where');
    if (where.childElementCount) return;
    const program = s.install.installed ? s.install.dir : s.install.running;
    where.append(
      el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'The program'),
        el('div', { class: 'help mono' }, program || '')), button('Open folder', () => api('/api/open', { what: 'program' }))),
      el('div', { class: 'setting' }, el('div', { class: 'text' }, el('div', { class: 'name' }, 'Settings and log'),
        el('div', { class: 'help' }, 'Its settings, the log, the downloaded crowd data and a copy of the last upload.')),
        el('div', { class: 'row' }, button('Open folder', () => api('/api/open', { what: 'settings' })),
          button('Open log', () => api('/api/open', { what: 'log' })))));
  },
};

// ----- Privacy & trust

pages.trust = {
  async render(main) {
    main.append(
      el('h2', {}, 'Privacy & trust'),
      el('p', { class: 'lead' }, 'Everything Hindsight does on this computer, in plain words and with the real paths.'),
      el('div', { id: 'tr-body' }, el('p', { class: 'muted' }, 'Loading...')));
    let t;
    try {
      t = await api('/api/trust');
    } catch (e) {
      $('#tr-body').replaceChildren(el('div', { class: 'banner bad' }, e.message));
      return;
    }
    const logBox = el('div');
    $('#tr-body').replaceChildren(
      el('div', { class: 'card' },
        el('h3', {}, 'What it sends, only to ', el('span', { class: 'mono' }, t.server)),
        el('ul', { class: 'plain' }, t.sends.map((x) => el('li', {}, x))),
        el('p', {}, button('See exactly what will be sent next', () => go('sync'), 'link'))),
      el('div', { class: 'card' },
        el('h3', {}, 'What it never sends'),
        el('ul', { class: 'plain' }, t.never.map((x) => el('li', {}, x)))),
      el('h3', {}, 'What it reads'),
      el('div', { class: 'card' }, t.reads && t.reads.length ? pathList(t.reads) : el('p', { class: 'muted' }, 'Nothing until it finds a WoW Forever folder.')),
      el('h3', {}, 'What it writes'),
      el('div', { class: 'card' }, pathList(t.writes)),
      el('h3', {}, 'Checking this program'),
      el('div', { class: 'card' },
        el('p', {}, 'This is Hindsight ', el('strong', {}, status ? 'v' + status.version : ''), ', running from ', el('span', { class: 'mono' }, t.exe), '.'),
        el('p', {}, 'Its SHA-256 fingerprint is'), el('p', { class: 'mono' }, t.exeSha256 || 'unknown'),
        el('p', { class: 'muted' }, 'The download page on the website lists the SHA-256 of every file it offers. If they match, this is exactly the program the Hindsight website offers.'),
        el('p', {}, button('Open the website', () => api('/api/open', { what: 'website' }), 'link')),
        el('p', {}, 'Updates are signed. Hindsight only installs an update signed with the Hindsight release key (fingerprint ',
          el('span', { class: 'mono' }, t.releaseKey), '), and only if the download matches the signed checksum. The key isn\'t kept on the server, so even someone who broke into the server couldn\'t send you a program.')),
      el('h3', {}, 'The log'),
      el('div', { class: 'card' },
        el('p', { class: 'muted' }, 'Everything Hindsight did, as it happened: ', el('span', { class: 'mono' }, t.logPath)),
        el('div', { class: 'row' },
          button('Show the log here', (b) => act(b, async () => {
            const text = await api('/api/log');
            logBox.replaceChildren(el('pre', { class: 'json log mono' }, text || '(empty)'));
            const pre = logBox.firstChild;
            pre.scrollTop = pre.scrollHeight;
          })),
          button('Open the log file', () => api('/api/open', { what: 'log' }))),
        logBox),
      el('p', { class: 'muted' }, 'Changed your mind? ', button('Uninstall Hindsight', () => go('uninstall'), 'link'), ' shows everything it would remove first.'),
    );
  },
};

// ----- Install (first start on Windows)

pages.install = {
  render(main) {
    let dir = '';
    const dirText = el('span', { class: 'mono' }, '');
    const startAtLogin = el('input', { type: 'checkbox', checked: true });
    const sharing = el('input', { type: 'checkbox', checked: true });
    const mac = onMac();
    const sep = mac ? '/' : '\\';
    const appName = mac ? 'Hindsight.app' : 'Hindsight';
    const browserBox = el('div');
    const installBtn = button('Install Hindsight', (b) => act(b, async () => {
      b.textContent = 'Installing...';
      let r;
      try {
        r = await api('/api/install', { dir, startAtLogin: startAtLogin.checked, sharing: sharing.checked });
      } catch (e) {
        b.textContent = 'Install Hindsight';
        throw e;
      }
      if (r.here) {
        toast('Hindsight is set up');
        return; // already in place: the next status shows the overview
      }
      handingOver = true;
      showOverlay('Installed', 'Starting Hindsight from its new folder...');
    }), 'btn primary');
    main.append(el('div', { class: 'hero' },
      el('h2', {}, 'Install Hindsight'),
      el('p', { class: 'lead' }, 'Hindsight is the desktop half of the Hindsight addon for WoW Forever.'),
      el('ul', { class: 'steps' },
        el('li', {}, 'After you log out or type /reload, it sends the quests you finished to the Hindsight server, without character or account names.'),
        el('li', {}, 'It brings back what every player\'s quests looked like, so the addon can tell you which quests are worth your time.'),
        el('li', {}, 'It only reads the Hindsight addon\'s own saved data, and only writes into the addon\'s folder. Its Privacy & trust page shows every file it touches.')),
      el('div', { class: 'card' },
        el('div', { class: 'row' }, el('strong', {}, 'Install in'), dirText,
          button('Change...', () => folderBrowser(browserBox, '', 'any', (p) => {
            dir = p;
            const base = p.replace(/[\\/]+$/, '');
            dirText.textContent = base.toLowerCase().endsWith(sep + appName.toLowerCase()) ? base : base + sep + appName;
          }), 'link')),
        browserBox,
        el('label', { class: 'check' }, sharing,
          el('span', {}, el('strong', {}, 'Share my finished quests'), el('br'),
            el('span', { class: 'muted' }, 'Anonymous: quest timings, kills, drops, deaths, level times, class, race and zone, under a random ID. Never names, chat or anything else. Off: nothing is uploaded, and crowd data still comes down. You can change it any time in Settings.'))),
        el('label', { class: 'check' }, startAtLogin,
          el('span', {}, el('strong', {}, mac ? 'Start Hindsight when I log in' : 'Start Hindsight when I sign in to Windows'), el('br'),
            el('span', { class: 'muted' }, mac ? 'Recommended: it runs in the background and uploads after you play.' : 'Recommended: it waits in the tray and uploads after you play.'))),
        el('p', { class: 'muted' }, mac
          ? 'Copies Hindsight into your Applications folder. To remove it, use Uninstall in this window: dragging it to the Trash would leave its login item behind.'
          : 'Installs for your Windows account only, with no administrator rights needed. Hindsight is then listed in Settings → Apps, where you can uninstall it any time, as you can from this window.'),
        el('p', { class: 'muted' }, 'Read the ', button('privacy policy', () => api('/api/open', { what: 'privacy' }), 'link'),
          ': what is sent, where it goes and how long it\'s kept.'),
        installBtn)));
    this.dirText = dirText;
    this.dir = () => dir;
  },
  update(s) {
    if (!this.dir() && s.install.defaultDir) {
      this.dirText.textContent = s.install.defaultDir + (onMac() ? '/Hindsight.app' : '');
    }
  },
};

// ----- Uninstall

pages.uninstall = {
  render(main) {
    const addon = el('input', { type: 'checkbox' });
    const data = el('input', { type: 'checkbox' });
    const list = el('div', {}, el('p', { class: 'muted' }, 'Loading...'));
    const warn = el('div', { class: 'banner warn hidden' }, 'Close World of Warcraft first: WoW writes the addon\'s saved data again when you log out.');
    const refresh = async () => {
      warn.classList.toggle('hidden', !addon.checked && !data.checked);
      try {
        const plan = await api(`/api/uninstall?addon=${addon.checked ? 1 : 0}&data=${data.checked ? 1 : 0}`);
        list.replaceChildren(pathList(plan.items));
      } catch (e) {
        list.replaceChildren(el('div', { class: 'banner bad' }, e.message));
      }
    };
    addon.addEventListener('change', refresh);
    data.addEventListener('change', refresh);
    let armed = false;
    let disarm;
    const go_ = button('Uninstall Hindsight', (b) => {
      if (!armed) {
        armed = true;
        b.textContent = 'Click again to uninstall';
        disarm = setTimeout(() => { armed = false; b.textContent = 'Uninstall Hindsight'; }, 4000);
        return;
      }
      clearTimeout(disarm);
      act(b, async () => {
        const r = await api('/api/uninstall', { addon: addon.checked, data: data.checked });
        uninstalled = true;
        showResults(main, r.results);
      });
    }, 'btn danger');
    main.append(
      el('h2', {}, 'Uninstall Hindsight'),
      el('p', { class: 'lead' }, 'This removes Hindsight from this computer: everything listed below, and nothing else. Records you already shared stay in the crowd data, without names.'),
      el('div', { class: 'card' },
        el('label', { class: 'check' }, addon, el('span', {}, el('strong', {}, 'Also remove the Hindsight addon from WoW'), el('br'),
          el('span', { class: 'muted' }, 'Otherwise the addon keeps working without this app, and shares through other Hindsight players on your realm.'))),
        el('label', { class: 'check' }, data, el('span', {}, el('strong', {}, 'Also delete the addon\'s saved data in WoW'), el('br'),
          el('span', { class: 'muted' }, 'Your quest history and any records not uploaded yet. This can\'t be undone.')))),
      warn,
      el('h3', {}, 'What will be removed'),
      el('div', { class: 'card' }, list),
      el('div', { class: 'row spaced' }, go_, button('Cancel', () => go('overview'))),
    );
    refresh();
  },
};

function showResults(main, results) {
  const failed = results.filter((r) => r.error);
  main.replaceChildren(
    el('h2', {}, failed.length ? 'Hindsight is mostly uninstalled' : 'Hindsight is uninstalled'),
    el('p', { class: 'lead' }, failed.length
      ? 'A few things couldn\'t be removed: they\'re marked below, and you can delete them yourself.'
      : 'Thanks for sharing your quests. The last pieces go once Hindsight has closed, and this window closes by itself in a few seconds.'),
    el('div', { class: 'card' }, results.map((r) => el('div', { class: 'result' },
      el('span', { class: 'mark ' + (r.error ? 'err' : r.later ? 'later' : 'ok') }, r.error ? '✕' : r.later ? '…' : '✓'),
      el('div', {}, el('div', {}, r.what), el('div', { class: 'mono faint' }, r.path),
        r.error ? el('div', { class: 'muted' }, r.error) : r.later ? el('div', { class: 'muted' }, 'Removed as Hindsight closes') : '')))));
  $('#pill').textContent = 'Uninstalled';
  $('#pill').className = 'pill';
  document.body.classList.add('setup');
}

// ---------------------------------------------------------------------------
// Connection

function showOverlay(title, text) {
  $('#overlay-title').textContent = title;
  $('#overlay-text').textContent = text;
  $('#overlay').classList.remove('hidden');
}

async function poll() {
  if (uninstalled) return;
  try {
    const s = await api('/api/status');
    $('#overlay').classList.add('hidden');
    const wasSetup = status ? status.setup : null;
    status = s;
    document.body.classList.toggle('setup', s.setup);
    $('#version').textContent = 'v' + s.version;
    if (handingOver && !s.setup) {
      handingOver = false;
      toast('Hindsight is installed');
      go('overview');
    } else if (s.navigate) {
      go(s.navigate);
    } else if (!rendered || wasSetup !== s.setup) {
      go(page);
    } else {
      update();
    }
  } catch (e) {
    if (uninstalled) return;
    if (e instanceof ApiError && e.status === 403) {
      showOverlay('This window is out of date', `Close it and open Hindsight again from ${startItFrom()}.`);
    } else if (handingOver) {
      showOverlay('Installed', 'Starting Hindsight from its new folder...');
    } else {
      showOverlay('Hindsight isn\'t running', `Start it again from ${startItFrom()}, and this window reconnects by itself.`);
    }
  }
  setTimeout(poll, 2000);
}

for (const b of document.querySelectorAll('nav button')) b.addEventListener('click', () => go(b.dataset.page));
poll();
