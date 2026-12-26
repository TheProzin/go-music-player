const $ = (id) => document.getElementById(id);
// on registra o listener só se o elemento existir: se a aba estiver com um
// HTML mais antigo que o app.js (aba aberta desde antes de uma atualização),
// os elementos novos faltam e uma exceção aqui derrubaria a interface inteira.
const on = (id, event, handler, opts) => {
  const el = $(id);
  if (el) el.addEventListener(event, handler, opts);
  return el;
};
const audio = $('audio');

const state = {
  tracks: [],
  q: '',
  field: '',
  artist: '',
  album: '',
  detail: null,
  queue: [],
  queuePos: -1,
  shuffle: false,
  shuffleBase: null, // ordem original do conjunto da fila, p/ desligar o aleatório
  pauseAfter: false,
  scanTimer: null,
};

// ---- Toast ----------------------------------------------------------------
// Um único aviso por vez, com ação opcional (Desfazer/Ver fila). Existe porque
// a fila costuma estar fechada: sem ele, "tocar em seguida" ou "remover" não
// dava nenhum sinal de que funcionou.
let toastTimer = null;
let toastActionFn = null;

function toast(message, action, opts) {
  const box = $('toast');
  if (!box) return;
  const txt = $('toastText');
  if (txt) txt.textContent = message;
  const btn = $('toastAction');
  toastActionFn = action && typeof action.fn === 'function' ? action.fn : null;
  if (!btn) {
    toastActionFn = null;
  } else if (toastActionFn) {
    btn.textContent = (action && action.label) || 'Desfazer';
    btn.hidden = false;
  } else {
    btn.hidden = true;
    btn.textContent = '';
  }
  box.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    box.hidden = true;
    toastActionFn = null;
  }, (opts && opts.duration) || (toastActionFn ? 6000 : 3200));
}

on('toastAction', 'click', () => {
  const fn = toastActionFn;
  toastActionFn = null;
  clearTimeout(toastTimer);
  $('toast').hidden = true;
  if (fn) fn();
});

// Deixa o toast disponível para o ui.js (aviso de outra aba) sem duplicar CSS.
window.gmpToast = toast;

function shortTitle(t, max) {
  const s = (t && (t.title || t.id)) || 'faixa';
  max = max || 42;
  return s.length > max ? s.slice(0, max - 1) + '…' : s;
}

async function api(path, opts) {
  const res = await fetch(path, opts);
  if (!res.ok) {
    let msg = res.statusText;
    try {
      const body = await res.json();
      if (body && body.error) msg = body.error;
    } catch (_) {}
    throw new Error(msg);
  }
  return res.json();
}

function fmtTime(sec) {
  if (!isFinite(sec) || sec < 0) sec = 0;
  const m = Math.floor(sec / 60);
  const s = Math.floor(sec % 60);
  return m + ':' + String(s).padStart(2, '0');
}

function fmtDuration(ms) {
  if (!ms) return '—';
  return fmtTime(ms / 1000);
}

function fmtTotal(ms) {
  if (!ms) return '0 min';
  const h = Math.floor(ms / 3600000);
  const m = Math.round((ms % 3600000) / 60000);
  return h ? `${h} h ${m} min` : `${m} min`;
}

function escapeHtml(s) {
  return String(s == null ? '' : s)
    .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;').replace(/'/g, '&#039;');
}

async function loadStatus() {
  try {
    const s = await api('/api/status');
    $('stats').textContent =
      `${s.stats.tracks} faixas · ${s.stats.artists} artistas · ${fmtTotal(s.stats.duration_ms)}`;
    updateScanText(s.scan);
  } catch (err) {
    $('stats').textContent = 'erro ao carregar status';
  }
}

async function loadLibrary() {
  const lib = await api('/api/library');
  renderArtists(lib.artists || []);
  renderAlbums(lib.albums || []);
}

function renderArtists(list) {
  state.artists = list;
  const ul = $('artists');
  ul.innerHTML = '';
  if (!list.length) {
    ul.innerHTML = '<li class="muted">—</li>';
    return;
  }
  for (const a of list) {
    const li = document.createElement('li');
    if (state.artist === a.name) li.classList.add('active');
    li.dataset.name = a.name;
    li.innerHTML = `<span class="name">${escapeHtml(a.name)}</span><span class="count">${a.count}</span>`;
    li.title = a.name;
    ul.appendChild(li);
  }
}

function renderAlbums(list) {
  state.albums = list;
  const ul = $('albums');
  ul.innerHTML = '';
  if (!list.length) {
    ul.innerHTML = '<li class="muted">—</li>';
    return;
  }
  for (const a of list) {
    const li = document.createElement('li');
    if (state.album === a.name) li.classList.add('active');
    const thumb = a.cover_id
      ? `<img class="thumb" loading="lazy" decoding="async" width="30" height="30" src="/api/cover/${encodeURIComponent(a.cover_id)}?thumb=1" alt="">`
      : '<span class="thumb"></span>';
    li.dataset.name = a.name;
    li.dataset.artist = a.artist || '';
    li.dataset.cover = a.cover_id || '';
    li.innerHTML = `${thumb}<span class="name">${escapeHtml(a.name)}</span><span class="count">${a.count}</span>`;
    li.title = a.artist ? `${a.name} — ${a.artist}` : a.name;
    ul.appendChild(li);
  }
}

// Atualiza só o destaque da lista sem recriar os itens. Recriar o innerHTML
// dentro da sidebar (que tem scroll próprio) fazia a rolagem pular de lugar.
function setActiveFilter(ul, current) {
  for (const li of ul.children) {
    if (!li.dataset.name) continue;
    li.classList.toggle('active', !!current && li.dataset.name === current);
  }
}

function updateActiveFilters() {
  setActiveFilter($('artists'), state.artist);
  setActiveFilter($('albums'), state.album);
}

async function loadTracks() {
  const params = new URLSearchParams();
  if (state.q) {
    params.set('q', state.q);
    if (state.field) params.set('field', state.field);
  }
  if (state.artist) params.set('artist', state.artist);
  if (state.album) params.set('album', state.album);
  try {
    const data = await api('/api/tracks?' + params.toString());
    state.tracks = data.tracks || [];
    renderTracks();
    updateCrumb();
    renderDetail();
    updateActiveFilters();
  } catch (err) {
    console.error(err);
  }
}

const RENDER_CHUNK = 150;
let renderedCount = 0;

const rowById = new Map(); // id -> linha renderizada (marcação ativa em O(1))
let activeRowId = null;

function createTrackRow(t, i) {
  const active = isCurrent(t);
  const row = document.createElement('div');
  row.className = 'track' + (active ? ' active' : '');
  row.dataset.index = i;
  row.dataset.id = t.id;
  row.dataset.artist = t.artist || '';
  row.dataset.album = t.album || '';
  if (active && !audio.paused) row.classList.add('playing');
  row.innerHTML = `
    <span class="c-num">${active ? '♪' : i + 1}</span>
    <span class="c-title" title="${escapeHtml(t.title)}">${escapeHtml(t.title)}</span>
    <span class="c-artist${t.artist ? ' link' : ''}" data-role="artist" title="${escapeHtml(t.artist)}">${escapeHtml(t.artist || '—')}</span>
    <span class="c-album${t.album ? ' link' : ''}" data-role="album" title="${escapeHtml(t.album)}">${escapeHtml(t.album || '—')}</span>
    <span class="c-time">${fmtDuration(t.duration_ms)}</span>
    <span class="c-open">
      <button class="open-folder" data-action="next" title="Tocar em seguida" aria-label="Tocar em seguida"><svg viewBox="0 0 24 24"><path d="M3 5h12v2H3zM3 9h12v2H3zM3 13h7v2H3zM17 9h2v3h3v2h-3v3h-2v-3h-3v-2h3z"/></svg></button>
      <button class="open-folder" data-action="open" title="Abrir na pasta" aria-label="Abrir na pasta"><svg viewBox="0 0 24 24"><path d="M10 4H4a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-8l-2-2z"/></svg></button>
    </span>`;
  rowById.set(t.id, row);
  return row;
}

function renderTracks() {
  const list = $('list');
  list.innerHTML = '';
  rowById.clear();
  activeRowId = currentTrack() ? currentTrack().id : null;
  renderedCount = 0;
  $('empty').hidden = state.tracks.length > 0;
  if (!state.tracks.length) return;
  appendTracks();
}

function appendTracks() {
  if (renderedCount >= state.tracks.length) return;
  const end = Math.min(renderedCount + RENDER_CHUNK, state.tracks.length);
  const frag = document.createDocumentFragment();
  for (let i = renderedCount; i < end; i++) {
    frag.appendChild(createTrackRow(state.tracks[i], i));
  }
  $('list').appendChild(frag);
  renderedCount = end;
}

function ensureRendered(index) {
  while (renderedCount <= index && renderedCount < state.tracks.length) {
    appendTracks();
  }
}

