// admin.js — operator control panel.
//
// Talks to two HTTP surfaces:
//
//   /events       (SSE) — read-only live state. Same channel listeners
//                          use. We reuse it so the admin panel sees
//                          exactly the same view they do.
//   /admin/*      (POST) — fire-and-forget commands. Server returns 204
//                          and we rely on the SSE channel to confirm
//                          the new state.
//   /api/playlist (GET)  — one-shot fetch on load to render jump targets.

const dotEl       = document.getElementById('dot');
const titleEl     = document.getElementById('title');
const artistEl    = document.getElementById('artist');
const positionEl  = document.getElementById('position');
const durationEl  = document.getElementById('duration');
const progressEl  = document.getElementById('progress');
const statusEl    = document.getElementById('status');
const listenersEl = document.getElementById('listeners');
const listEl      = document.getElementById('playlist-list');

const btnPrev    = document.getElementById('btn-prev');
const btnRestart = document.getElementById('btn-restart');
const btnNext    = document.getElementById('btn-next');
const repeatEl   = document.getElementById('repeat-playlist');

let serverState   = null;
let clockOffset   = 0;
let currentId     = null;
let playlist      = [];

// --- 1. SSE: receive live state ----------------------------------------

const es = new EventSource('/events');

es.onopen = () => {
  statusEl.textContent = 'connected';
  dotEl.classList.add('live');
};

es.onmessage = (e) => {
  const msg = JSON.parse(e.data);
  if (msg.type === 'now_playing') onNowPlaying(msg);
};

es.onerror = () => {
  statusEl.textContent = 'reconnecting…';
  dotEl.classList.remove('live');
};

// Polling is a fallback for tunnels/proxies that buffer SSE messages.
// The SSE channel is still useful locally; this keeps remote/tunneled
// admin pages from getting stuck with stale state.
async function loadState() {
  try {
    const res = await fetch('/api/state', { cache: 'no-store' });
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    onNowPlaying(await res.json());
  } catch (err) {
    if (!serverState) statusEl.textContent = `state failed: ${err.message}`;
  }
}

loadState();
setInterval(loadState, 2000);

function onNowPlaying(msg) {
  clockOffset = msg.serverTime - Date.now();
  serverState = msg;

  titleEl.textContent  = msg.track.title || '(no track)';
  artistEl.textContent = msg.track.artist || '';
  durationEl.textContent = formatTime(msg.track.duration);

  if (typeof msg.listeners === 'number') {
    listenersEl.textContent = msg.listeners;
  }
  if (typeof msg.repeat === 'boolean') {
    repeatEl.checked = msg.repeat;
  }
  if (msg.playing === false) {
    statusEl.textContent = 'stopped';
  } else {
    statusEl.textContent = 'connected';
  }

  // Highlight current row in the playlist.
  const newId = msg.track.id || null;
  if (newId !== currentId) {
    currentId = newId;
    renderPlaylist();
  }
}

// --- 2. Playlist: one-shot fetch + render ------------------------------

async function loadPlaylist() {
  try {
    const res = await fetch('/api/playlist');
    if (!res.ok) throw new Error(`HTTP ${res.status}`);
    playlist = await res.json();
    renderPlaylist();
  } catch (err) {
    listEl.innerHTML = `<li class="caveat">Failed to load playlist: ${err.message}</li>`;
  }
}

function renderPlaylist() {
  listEl.innerHTML = '';
  if (!playlist.length) {
    listEl.innerHTML =
      '<li class="caveat">No tracks loaded. Drop MP3 files into <code>audio/</code> and restart.</li>';
    return;
  }
  for (const t of playlist) {
    const li = document.createElement('li');
    const isCurrent = t.id === currentId;
    const isPlaying = isCurrent && serverState?.playing !== false;
    if (isCurrent) li.classList.add('current');

    const num = document.createElement('span');
    num.className = 'num';
    num.textContent = t.id;

    const info = document.createElement('div');
    info.className = 'info';
    const tt = document.createElement('div');
    tt.className = 't';
    tt.textContent = t.title;
    const aa = document.createElement('div');
    aa.className = 'a';
    aa.textContent = `${t.artist} · ${formatTime(t.duration)}`;
    info.appendChild(tt);
    info.appendChild(aa);

    const btn = document.createElement('button');
    btn.textContent = isPlaying ? 'playing' : 'play';
    btn.disabled = isPlaying;
    btn.addEventListener('click', () => post(`/admin/jump?id=${encodeURIComponent(t.id)}`));

    li.appendChild(num);
    li.appendChild(info);
    li.appendChild(btn);
    listEl.appendChild(li);
  }
}

// --- 3. Transport controls ---------------------------------------------

btnPrev.addEventListener('click',    () => post('/admin/previous'));
btnRestart.addEventListener('click', () => post('/admin/restart'));
btnNext.addEventListener('click',    () => post('/admin/next'));
repeatEl.addEventListener('change', () => {
  post(`/admin/repeat?enabled=${repeatEl.checked}`);
});

async function post(path) {
  try {
    const res = await fetch(path, { method: 'POST' });
    if (!res.ok) console.warn(`${path} → HTTP ${res.status}`);
  } catch (err) {
    console.warn(`${path} → ${err.message}`);
  }
}

// --- 4. UI tick (position counter) -------------------------------------

setInterval(() => {
  if (!serverState) return;
  const serverNowMs = Date.now() + clockOffset;
  const pos = (serverNowMs - serverState.startedAt) / 1000;
  positionEl.textContent = formatTime(pos);
  const pct = (pos / (serverState.track.duration || 1)) * 100;
  progressEl.style.width = `${Math.max(0, Math.min(100, pct))}%`;
}, 250);

function formatTime(secs) {
  if (!Number.isFinite(secs) || secs < 0) secs = 0;
  const m = Math.floor(secs / 60);
  const s = Math.floor(secs % 60);
  return `${m}:${String(s).padStart(2, '0')}`;
}

// Kick off.
loadPlaylist();
