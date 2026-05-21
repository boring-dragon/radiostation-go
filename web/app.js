// app.js — the streaming radio client.
//
// What changed vs. the static-file version of this project:
//
//   - audio.src is /stream (a server-paced infinite byte stream),
//     not a per-track file URL.
//   - We never call audio.currentTime — there is no seek to do.
//   - We never compute "drift" or seek offsets. The server's live byte
//     stream is the synchronisation source.
//   - The metadata channel (/events) tells the UI what's playing and
//     also tells us when to reopen /stream for a fresh MP3 decoder.
//
// Read docs/03-how-it-works.md alongside this file.

const audio        = document.getElementById('audio');
const titleEl      = document.getElementById('title');
const artistEl     = document.getElementById('artist');
const positionEl   = document.getElementById('position');
const durationEl   = document.getElementById('duration');
const progressEl   = document.getElementById('progress');
const statusEl     = document.getElementById('status');
const listenersEl  = document.getElementById('listeners');
const dotEl        = document.getElementById('dot');
const playBtn      = document.getElementById('play');

let serverState   = null; // last NowPlaying message
let clockOffset   = 0;    // server time - client time, in ms
let currentTrackId = null;
let tunedIn = false;
let reconnectTimer = null;

// Tunnels/proxies can buffer live audio for many seconds before the
// first bytes reach the browser. Do not reconnect too aggressively or
// we interrupt our own pending play() call.
const stalledReconnectDelay = 30000;

// --- Metadata stream ---------------------------------------------------
//
// EventSource handles the HTTP connection, the line-by-line parsing of
// `data: ...\n\n`, and AUTOMATIC RECONNECTS with exponential backoff.
// You don't write reconnect logic. You just listen.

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
  // Browser is in the middle of reconnecting. Just reflect it.
  statusEl.textContent = 'reconnecting…';
  dotEl.classList.remove('live');
};

// Some tunnels/proxies buffer Server-Sent Events. Polling this tiny JSON
// endpoint keeps the UI correct even when /events is delayed.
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
  // We still store startedAt + serverTime so we can show a position
  // counter in the UI. This is purely cosmetic — the audio you hear
  // is not steered by these numbers.
  const previousTrackId = currentTrackId;
  currentTrackId = msg.track.id || null;

  clockOffset = msg.serverTime - Date.now();
  serverState = msg;

  titleEl.textContent = msg.track.title;
  artistEl.textContent = msg.track.artist;
  durationEl.textContent = formatTime(msg.track.duration);
  if (typeof msg.listeners === 'number') {
    listenersEl.textContent = msg.listeners;
  }

  if (msg.playing === false) {
    clearTimeout(reconnectTimer);
    statusEl.textContent = 'broadcast stopped';
    if (audio.src) {
      audio.pause();
      audio.removeAttribute('src');
      audio.load();
    }
    return;
  }

  if (tunedIn && !audio.src) {
    setStreamSource();
    playAudio();
    return;
  }

  // Browsers can dislike unrelated MP3 files spliced into one endless
  // response, especially across bitrate/sample-rate changes. Reopening
  // /stream on track changes gives the audio element a fresh decoder.
  if (tunedIn && previousTrackId && currentTrackId !== previousTrackId) {
    reconnectStream('track changed');
  }
}

// --- Audio --------------------------------------------------------------
//
// The audio tag points at /stream. The first time the user clicks
// "Tune in" we set the src and play. Browsers block autoplay until a
// user gesture; that's the only reason the button exists.

playBtn.addEventListener('click', tuneIn);

function tuneIn() {
  tunedIn = true;
  if (serverState && serverState.playing === false) {
    statusEl.textContent = 'broadcast stopped';
    return;
  }
  if (!audio.src) setStreamSource();
  playAudio();
}

function setStreamSource() {
  // Add a cache-buster so the browser doesn't try to reuse a previous
  // /stream response from its in-memory cache.
  audio.src = `/stream?t=${Date.now()}`;
}

function playAudio() {
  audio.play().catch((err) => {
    if (err.name === 'AbortError') return;
    statusEl.textContent = `play failed: ${err.message}`;
  });
}

function reconnectStream(reason) {
  if (!tunedIn) return;
  clearTimeout(reconnectTimer);
  statusEl.textContent = `${reason}; reconnecting audio`;
  audio.pause();
  audio.removeAttribute('src');
  audio.load();
  setStreamSource();
  playAudio();
}

audio.addEventListener('error', () => reconnectStream('audio error'));
audio.addEventListener('ended', () => reconnectStream('audio ended'));
audio.addEventListener('stalled', () => {
  if (serverState && serverState.playing === false) return;
  statusEl.textContent = 'buffering audio';
  clearTimeout(reconnectTimer);
  reconnectTimer = setTimeout(() => reconnectStream('audio stalled'), stalledReconnectDelay);
});
audio.addEventListener('waiting', () => {
  if (serverState && serverState.playing !== false) statusEl.textContent = 'buffering audio';
});
audio.addEventListener('playing', () => {
  clearTimeout(reconnectTimer);
  if (serverState) statusEl.textContent = 'connected';
});

// --- Position counter ---------------------------------------------------
//
// The counter is purely informational. We derive it from the server's
// startedAt + serverTime (corrected for our clock offset), NOT from
// audio.currentTime — because for an infinite stream, currentTime is
// the number of seconds we've been listening, not the position in the
// current track.

function computeTrackPosition() {
  if (!serverState) return 0;
  const serverNowMs = Date.now() + clockOffset;
  return (serverNowMs - serverState.startedAt) / 1000;
}

setInterval(() => {
  if (!serverState) return;
  const pos = computeTrackPosition();
  positionEl.textContent = formatTime(pos);
  const pct = (pos / serverState.track.duration) * 100;
  progressEl.style.width = `${Math.max(0, Math.min(100, pct))}%`;
}, 250);

function formatTime(secs) {
  if (!Number.isFinite(secs) || secs < 0) secs = 0;
  const m = Math.floor(secs / 60);
  const s = Math.floor(secs % 60);
  return `${m}:${String(s).padStart(2, '0')}`;
}