function updateActiveRows() {
  const cur = currentTrack();
  const id = cur ? cur.id : null;
  const prev = activeRowId ? rowById.get(activeRowId) : null;
  const next = id ? rowById.get(id) : null;

  // Só as duas linhas que mudam são tocadas: com a biblioteca inteira
  // renderizada (milhares de linhas) isso deixa de ser O(n) por play/pause.
  if (prev && prev !== next) {
    prev.classList.remove('active', 'playing');
    const num = prev.querySelector('.c-num');
    if (num) num.textContent = Number(prev.dataset.index) + 1;
  }
  if (next) {
    next.classList.add('active');
    next.classList.toggle('playing', !audio.paused);
    const num = next.querySelector('.c-num');
    if (num) num.textContent = '♪';
  }
  activeRowId = id;
}

function updateCrumb() {
  const crumb = $('crumb');
  let label = 'Biblioteca';
  if (state.artist) label = 'Artista: ' + state.artist;
  else if (state.album) label = 'Álbum: ' + state.album;
  else if (state.q) label = 'Busca: ' + state.q;

  crumb.textContent = label;
  if (state.artist || state.album || state.q) {
    const btn = document.createElement('button');
    btn.className = 'clear';
    btn.textContent = 'limpar';
    btn.addEventListener('click', () => {
      state.artist = '';
      state.album = '';
      state.q = '';
      $('q').value = '';
      updateActiveFilters();
      loadTracks();
    });
    crumb.appendChild(btn);
  }
}

function updateHash() {
  const hash = state.detail
    ? '#/' + state.detail.kind + '/' + encodeURIComponent(state.detail.name)
    : '';
  const target = hash || location.pathname + location.search;
  if (location.hash !== hash) {
    history.replaceState(null, '', target);
  }
}

function restoreFromHash() {
  const raw = location.hash.replace(/^#\/?/, '');
  if (!raw) return;
  const parts = raw.split('/');
  const kind = parts.shift();
  const name = decodeURIComponent(parts.join('/'));
  if (!name || (kind !== 'artist' && kind !== 'album')) return;

  let coverId = '';
  let artist = '';
  if (kind === 'album') {
    const alb = (state.albums || []).find((a) => a.name === name);
    if (alb) {
      coverId = alb.cover_id;
      artist = alb.artist;
    }
  }
  state.detail = { kind, name, coverId, artist };
  state.artist = kind === 'artist' ? name : '';
  state.album = kind === 'album' ? name : '';
}

function openDetail(kind, name, opts) {
  opts = opts || {};
  state.detail = { kind, name, coverId: opts.coverId || '', artist: opts.artist || '' };
  state.q = '';
  state.field = '';
  $('q').value = '';
  $('searchField').value = '';
  state.artist = kind === 'artist' ? name : '';
  state.album = kind === 'album' ? name : '';
  updateHash();
  loadTracks();
  $('content').scrollTop = 0;
}

function closeDetail() {
  state.detail = null;
  state.artist = '';
  state.album = '';
  updateHash();
  loadTracks();
}

function renderDetail() {
  const d = state.detail;
  const box = $('detail');
  if (!d) {
    box.hidden = true;
    $('crumb').hidden = false;
    return;
  }
  box.hidden = false;
  $('crumb').hidden = true;

  $('detailKind').textContent = d.kind === 'album' ? 'Álbum' : 'Artista';
  $('detailTitle').textContent = d.name;

  const count = state.tracks.length;
  const dur = state.tracks.reduce((a, t) => a + (t.duration_ms || 0), 0);
  const artists = [...new Set(state.tracks.map((t) => t.artist).filter(Boolean))];
  const prefix = d.kind === 'album' && artists.length ? artists.join(', ') + ' · ' : '';
  $('detailMeta').textContent = `${prefix}${count} faixas · ${fmtTotal(dur)}`;

  const wrap = $('detailCover');
  wrap.innerHTML = '';
  const coverId = d.coverId || (state.tracks.find((t) => t.has_cover) || {}).id || '';
  if (coverId) {
    const img = document.createElement('img');
    img.alt = '';
    img.decoding = 'async';
    img.onload = () => img.classList.add('ready');
    img.src = '/api/cover/' + encodeURIComponent(coverId) + (d.kind === 'album' ? '?size=600' : '?thumb=1');
    wrap.appendChild(img);
  } else {
    wrap.textContent = '♫';
  }
}

function playDetail(forceShuffle) {
  if (!state.tracks.length) return;
  const list = state.tracks.slice();
  state.shuffleBase = state.shuffle || forceShuffle ? list.slice() : null;
  if (forceShuffle) {
    state.shuffle = true;
    state.queue = shuffled(list);
  } else if (state.shuffle) {
    // Aleatório ligado: a primeira toca em ordem e o resto vem embaralhado.
    state.queue = [list[0]].concat(shuffled(list.slice(1)));
  } else {
    state.queue = list;
  }
  state.queuePos = 0;
  updateShuffleUI();
  renderQueue();
  playQueuePos(0);
}

function currentTrack() {
  if (state.queuePos < 0 || state.queuePos >= state.queue.length) return null;
  return state.queue[state.queuePos];
}

function isCurrent(t) {
  const cur = currentTrack();
  return !!cur && !!t && cur.id === t.id;
}

// ---- Cache local das faixas (prefetch) ------------------------------------
// Guarda o arquivo inteiro num Blob para a faixa sobreviver a uma queda curta
// de rede. É só otimização: qualquer falha no caminho é ignorada.
const PREFETCH_MAX = 4; // faixas
// Teto agregado de memória: o cache inteiro (não cada faixa) não passa disso.
// Com 120 MB cabem 4 FLACs grandes ou muitas dezenas de MP3.
const PREFETCH_TOTAL_BYTES = 120 * 1024 * 1024;
const blobURLs = new Map(); // id -> objectURL
// playingId é a faixa cujo blob está no <audio> (pode divergir de currentTrack
// após remover a faixa atual da fila): nunca pode ser despejada.
let playingId = '';
const blobBytes = new Map(); // id -> tamanho do blob (para o teto agregado)
const prefetching = new Map(); // id -> AbortController do download em andamento
const prefetchOrder = []; // ordem LRU (mais antigo primeiro)
let prefetchBytes = 0; // soma dos blobs guardados
// Teto de downloads simultâneos: pular faixas rápido não pode abrir uma dúzia
// de fetch()s competindo com a faixa que está tocando.
const PREFETCH_INFLIGHT = 2;
let prefetchCurrentTimer = null; // agenda o prefetch da faixa que está tocando

function streamURL(t) {
  return '/api/stream/' + encodeURIComponent(t.id);
}

function cachedSrc(t) {
  return (t && blobURLs.get(t.id)) || '';
}

// Remove um blob do cache revogando a URL (usado na LRU e em erro de decode).
function dropCached(id) {
  const url = blobURLs.get(id);
  if (url) URL.revokeObjectURL(url);
  blobURLs.delete(id);
  prefetchBytes = Math.max(0, prefetchBytes - (blobBytes.get(id) || 0));
  blobBytes.delete(id);
  // Pode haver id repetido na ordem se um download antigo terminou depois de
  // um mais novo: limpa todas as ocorrências para a LRU não desalinhar.
  for (let i = prefetchOrder.indexOf(id); i >= 0; i = prefetchOrder.indexOf(id)) {
    prefetchOrder.splice(i, 1);
  }
}

// oldestEvictable devolve a entrada mais antiga que não seja a faixa atual
// (revogar o blob em reprodução quebraria o áudio).
function oldestEvictable() {
  const cur = currentTrack();
  return prefetchOrder.find((id) => id !== playingId && (!cur || id !== cur.id)) || '';
}

// makeRoom despeja as faixas mais antigas antes de baixar uma nova, para o
// cache nunca passar do teto agregado nem do número de faixas.
function makeRoom(bytes) {
  // Não adianta despejar o cache inteiro por uma faixa que nunca caberia.
  if (bytes > PREFETCH_TOTAL_BYTES) return;
  while (prefetchOrder.length >= PREFETCH_MAX ||
         (bytes > 0 && prefetchBytes + bytes > PREFETCH_TOTAL_BYTES)) {
    const victim = oldestEvictable();
    if (!victim) return; // só sobrou a faixa atual: não dá para abrir espaço
    dropCached(victim);
  }
}

function trimPrefetch() {
  const cur = currentTrack();
  if (cur) {
    // A faixa atual nunca é descartada: vira a mais recente na LRU.
    const i = prefetchOrder.indexOf(cur.id);
    if (i >= 0) {
      prefetchOrder.splice(i, 1);
      prefetchOrder.push(cur.id);
    }
  }
  while (prefetchOrder.length > PREFETCH_MAX) {
    const victim = oldestEvictable();
    if (!victim) break;
    dropCached(victim);
  }
  while (prefetchBytes > PREFETCH_TOTAL_BYTES && prefetchOrder.length) {
    const victim = oldestEvictable();
    if (!victim) break;
    dropCached(victim);
  }
}

function prefetchAllowed() {
  const conn = navigator.connection;
  if (!conn) return true;
  if (conn.saveData) return false;
  // 2G/slow-2G: baixar a faixa inteira competiria com o próprio streaming.
  return !/^((slow-)?2g)$/.test(conn.effectiveType || '');
}

async function prefetchTrack(t) {
  if (!t || !t.id) return;
  if (blobURLs.has(t.id) || prefetching.has(t.id)) return;
  // Faixa maior que o orçamento inteiro nunca entra: não caberia de jeito nenhum.
  if (t.size > PREFETCH_TOTAL_BYTES) return;
  if (prefetching.size >= PREFETCH_INFLIGHT) return;
  if (!prefetchAllowed()) return;

  // Abre espaço ANTES do download (t.size é estimativa; trimPrefetch ajusta
  // depois com o tamanho real do blob).
  makeRoom(t.size);

  const ctl = new AbortController();
  prefetching.set(t.id, ctl);
  try {
    const res = await fetch(streamURL(t), { credentials: 'same-origin', signal: ctl.signal });
    if (!res.ok) return;
    const blob = await res.blob();
    if (!blob.size) return;
    // Se já existia blob para esta faixa (download anterior terminou depois),
    // revoga o antigo antes de trocar, senão o objectURL vaza.
    if (blobURLs.has(t.id)) dropCached(t.id);
    blobURLs.set(t.id, URL.createObjectURL(blob));
    blobBytes.set(t.id, blob.size);
    prefetchBytes += blob.size;
    if (!prefetchOrder.includes(t.id)) prefetchOrder.push(t.id);
    trimPrefetch();
  } catch (_) {
    // Prefetch é otimização: falhou ou foi abortado, toca pela rede normalmente.
  } finally {
    // Só apaga se ainda for ESTE download: outro pode ter sido agendado para a
    // mesma faixa enquanto este estava em voo.
    if (prefetching.get(t.id) === ctl) prefetching.delete(t.id);
  }
}

// abortPrefetch cancela downloads que não interessam mais (troca de faixa) e
// evita que eles continuem ocupando banda.
function abortPrefetch(keepIds) {
  for (const [id, ctl] of prefetching) {
    if (keepIds && keepIds.has(id)) continue;
    ctl.abort();
    prefetching.delete(id);
  }
}

function nextInQueue() {
  if (!state.queue.length || state.queuePos < 0) return null;
  return state.queue[(state.queuePos + 1) % state.queue.length] || null;
}

// ---- Recuperação automática de rede ---------------------------------------
let recoverTimer = null;
let recoverTries = 0;
let resumeAt = 0;
let playingSince = 0;

// wantsPlay é a intenção do usuário ("eu mandei tocar"). Vem de comandos
// explícitos (botões e Media Session) e é confirmado pelo evento 'playing'.
// Nunca é derivado de 'pause': uma queda de rede também pausa o elemento, e
// usar isso como sinal faria a recuperação desistir — ou retomar o que o
// usuário pausou.
let wantsPlay = false;

function showNetState(text) {
  const el = $('netState');
  if (!el) return;
  el.textContent = text;
  el.hidden = false;
}

function hideNetState() {
  const el = $('netState');
  if (!el) return;
  el.hidden = true;
  el.textContent = '';
}

function cancelRecovery() {
  clearTimeout(recoverTimer);
  recoverTimer = null;
}

// Reagenda o src atual com backoff, guardando a posição para retomar depois.
function retryPlayback() {
  const t = currentTrack();
  // Sem intenção de tocar (usuário pausou) não há o que recuperar.
  if (!t || !audio.src || !wantsPlay) return;
  cancelRecovery();
  if (recoverTries > 6) {
    showNetState('sem conexão');
    return;
  }
  const delay = [400, 800, 1600, 3000, 5000, 5000][Math.min(recoverTries, 5)];
  resumeAt = audio.currentTime || resumeAt;
  recoverTries++;
  showNetState('reconectando…');
  recoverTimer = setTimeout(() => {
    recoverTimer = null;
    const cur = currentTrack();
    if (!cur) return;
    const src = cachedSrc(cur);
    playingId = cur.id;
    audio.src = src || (streamURL(cur) + '?r=' + recoverTries);
    audio.dataset.cached = src ? '1' : '';
    audio.play().catch(() => {});
  }, delay);
}

function playQueuePos(pos) {
  if (pos < 0 || pos >= state.queue.length) {
    toast('Faixa não está na fila');
    return;
  }
  // Troca manual de faixa descarta a tentativa de recuperação em andamento e
  // o "pausar após esta faixa" (a intenção era a faixa anterior).
  cancelRecovery();
  recoverTries = 0;
  resumeAt = 0;
  hideNetState();
  if (state.pauseAfter) {
    state.pauseAfter = false;
    updatePauseAfterUI();
  }
  wantsPlay = true;
  state.queuePos = pos;
  const t = state.queue[pos];
  if (!t) return;
  // Downloads antigos não interessam mais: só a faixa nova e a próxima.
  abortPrefetch(new Set([t.id, (nextInQueue() || {}).id]));
  const cached = cachedSrc(t);
  playingId = t.id;
  audio.src = cached || streamURL(t);
  audio.dataset.cached = cached ? '1' : '';
  audio.play().catch(() => {});
  updateNow(t);
  const idx = state.tracks.findIndex((x) => x.id === t.id);
  if (idx >= 0) ensureRendered(idx);
  updateActiveRows();
  ensureQueueRendered(pos);
  updateQueueActive();
  savePlayerState();
}

function playIndex(i) {
  if (i < 0 || i >= state.tracks.length) return;
  state.queue = state.tracks.slice();
  state.queuePos = i;
  state.shuffleBase = state.shuffle ? state.queue.slice() : null;
  if (state.shuffle) {
    // Histórico até a faixa clicada fica; o que vem depois é embaralhado.
    state.queue = state.queue.slice(0, i + 1).concat(shuffled(state.queue.slice(i + 1)));
  }
  renderQueue();
  playQueuePos(i);
}

function togglePlay() {
  if (!audio.src) {
    if (state.queue.length) playQueuePos(state.queuePos >= 0 ? state.queuePos : 0);
    else if (state.tracks.length) playIndex(0);
    return;
  }
  if (audio.paused) {
    wantsPlay = true;
    // Depois de um erro fatal o elemento só volta a tocar com o src recarregado.
    if (audio.error && currentTrack()) {
      const t = currentTrack();
      const cached = cachedSrc(t);
      recoverTries = 0;
      playingId = t.id;
      audio.src = cached || streamURL(t);
      audio.dataset.cached = cached ? '1' : '';
    }
    audio.play().catch(() => {});
  } else {
    wantsPlay = false;
    resumeAt = 0;
    audio.pause();
    cancelRecovery();
    hideNetState();
  }
}

function next() {
  // Avançar na mão cancela o "pausar após esta faixa": a intenção era o fim
  // natural da faixa que estava tocando.
  if (state.pauseAfter) {
    state.pauseAfter = false;
    updatePauseAfterUI();
  }
  if (!state.queue.length) {
    toast('Nada na fila para avançar');
    return;
  }
  if (state.queue.length === 1) {
    toast('Só esta faixa na fila — recomeçando');
    playQueuePos(0);
    return;
  }
  playQueuePos((state.queuePos + 1) % state.queue.length);
}

function prev() {
  if (!state.queue.length) return;
  if (audio.currentTime > 3) {
    audio.currentTime = 0;
    return;
  }
  playQueuePos((state.queuePos - 1 + state.queue.length) % state.queue.length);
}

// ---- Edição da fila --------------------------------------------------------

// refreshQueue redesenha a fila preservando o scroll. A lista é paginada em
// blocos (appendQueue), então reconstruir do zero é o caminho simples.
function refreshQueue() {
  const ul = $('npQueueList');
  const top = ul ? ul.scrollTop : 0;
  renderQueue();
  if (ul) ul.scrollTop = top;
  if (state.queuePos >= 0) ensureQueueRendered(state.queuePos);
  updateQueueActive();
  updateActiveRows();
  updateNextLabel();
  savePlayerState();
}

function queueSnapshot() {
  return { queue: state.queue.slice(), queuePos: state.queuePos };
}

function restoreQueue(snap) {
  if (!snap) return;
  state.queue = snap.queue.slice();
  const at = playingId ? state.queue.findIndex((t) => t.id === playingId) : -1;
  state.queuePos = at >= 0 ? at : snap.queuePos;
  refreshQueue();
}

// queueNextTrack devolve a próxima faixa que vai tocar (o next faz wrap).
function queueNextTrack() {
  if (!state.queue.length || state.queuePos < 0) return null;
  if (state.queue.length === 1) return null;
  return state.queue[(state.queuePos + 1) % state.queue.length] || null;
}

function updateNextLabel() {
  const el = $('npNextLabel');
  if (!el) return;
  const nxt = queueNextTrack();
  el.textContent = nxt ? 'A seguir: ' + (nxt.title || nxt.id) : '';
}

// insertNext põe `tracks` (na ordem dada) logo depois da faixa atual. Faixas
// que já estavam na fila são movidas, não duplicadas.
function insertNext(tracks) {
  if (!Array.isArray(tracks)) return;
  tracks = tracks.filter((t) => t && t.id);
  if (!tracks.length) return;
  const cur = currentTrack();
  if (!cur) {
    // Sem faixa atual não existe "depois": toca a lista a partir do início.
    state.queue = tracks.slice();
    state.queuePos = 0;
    renderQueue();
    playQueuePos(0);
    return;
  }
  const moving = new Set(tracks.map((t) => t.id));
  const add = tracks.filter((t) => t.id !== cur.id);
  if (!add.length) return;
  const kept = state.queue.filter((t) => t.id === cur.id || !moving.has(t.id));
  const curIdx = kept.findIndex((t) => t.id === cur.id);
  const at = (curIdx >= 0 ? curIdx : state.queuePos) + 1;
  state.queue = kept.slice(0, at).concat(add, kept.slice(at));
  state.queuePos = curIdx >= 0 ? curIdx : at - 1;
  refreshQueue();
  toast(
    add.length > 1 ? add.length + ' faixas em seguida' : 'Em seguida: ' + shortTitle(add[0]),
    { label: 'Ver fila', fn: openNowView }
  );
}

// appendToQueue manda as faixas para o fim da fila (também movendo, nunca
// duplicando). É o "adicionar à fila" do YouTube Music, par do "em seguida".
function appendToQueue(tracks) {
  if (!Array.isArray(tracks)) return;
  tracks = tracks.filter((t) => t && t.id);
  if (!tracks.length) return;
  const cur = currentTrack();
  if (!cur) {
    state.queue = tracks.slice();
    state.queuePos = 0;
    renderQueue();
    playQueuePos(0);
    return;
  }
  const moving = new Set(tracks.map((t) => t.id));
  const add = tracks.filter((t) => t.id !== cur.id);
  if (!add.length) return;
  const kept = state.queue.filter((t) => t.id === cur.id || !moving.has(t.id));
  state.queuePos = kept.findIndex((t) => t.id === cur.id);
  state.queue = kept.concat(add);
  refreshQueue();
  toast(
    add.length > 1 ? add.length + ' faixas ao fim da fila' : 'Ao fim da fila: ' + shortTitle(add[0]),
    { label: 'Ver fila', fn: openNowView }
  );
}

// removeFromQueue tira a faixa da fila. Se for a que está tocando, o áudio
// segue normalmente (o próximo item assume o índice) — só a lista muda.
function removeFromQueue(pos) {
  if (pos < 0 || pos >= state.queue.length) return;
  const snap = queueSnapshot();
  const t = state.queue[pos];
  state.queue.splice(pos, 1);
  if (pos < state.queuePos) {
    state.queuePos--;
  } else if (pos === state.queuePos) {
    if (!state.queue.length) state.queuePos = -1;
    else if (state.queuePos >= state.queue.length) state.queuePos = state.queue.length - 1;
  }
  refreshQueue();
  toast('Removida da fila: ' + shortTitle(t), { label: 'Desfazer', fn: () => restoreQueue(snap) });
}

// moveToNext leva um item da fila para logo depois da faixa atual.
function moveToNext(pos) {
  const cur = currentTrack();
  if (!cur || pos < 0 || pos >= state.queue.length || pos === state.queuePos) return;
  const t = state.queue[pos];
  const before = state.queuePos;
  state.queue.splice(pos, 1);
  const curIdx = state.queue.findIndex((x) => x.id === cur.id);
  if (curIdx < 0) {
    // Faixa atual não está mais na fila (removida durante a edição): devolve
    // o item ao lugar de origem em vez de perdê-lo.
    state.queue.splice(pos, 0, t);
    state.queuePos = before;
    return;
  }
  state.queue.splice(curIdx + 1, 0, t);
  state.queuePos = curIdx;
  refreshQueue();
  toast('Em seguida: ' + shortTitle(t), { label: 'Ver fila', fn: openNowView });
}

function shuffled(arr) {
  const a = arr.slice();
  for (let i = a.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [a[i], a[j]] = [a[j], a[i]];
  }
  return a;
}

function toggleShuffle() {
  const cur = currentTrack();
  state.shuffle = !state.shuffle;

  if (state.shuffle) {
    // Aleatório trabalha sobre a fila atual (não sobre a lista da tela): o
    // conjunto de faixas não muda, só a ordem do que ainda vai tocar. O que já
    // passou fica para trás para o "anterior" continuar fazendo sentido.
    if (!state.shuffleBase) state.shuffleBase = state.queue.slice();
    if (state.queue.length) {
      const head = state.queuePos >= 0 ? state.queue.slice(0, state.queuePos) : [];
      const tailFrom = state.queuePos >= 0 ? state.queuePos + 1 : 0;
      const tail = shuffled(state.queue.slice(tailFrom));
      state.queue = cur ? head.concat([cur], tail) : shuffled(state.queue.slice());
      state.queuePos = cur ? head.length : -1;
    }
  } else {
    restoreShuffleOrder(cur);
  }

  updateShuffleUI();
  refreshQueue();
  savePlayerState();
}

// restoreShuffleOrder devolve a fila à ordem de quando o aleatório foi ligado,
// mantendo edições posteriores (faixas removidas não voltam; novas vão ao fim).
function restoreShuffleOrder(cur) {
  const base = state.shuffleBase;
  state.shuffleBase = null;
  if (!base || !base.length) return;
  const order = new Map(base.map((t, i) => [t.id, i]));
  const atual = new Map(state.queue.map((t, i) => [t.id, i]));
  state.queue = state.queue.slice().sort((a, b) => {
    const ia = order.has(a.id) ? order.get(a.id) : Number.MAX_SAFE_INTEGER;
    const ib = order.has(b.id) ? order.get(b.id) : Number.MAX_SAFE_INTEGER;
    if (ia !== ib) return ia - ib;
    return (atual.get(a.id) || 0) - (atual.get(b.id) || 0);
  });
  if (cur) {
    const pos = state.queue.findIndex((t) => t.id === cur.id);
    if (pos >= 0) state.queuePos = pos;
  }
}

function updateShuffleUI() {
  $('shuffle').classList.toggle('active', state.shuffle);
  $('npShuffle').classList.toggle('active', state.shuffle);
}

// ---- Pausar após a faixa atual ---------------------------------------------
// Modo de uma vez só (como no Supersonic): pausa no fim natural da faixa e
// volta ao normal. Avançar na mão também cancela.
function updatePauseAfterUI() {
  const btn = $('pauseAfter');
  if (!btn) return;
  btn.classList.toggle('active', state.pauseAfter);
  btn.setAttribute('aria-pressed', state.pauseAfter ? 'true' : 'false');
}

on('pauseAfter', 'click', () => {
  state.pauseAfter = !state.pauseAfter;
  updatePauseAfterUI();
  toast(state.pauseAfter ? 'Vou pausar após esta faixa' : 'Pausa após a faixa desativada');
});

// ---- Menu de contexto (toque longo / botão direito) ------------------------
let ctxShownAt = 0;

function hideContextMenu() {
  const menu = $('ctxMenu');
  if (menu) menu.hidden = true;
}

function showContextMenu(items, x, y) {
  const menu = $('ctxMenu');
  if (!menu || !items.length) return;
  menu.innerHTML = '';
  for (const item of items) {
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.className = 'ctx-item' + (item.danger ? ' danger' : '');
    btn.setAttribute('role', 'menuitem');
    btn.textContent = item.label;
    btn.addEventListener('click', (e) => {
      e.stopPropagation();
      hideContextMenu();
      item.onSelect();
    });
    menu.appendChild(btn);
  }
  menu.hidden = false;
  const rect = menu.getBoundingClientRect();
  const left = Math.max(8, Math.min(x, window.innerWidth - rect.width - 8));
  const top = Math.max(8, Math.min(y, window.innerHeight - rect.height - 8));
  menu.style.left = left + 'px';
  menu.style.top = top + 'px';
  ctxShownAt = Date.now();
}

document.addEventListener('pointerdown', (e) => {
  const menu = $('ctxMenu');
  if (!menu || menu.hidden) return;
  if (Date.now() - ctxShownAt < 150) return; // o mesmo toque que abriu
  if (!e.target.closest('#ctxMenu')) hideContextMenu();
}, true);
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') hideContextMenu();
});
window.addEventListener('resize', hideContextMenu);
on('npQueueList', 'scroll', hideContextMenu, { passive: true });

// attachLongPress abre o menu depois de 500 ms com o dedo parado. Um clique
// logo depois é engolido para não tocar a faixa sem querer.
function attachLongPress(container, selector, buildItems) {
  let timer = null;
  let startX = 0;
  let startY = 0;
  let suppressClickUntil = 0;

  container.addEventListener('pointerdown', (e) => {
    if (e.button !== undefined && e.button !== 0) return;
    const item = e.target.closest(selector);
    if (!item) return;
    // Botões e a alça de arrastar têm ação própria; não abrem o menu.
    if (e.target.closest('button') || e.target.closest('.q-num')) return;
    startX = e.clientX;
    startY = e.clientY;
    clearTimeout(timer);
    // Soltar/derrubar o ponteiro fora do container também cancela.
    window.addEventListener('pointerup', cancel, { once: true });
    window.addEventListener('pointercancel', cancel, { once: true });
    timer = setTimeout(() => {
      timer = null;
      const items = buildItems(item);
      if (!items.length) return;
      suppressClickUntil = Date.now() + 700;
      showContextMenu(items, startX, startY);
      if (navigator.vibrate) navigator.vibrate(10);
    }, 500);
  });

  const cancel = () => {
    if (timer) {
      clearTimeout(timer);
      timer = null;
    }
  };
  container.addEventListener('pointermove', (e) => {
    if (!timer) return;
    if (Math.abs(e.clientX - startX) > 10 || Math.abs(e.clientY - startY) > 10) cancel();
  });
  container.addEventListener('pointerup', cancel);
  container.addEventListener('pointercancel', cancel);
  container.addEventListener('pointerleave', cancel);
  container.addEventListener('scroll', cancel, { passive: true });

  container.addEventListener('click', (e) => {
    if (Date.now() < suppressClickUntil) {
      e.stopPropagation();
      e.preventDefault();
    }
  }, true);

  container.addEventListener('contextmenu', (e) => {
    const item = e.target.closest(selector);
    if (!item) return;
    e.preventDefault();
    suppressClickUntil = Date.now() + 700;
    showContextMenu(buildItems(item), e.clientX, e.clientY);
  });
}

function albumLinkItems(t) {
  const items = [];
  if (t.album) {
    const alb = (state.albums || []).find((a) => a.name === t.album);
    items.push({
      label: 'Ir para o álbum',
      onSelect: () => {
        closeNowView();
        openDetail('album', t.album, { coverId: (alb && alb.cover_id) || '', artist: (alb && alb.artist) || t.artist });
      },
    });
  }
  if (t.artist) {
    items.push({
      label: 'Ir para o artista',
      onSelect: () => {
        closeNowView();
        openDetail('artist', t.artist);
      },
    });
  }
  return items;
}

attachLongPress($('list'), '.track', (row) => {
  const t = state.tracks[Number(row.dataset.index)];
  if (!t) return [];
  return [
    { label: 'Tocar em seguida', onSelect: () => insertNext([t]) },
    { label: 'Adicionar ao fim da fila', onSelect: () => appendToQueue([t]) },
    { label: 'Abrir na pasta', onSelect: () => openInFolder(t.id, t) },
    ...albumLinkItems(t),
  ];
});

attachLongPress($('npQueueList'), 'li[data-pos]', (li) => {
  const pos = Number(li.dataset.pos);
  const t = state.queue[pos];
  if (!t) return [];
  return [
    { label: 'Tocar em seguida', onSelect: () => moveToNext(pos) },
    { label: 'Remover da fila', danger: true, onSelect: () => removeFromQueue(pos) },
    { label: 'Abrir na pasta', onSelect: () => openInFolder(t.id, t) },
    ...albumLinkItems(t),
  ];
});

// ---- Reordenar a fila arrastando ------------------------------------------
// O número da faixa é a alça: arrastar pelo número move o item. Só a parte já
// renderizada pode ser arrastada, então o índice alvo é sempre < queueRendered.
let queueDrag = null;
let suppressQueueClickUntil = 0;

function queueDragEnd() {
  window.removeEventListener('pointermove', queueDragMove);
  window.removeEventListener('pointerup', queueDragEnd);
  window.removeEventListener('pointercancel', queueDragEnd);
  document.removeEventListener('visibilitychange', queueDragEnd);
  const drag = queueDrag;
  queueDrag = null;
  if (!drag) return;
  drag.li.classList.remove('dragging');
  const ul = $('npQueueList');
  if (!ul) return;
  if (!drag.moved) return;
  const ids = [...ul.querySelectorAll('li[data-id]')].map((li) => li.dataset.id);
  const from = state.queue.findIndex((t) => t.id === drag.id);
  const to = ids.indexOf(drag.id);
  if (from < 0 || to < 0 || from === to) {
    refreshQueue();
    return;
  }
  const cur = currentTrack();
  const [moved] = state.queue.splice(from, 1);
  state.queue.splice(to, 0, moved);
  state.queuePos = cur ? state.queue.findIndex((t) => t.id === cur.id) : state.queuePos;
  suppressQueueClickUntil = Date.now() + 400;
  refreshQueue();
}

function queueDragMove(e) {
  const drag = queueDrag;
  if (!drag) return;
  // Só o ponteiro que iniciou o arrasto manda; linha removida do DOM encerra.
  if (drag.pointerId !== undefined && e.pointerId !== undefined && e.pointerId !== drag.pointerId) return;
  if (!drag.li.isConnected) {
    queueDragEnd();
    return;
  }
  const ul = $('npQueueList');
  if (!ul) return;
  const items = [...ul.querySelectorAll('li[data-pos]')].filter((li) => li !== drag.li);
  let before = null;
  for (const li of items) {
    const r = li.getBoundingClientRect();
    if (e.clientY < r.top + r.height / 2) {
      before = li;
      break;
    }
  }
  if (before) {
    if (before.previousElementSibling !== drag.li) {
      ul.insertBefore(drag.li, before);
      drag.moved = true;
    }
  } else if (ul.lastElementChild !== drag.li) {
    ul.appendChild(drag.li);
    drag.moved = true;
  }
  // Autoscroll perto das bordas para alcançar itens fora da área visível.
  if (e.clientY < 90) ul.scrollTop -= 12;
  else if (e.clientY > window.innerHeight - 90) ul.scrollTop += 12;
}

on('npQueueList', 'pointerdown', (e) => {
  const num = e.target.closest('.q-num');
  if (!num) return;
  const li = num.closest('li[data-pos]');
  if (!li || !li.dataset.id) return;
  e.preventDefault();
  hideContextMenu();
  queueDrag = { li, id: li.dataset.id, moved: false, pointerId: e.pointerId };
  li.classList.add('dragging');
  if (li.setPointerCapture) {
    try { li.setPointerCapture(e.pointerId); } catch (_) {}
  }
  // Soltar fora da janela, trocar de aba ou perder a captura encerram o
  // arrasto; sem isso os listeners ficariam presos e o mouse moveria a fila.
  li.addEventListener('lostpointercapture', queueDragEnd, { once: true });
  document.addEventListener('visibilitychange', queueDragEnd, { once: true });
  window.addEventListener('pointermove', queueDragMove);
  window.addEventListener('pointerup', queueDragEnd);
  window.addEventListener('pointercancel', queueDragEnd);
});

const PLAYER_KEY = 'gmp.player';
let saveTimer = null;

// Grava o estado com debounce para não serializar a fila a cada troca de faixa.
function savePlayerState() {
  clearTimeout(saveTimer);
  saveTimer = setTimeout(flushPlayerState, 500);
}

function flushPlayerState() {
  clearTimeout(saveTimer);
  try {
    localStorage.setItem(PLAYER_KEY, JSON.stringify({
      volume: audio.volume,
      shuffle: state.shuffle,
      base: state.shuffleBase ? state.shuffleBase.map((t) => t.id) : null,
      queue: state.queue.map((t) => t.id),
      pos: state.queuePos,
    }));
  } catch (_) {}
}

window.addEventListener('beforeunload', flushPlayerState);

function restorePlayerState() {
  let saved = null;
  try {
    saved = JSON.parse(localStorage.getItem(PLAYER_KEY) || 'null');
  } catch (_) {}
  if (!saved) return;

  if (typeof saved.volume === 'number') {
    audio.volume = Math.min(1, Math.max(0, saved.volume));
    $('vol').value = Math.round(audio.volume * 100);
  }
  if (typeof saved.shuffle === 'boolean') {
    state.shuffle = saved.shuffle;
    updateShuffleUI();
  }
  if (Array.isArray(saved.queue) && saved.queue.length) {
    const byId = new Map(state.tracks.map((t) => [t.id, t]));
    const queue = saved.queue.map((id) => byId.get(id)).filter(Boolean);
    if (queue.length) {
      state.queue = queue;
      state.queuePos = Math.min(Math.max(0, saved.pos | 0), queue.length - 1);
      const cur = state.queue[state.queuePos];
      const cached = cachedSrc(cur);
      audio.src = cached || streamURL(cur);
      audio.dataset.cached = cached ? '1' : '';
      updateNow(cur);
      audio.load();
      // Sem blob ainda: baixa em background sem bloquear o carregamento.
      if (!cached) prefetchTrack(cur);
      if (Array.isArray(saved.base) && saved.base.length) {
        state.shuffleBase = saved.base.map((id) => byId.get(id)).filter(Boolean);
      }
      updateActiveRows();
      renderQueue();
    }
  }
}

function updateMediaSession(t) {
  if (!('mediaSession' in navigator) || typeof MediaMetadata === 'undefined') return;
  const artwork = t.has_cover
    ? [{ src: '/api/cover/' + encodeURIComponent(t.id), sizes: '512x512', type: 'image/jpeg' }]
    : [];
  navigator.mediaSession.metadata = new MediaMetadata({
    title: t.title || '',
    artist: t.artist || '',
    album: t.album || '',
    artwork,
  });
}

function updateNow(t) {
  $('nowTitle').textContent = t.title || '—';
  $('nowArtist').textContent = [t.artist, t.album].filter(Boolean).join(' · ');
  $('npTitle').textContent = t.title || '—';
  $('npArtist').textContent = t.artist || '';
  $('npAlbum').textContent = t.album || '';

  const base = t.has_cover ? '/api/cover/' + encodeURIComponent(t.id) : '';
  [['cover', '?thumb=1'], ['npCover', '?size=600']].forEach(([elId, suffix]) => {
    const img = $(elId);
    img.classList.remove('ready');
    img.onerror = () => img.classList.remove('ready');
    if (base) {
      img.onload = () => img.classList.add('ready');
      img.src = base + suffix;
    } else {
      img.removeAttribute('src');
    }
  });
  document.title = t.title ? `${t.title} — ${t.artist ? t.artist + ' · ' : ''}go-music-player` : 'go-music-player';
  updateNextLabel();
  updateMediaSession(t);
}

function setPlayIcon() {
  const playing = !audio.paused;
  $('playPause').classList.toggle('playing', playing);
  $('npPlay').classList.toggle('playing', playing);
  if ('mediaSession' in navigator) {
    navigator.mediaSession.playbackState = playing ? 'playing' : 'paused';
  }
  updateActiveRows();
}

const QUEUE_CHUNK = 80;
let queueRendered = 0;

function renderQueue() {
  updateNextLabel();
  const ul = $('npQueueList');
  const count = $('npQueueCount');
  if (count) count.textContent = state.queue.length ? `${state.queue.length} faixas` : '';
  if (!ul) return;
  if ($('nowView').hidden) {
    ul.innerHTML = '';
    queueRendered = 0;
    return;
  }
  ul.innerHTML = '';
  queueRendered = 0;
  if (!state.queue.length) {
    ul.innerHTML = '<li class="none">Fila vazia. Toque uma faixa ou use o modo aleatório.</li>';
    return;
  }
  appendQueue();
}

function appendQueue() {
  const ul = $('npQueueList');
  if (!ul || $('nowView').hidden || queueRendered >= state.queue.length) return;
  const end = Math.min(queueRendered + QUEUE_CHUNK, state.queue.length);
  const frag = document.createDocumentFragment();
  for (let i = queueRendered; i < end; i++) {
    const t = state.queue[i];
    const li = document.createElement('li');
    if (i === state.queuePos) li.classList.add('active');
    li.dataset.pos = i;
    li.dataset.id = t.id;
    li.innerHTML = `
      <span class="q-num">${i === state.queuePos ? '♪' : i + 1}</span>
      <span class="q-meta">
        <span class="q-title" title="${escapeHtml(t.title)}">${escapeHtml(t.title || '—')}</span>
        <span class="q-artist${t.artist ? ' link' : ''}" data-role="artist">${escapeHtml(t.artist || '')}</span>
      </span>
      <span class="q-time">${fmtDuration(t.duration_ms)}</span>
      <span class="q-actions">
        <button class="open-folder" data-action="qnext" title="Tocar em seguida" aria-label="Tocar em seguida"><svg viewBox="0 0 24 24"><path d="M3 5h12v2H3zM3 9h12v2H3zM3 13h7v2H3zM17 9h2v3h3v2h-3v3h-2v-3h-3v-2h3z"/></svg></button>
        <button class="open-folder" data-action="qremove" title="Remover da fila" aria-label="Remover da fila"><svg viewBox="0 0 24 24"><path d="M19 6.41 17.59 5 12 10.59 6.41 5 5 6.41 10.59 12 5 17.59 6.41 19 12 13.41 17.59 19 19 17.59 13.41 12z"/></svg></button>
        <button class="open-folder" data-action="open" title="Abrir na pasta" aria-label="Abrir na pasta"><svg viewBox="0 0 24 24"><path d="M10 4H4a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h16a2 2 0 0 0 2-2V8a2 2 0 0 0-2-2h-8l-2-2z"/></svg></button>
      </span>`;
    frag.appendChild(li);
  }
  ul.appendChild(frag);
  queueRendered = end;
}

// Preenche a fila até `pos` em blocos por tick. Renderizar 1800 <li> de uma
// vez (faixa no fim de uma fila grande) travava a thread principal.
let queueFillTimer = null;
let queueFillTarget = -1;

function ensureQueueRendered(pos) {
  if ($('nowView').hidden) return;
  queueFillTarget = Math.max(queueFillTarget, pos);
  if (queueFillTimer) return;
  const step = () => {
    queueFillTimer = null;
    if ($('nowView').hidden || queueRendered > queueFillTarget || queueRendered >= state.queue.length) {
      scrollActiveQueueItem();
      queueFillTarget = -1;
      return;
    }
    const before = queueRendered;
    appendQueue();
    if (queueRendered === before) {
      queueFillTarget = -1;
      return;
    }
    if (queueRendered > queueFillTarget) {
      scrollActiveQueueItem();
      queueFillTarget = -1;
      return;
    }
    queueFillTimer = setTimeout(step, 0);
  };
  queueFillTimer = setTimeout(step, 0);
}

function scrollActiveQueueItem() {
  const view = $('nowView');
  if (!view || view.hidden) return;
  const li = $('npQueueList').querySelector('li.active');
  if (li) li.scrollIntoView({ block: 'nearest' });
}

function updateQueueActive() {
  const ul = $('npQueueList');
  if (!ul) return;
  const items = ul.children;
  for (let i = 0; i < items.length; i++) {
    const li = items[i];
    if (!li.dataset.pos) continue;
    const pos = Number(li.dataset.pos);
    const active = pos === state.queuePos;
    li.classList.toggle('active', active);
    const num = li.querySelector('.q-num');
    if (num) num.textContent = active ? '♪' : pos + 1;
  }
}

audio.addEventListener('play', setPlayIcon);
audio.addEventListener('pause', setPlayIcon);
audio.addEventListener('ended', () => {
  if (state.pauseAfter) {
    state.pauseAfter = false;
    updatePauseAfterUI();
    audio.pause();
    toast('Pausado após a faixa');
    return;
  }
  next();
});
audio.addEventListener('playing', () => {
  resumeAt = 0;
  cancelRecovery();
  hideNetState();
  wantsPlay = true;
  playingSince = Date.now();
  // A próxima faixa entra em memória já; a atual só depois de alguns segundos
  // para não competir com o próprio streaming na largada (e nem tenta em 2G).
  prefetchTrack(nextInQueue());
  clearTimeout(prefetchCurrentTimer);
  // Um timer só: pular faixas rápido não pode acumular dezenas de timers.
  prefetchCurrentTimer = setTimeout(() => {
    prefetchCurrentTimer = null;
    if (!audio.paused) prefetchTrack(currentTrack());
  }, 4000);
});
audio.addEventListener('loadedmetadata', () => {
  const d = fmtTime(audio.duration || 0);
  $('dur').textContent = d;
  $('npDur').textContent = d;
  if (resumeAt > 0) {
    const dur = audio.duration || resumeAt;
    audio.currentTime = Math.max(0, Math.min(resumeAt, dur - 0.25));
  }
});
audio.addEventListener('timeupdate', () => {
  const d = audio.duration || 0;
  const cur = fmtTime(audio.currentTime || 0);
  $('cur').textContent = cur;
  $('npCur').textContent = cur;
  $('dur').textContent = fmtTime(d);
  $('npDur').textContent = fmtTime(d);
  if (d > 0 && !seekDragging) {
    const v = Math.round((audio.currentTime / d) * 1000);
    $('seek').value = v;
    $('npSeek').value = v;
  }
  // Tocar por mais de 2s sem erro confirma que a conexão voltou.
  if (recoverTries > 0 && playingSince && Date.now() - playingSince > 2000 &&
      !audio.paused && !audio.error) {
    recoverTries = 0;
    hideNetState();
  }
});

audio.addEventListener('error', () => {
  const t = currentTrack();
  if (!t) return;
  // Decodificação/format inválido é fatal: repetir só gasta ~30 s e mostra
  // "reconectando" enganoso. Avisa e para; o usuário decide (next ou play).
  const code = audio.error && audio.error.code;
  if (code === 3) { // MediaError.MEDIA_ERR_DECODE
    cancelRecovery();
    wantsPlay = false;
    showNetState('falha ao tocar');
    return;
  }
  if (audio.dataset.cached === '1') {
    // Blob inválido: descarta do cache. Se o usuário pausou, só invalida —
    // trocar o src agora jogaria a posição para o início.
    dropCached(t.id);
    recoverTries = 0;
    cancelRecovery();
    audio.dataset.cached = '';
    if (!wantsPlay) return;
    playingId = t.id;
    audio.src = streamURL(t);
    audio.play().catch(() => {});
    return;
  }
  retryPlayback();
});

// Queda de rede: mostra o aviso sem resetar o src a cada stalled; quem
// reagenda a reprodução é o listener de error (ou o evento online).
function onNetworkHiccup() {
  if (navigator.onLine === false || audio.networkState === HTMLMediaElement.NETWORK_NO_SOURCE) {
    showNetState('reconectando…');
  }
}
audio.addEventListener('stalled', onNetworkHiccup);
audio.addEventListener('waiting', onNetworkHiccup);

// needsRecovery cobre tanto o erro explícito quanto o stall silencioso: quando
// o buffer acaba, o elemento pode ficar pausado sem 'error' imediato.
function needsRecovery() {
  if (!wantsPlay || !currentTrack()) return false;
  if (audio.error) return true;
  // Sem 'error': o buffer pode ter esgotado e o elemento ficou parado no meio
  // da faixa (currentTime > 0 evita disparar em cima do load inicial).
  return audio.paused && !audio.ended && audio.currentTime > 0;
}

window.addEventListener('online', () => {
  if (needsRecovery()) {
    recoverTries = 0;
    retryPlayback();
  }
});

document.addEventListener('visibilitychange', () => {
  if (document.visibilityState === 'visible' && needsRecovery()) {
    recoverTries = 0;
    retryPlayback();
  }
});

// Enquanto o usuário arrasta o slider, o timeupdate não sobrescreve o valor.
let seekDragging = false;
['seek', 'npSeek'].forEach((id) => {
  const el = $(id);
  if (!el) return;
  el.addEventListener('pointerdown', () => { seekDragging = true; });
  el.addEventListener('pointerup', () => { seekDragging = false; });
  el.addEventListener('pointercancel', () => { seekDragging = false; });
  el.addEventListener('keyup', () => { seekDragging = false; });
});

function seekTo(value) {
  const d = audio.duration || 0;
  if (d > 0) audio.currentTime = (Number(value) / 1000) * d;
}

on('seek', 'input', (e) => seekTo(e.target.value));
on('npSeek', 'input', (e) => seekTo(e.target.value));

on('vol', 'input', (e) => {
  audio.volume = Number(e.target.value) / 100;
});
// Serializar a fila inteira (milhares de ids) a cada pixel do slider é
// desperdício: grava só quando solta.
on('vol', 'change', savePlayerState);

on('playPause', 'click', togglePlay);
on('next', 'click', next);
on('prev', 'click', prev);
on('shuffle', 'click', toggleShuffle);
on('npPlay', 'click', togglePlay);
on('npNext', 'click', next);
on('npPrev', 'click', prev);
on('npShuffle', 'click', toggleShuffle);
on('npOpen', 'click', () => {
  const t = currentTrack();
  if (t) openInFolder(t.id, t);
});

function openNowView() {
  $('nowView').hidden = false;
  renderQueue();
  if (state.queuePos >= 0) ensureQueueRendered(state.queuePos);
}

function closeNowView() {
  $('nowView').hidden = true;
  $('npQueueList').innerHTML = '';
  queueRendered = 0;
}

on('nowBar', 'click', openNowView);
on('nowClose', 'click', closeNowView);

const sidebar = $('sidebar');
const sidebarBackdrop = $('sidebarBackdrop');
const menuBtn = $('menuBtn');

function setSidebar(open) {
  sidebar.classList.toggle('open', open);
  sidebarBackdrop.hidden = !open;
  menuBtn.setAttribute('aria-expanded', open ? 'true' : 'false');
}

menuBtn.addEventListener('click', () => setSidebar(!sidebar.classList.contains('open')));
sidebarBackdrop.addEventListener('click', () => setSidebar(false));
on('artists', 'click', () => setSidebar(false));
on('albums', 'click', () => setSidebar(false));
document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape' && sidebar.classList.contains('open')) setSidebar(false);
});
window.addEventListener('resize', () => {
  if (window.innerWidth > 820) setSidebar(false);
});

on('content', 'scroll', () => {
  const el = $('content');
  if (el.scrollTop + el.clientHeight >= el.scrollHeight - 300) appendTracks();
});

on('detailBack', 'click', closeDetail);
on('detailPlay', 'click', () => playDetail(false));
on('detailShuffle', 'click', () => playDetail(true));
// Álbum/artista inteiro logo depois da faixa atual, sem descartar a fila.
on('detailNext', 'click', () => insertNext(state.tracks));
on('detailAppend', 'click', () => appendToQueue(state.tracks));

on('npArtist', 'click', () => {
  const t = currentTrack();
  if (t && t.artist) {
    closeNowView();
    openDetail('artist', t.artist);
  }
});
on('npAlbum', 'click', () => {
  const t = currentTrack();
  if (t && t.album) {
    closeNowView();
    openDetail('album', t.album);
  }
});

on('artists', 'click', (e) => {
  const li = e.target.closest('li[data-name]');
  if (li) openDetail('artist', li.dataset.name);
});

on('albums', 'click', (e) => {
  const li = e.target.closest('li[data-name]');
  if (!li) return;
  openDetail('album', li.dataset.name, { coverId: li.dataset.cover, artist: li.dataset.artist });
});

async function openInFolder(id, track) {
  const t = track || null;
  try {
    await api('/api/open/' + encodeURIComponent(id), { method: 'POST' });
    toast(t ? 'Pasta aberta: ' + shortTitle(t) : 'Pasta aberta');
  } catch (err) {
    toast('Não foi possível abrir a pasta: ' + err.message);
  }
}

on('list', 'click', (e) => {
  const row = e.target.closest('.track');
  if (!row) return;
  if (e.target.closest('[data-action="open"]')) {
    e.stopPropagation();
    openInFolder(row.dataset.id);
    return;
  }
  if (e.target.closest('[data-action="next"]')) {
    e.stopPropagation();
    const t = state.tracks[Number(row.dataset.index)];
    if (t) insertNext([t]);
    return;
  }
  const role = e.target.closest('[data-role]');
  if (role) {
    const kind = role.dataset.role;
    const name = kind === 'artist' ? row.dataset.artist : row.dataset.album;
    if (name) {
      e.stopPropagation();
      openDetail(kind, name);
      return;
    }
  }
  const i = Number(row.dataset.index);
  const t = state.tracks[i];
  if (!t) return;
  if (isCurrent(t)) togglePlay();
  else playIndex(i);
});

on('npQueueList', 'click', (e) => {
  if (Date.now() < suppressQueueClickUntil) return;
  const li = e.target.closest('li[data-pos]');
  if (!li) return;
  const pos = Number(li.dataset.pos);
  const action = e.target.closest('[data-action]');
  if (action && action.dataset.action !== 'open') {
    e.stopPropagation();
    if (action.dataset.action === 'qremove') removeFromQueue(pos);
    else if (action.dataset.action === 'qnext') moveToNext(pos);
    return;
  }
  if (e.target.closest('[data-action="open"]')) {
    const t = state.queue[pos];
    if (t) openInFolder(t.id);
    return;
  }
  const role = e.target.closest('[data-role]');
  if (role) {
    const t = state.queue[Number(li.dataset.pos)];
    if (t && t.artist) {
      closeNowView();
      openDetail('artist', t.artist);
    }
    return;
  }
  playQueuePos(Number(li.dataset.pos));
});

on('npQueueList', 'scroll', () => {
  const ul = $('npQueueList');
  if (ul.scrollTop + ul.clientHeight >= ul.scrollHeight - 200) appendQueue();
});

let searchTimer = null;
on('q', 'input', (e) => {
  clearTimeout(searchTimer);
  searchTimer = setTimeout(() => {
    state.q = e.target.value.trim();
    if (state.q) {
      state.detail = null;
      state.artist = '';
      state.album = '';
      updateHash();
    }
    loadTracks();
  }, 250);
});

on('searchField', 'change', (e) => {
  state.field = e.target.value;
  if (state.q) loadTracks();
});

on('scanBtn', 'click', startScan);

on('scanStopBtn', 'click', async () => {
  const stop = $('scanStopBtn');
  try {
    if (stop) stop.disabled = true;
    await api('/api/scan/cancel', { method: 'POST' });
    $('scanInfo').textContent = 'cancelando scan…';
  } catch (err) {
    $('scanInfo').textContent = err.message;
  } finally {
    if (stop) stop.disabled = false;
  }
});

function setScanRunning(running) {
  const start = $('scanBtn');
  const stop = $('scanStopBtn');
  if (start) start.disabled = running;
  if (stop) stop.hidden = !running;
}

async function startScan() {
  try {
    setScanRunning(true);
    $('scanInfo').textContent = 'iniciando scan…';
    await api('/api/scan', { method: 'POST' });
    pollScan();
  } catch (err) {
    $('scanInfo').textContent = err.message;
    $('scanBtn').disabled = false;
  }
}

async function pollScan() {
  clearTimeout(state.scanTimer);
  try {
    const p = await api('/api/scan');
    updateScanText(p);
    if (p.running) {
      setScanRunning(true);
      state.scanTimer = setTimeout(pollScan, 700);
    } else {
      setScanRunning(false);
      await Promise.all([loadStatus(), loadLibrary(), loadTracks()]);
    }
  } catch (err) {
    $('scanInfo').textContent = 'erro no scan';
    setScanRunning(false);
  }
}

function updateScanText(p) {
  if (!p) return;
  if (p.running) {
    const total = p.total || '…';
    $('scanInfo').textContent = `escaneando ${p.done}/${total} · +${p.added} · erros ${p.errors}`;
    const start = $('scanBtn');
    if (start) start.disabled = true;
    const stop = $('scanStopBtn');
    if (stop) stop.hidden = false;
  } else if (p.finished_at) {
    const removed = p.removed ? ` · -${p.removed} removidos` : '';
    const canceled = p.error === 'cancelado' ? 'cancelado · ' : '';
    $('scanInfo').textContent = `${canceled}scan: ${p.total} arquivos · +${p.added} novos${removed} · ${p.errors} erros`;
    const stop = $('scanStopBtn');
    if (stop) stop.hidden = true;
  }
}

let draftDirs = [];

function renderAutostart(st) {
  const toggle = $('autostartToggle');
  const hint = $('autostartHint');
  const row = toggle.closest('.autostart-row');
  toggle.checked = !!(st && st.enabled);
  const available = !!(st && st.available);
  toggle.disabled = !available;
  if (row) row.classList.toggle('disabled', !available);
  if (!st) {
    hint.textContent = '';
  } else if (!available) {
    hint.textContent = st.error || 'Inicialização automática indisponível.';
  } else {
    hint.textContent = 'Arquivo: ' + st.path;
  }
}

async function loadAutostart() {
  try {
    renderAutostart(await api('/api/autostart'));
  } catch (err) {
    renderAutostart({ enabled: false, available: false, error: err.message });
  }
}

async function toggleAutostart() {
  const toggle = $('autostartToggle');
  const want = toggle.checked;
  toggle.disabled = true;
  try {
    const st = await api('/api/autostart', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ enabled: want }),
    });
    renderAutostart(st);
    showConfigMsg(want ? 'Iniciar com o sistema ativado.' : 'Iniciar com o sistema desativado.', false);
  } catch (err) {
    toggle.checked = !want;
    showConfigMsg(err.message, true);
    await loadAutostart();
  }
}

async function openConfig() {
  $('configMsg').hidden = true;
  try {
    const cfg = await api('/api/config');
    draftDirs = (cfg.dirs || []).slice();
    $('ffprobeInput').value = cfg.ffprobe || 'auto';
    $('configInfo').innerHTML =
      `addr: <code>${escapeHtml(cfg.addr || '—')}</code> · db: <code>${escapeHtml(cfg.db || '—')}</code>`;
    renderDirList();
    closeBrowse();
    await loadAutostart();
    $('configModal').hidden = false;
    $('dirInput').focus();
  } catch (err) {
    $('configModal').hidden = false;
    showConfigMsg(err.message, true);
  }
}

function closeConfig() {
  closeBrowse();
  $('configModal').hidden = true;
}

function renderDirList() {
  const ul = $('dirList');
  ul.innerHTML = '';
  if (!draftDirs.length) {
    ul.innerHTML = '<li class="none">Nenhuma pasta adicionada.</li>';
    return;
  }
  draftDirs.forEach((dir, i) => {
    const li = document.createElement('li');
    li.innerHTML = `<span class="path" title="${escapeHtml(dir)}">${escapeHtml(dir)}</span>`;
    const btn = document.createElement('button');
    btn.type = 'button';
    btn.textContent = '✕';
    btn.title = 'Remover';
    btn.addEventListener('click', () => {
      draftDirs.splice(i, 1);
      renderDirList();
    });
    li.appendChild(btn);
    ul.appendChild(li);
  });
}

function addDir() {
  const value = $('dirInput').value.trim();
  if (!value) return;
  if (!draftDirs.includes(value)) draftDirs.push(value);
  $('dirInput').value = '';
  renderDirList();
}

function showConfigMsg(msg, isError) {
  const el = $('configMsg');
  el.hidden = false;
  el.textContent = msg;
  el.className = 'config-msg ' + (isError ? 'error' : 'ok');
}

async function saveConfig() {
  $('configSave').disabled = true;
  try {
    const cfg = await api('/api/config', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ dirs: draftDirs, ffprobe: $('ffprobeInput').value.trim() }),
    });
    draftDirs = (cfg.dirs || draftDirs).slice();
    renderDirList();
    showConfigMsg('Configuração salva.', false);
    await loadStatus();
  } catch (err) {
    showConfigMsg(err.message, true);
  } finally {
    $('configSave').disabled = false;
  }
}

let browsePath = '';
let browseParent = '';

async function openBrowse(start) {
  $('configMsg').hidden = true;
  $('browsePanel').hidden = false;
  await loadBrowse(start || '');
}

function closeBrowse() {
  $('browsePanel').hidden = true;
}

function renderCrumbs(path) {
  const box = $('browseCrumbs');
  box.innerHTML = '';
  const segs = path.split('/').filter(Boolean);

  const addSep = () => {
    const s = document.createElement('span');
    s.className = 'sep';
    s.textContent = '/';
    box.appendChild(s);
  };
  const addSeg = (label, target, current) => {
    const b = document.createElement('button');
    b.className = 'crumb-seg' + (current ? ' current' : '');
    b.textContent = label;
    b.title = target;
    b.addEventListener('click', () => loadBrowse(target));
    box.appendChild(b);
  };

  addSeg('/', '/', false);
  let acc = '';
  segs.forEach((seg, i) => {
    acc += '/' + seg;
    addSep();
    addSeg(seg, acc, i === segs.length - 1);
  });
  box.scrollLeft = box.scrollWidth;
}

async function loadBrowse(path) {
  try {
    const data = await api('/api/browse?path=' + encodeURIComponent(path || ''));
    browsePath = data.path;
    browseParent = data.parent || '';
    $('browseUp').disabled = !browseParent;
    $('browseHome').dataset.home = data.home || '';
    renderCrumbs(data.path);

    const ul = $('browseList');
    ul.innerHTML = '';
    if (!data.dirs.length) {
      ul.innerHTML = '<li class="none">Nenhuma subpasta aqui.</li>';
      return;
    }
    for (const d of data.dirs) {
      const li = document.createElement('li');

      const enter = document.createElement('button');
      enter.className = 'enter';
      enter.type = 'button';
      enter.title = 'Abrir ' + d.path;
      enter.innerHTML = `<span class="ico">📁</span><span class="name">${escapeHtml(d.name)}</span>`;
      enter.addEventListener('click', () => loadBrowse(d.path));
      enter.addEventListener('dblclick', () => loadBrowse(d.path));

      const pick = document.createElement('button');
      pick.className = 'pick';
      pick.type = 'button';
      pick.textContent = '✓';
      pick.title = 'Adicionar esta pasta';
      pick.addEventListener('click', (e) => {
        e.stopPropagation();
        addDraftDir(d.path);
      });

      li.appendChild(enter);
      li.appendChild(pick);
      ul.appendChild(li);
    }
  } catch (err) {
    showConfigMsg(err.message, true);
  }
}

function addDraftDir(path) {
  if (!draftDirs.includes(path)) {
    draftDirs.push(path);
    renderDirList();
    showConfigMsg('Pasta adicionada: ' + path, false);
  } else {
    showConfigMsg('Pasta já está na lista: ' + path, false);
  }
}

function selectBrowse() {
  if (!browsePath) return;
  addDraftDir(browsePath);
  closeBrowse();
}

on('dirBrowseBtn', 'click', () => openBrowse($('dirInput').value.trim()));
on('browseUp', 'click', () => browseParent && loadBrowse(browseParent));
on('browseHome', 'click', () => loadBrowse($('browseHome').dataset.home || ''));
on('browseCancel', 'click', closeBrowse);
on('browseSelect', 'click', selectBrowse);

on('configBtn', 'click', openConfig);
on('configClose', 'click', closeConfig);
on('configCancel', 'click', closeConfig);
on('configSave', 'click', saveConfig);
on('autostartToggle', 'change', toggleAutostart);
on('dirAddBtn', 'click', addDir);
on('dirInput', 'keydown', (e) => {
  if (e.key === 'Enter') {
    e.preventDefault();
    addDir();
  }
});
on('configModal', 'click', (e) => {
  if (e.target === $('configModal')) closeConfig();
});

document.addEventListener('keydown', (e) => {
  if (e.key === 'Escape') {
    if (!$('configModal').hidden) {
      closeConfig();
      return;
    }
    if (!$('nowView').hidden) {
      closeNowView();
      return;
    }
  }
  const tag = (e.target.tagName || '').toLowerCase();
  if (tag === 'input' || tag === 'textarea') return;
  if (e.code === 'Space') {
    e.preventDefault();
    togglePlay();
  } else if (e.code === 'ArrowRight' && e.altKey) {
    next();
  } else if (e.code === 'ArrowLeft' && e.altKey) {
    prev();
  }
});

if ('mediaSession' in navigator) {
  const handle = (action, fn) => {
    try {
      navigator.mediaSession.setActionHandler(action, fn);
    } catch (_) {}
  };
  // Teclas/fones de mídia também contam como intenção explícita.
  handle('play', () => { wantsPlay = true; audio.play().catch(() => {}); });
  handle('pause', () => { wantsPlay = false; audio.pause(); });
  handle('previoustrack', prev);
  handle('nexttrack', next);
  handle('seekto', (d) => {
    if (d.seekTime != null) audio.currentTime = d.seekTime;
  });
}

(async function init() {
  audio.volume = 1;
  await loadStatus();
  await loadAutostart();
  await loadLibrary();
  restoreFromHash();
  await loadTracks();
  restorePlayerState();
  const scan = await api('/api/scan').catch(() => null);
  if (scan && scan.running) pollScan();
})();
