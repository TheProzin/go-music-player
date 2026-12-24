// ui.js — presença de abas e instância única da interface.
//
// 1) Mantém um heartbeat com o servidor (/api/ui/*): o launcher consulta
//    /api/ui/open-intent e NÃO abre uma nova aba quando já existe uma aberta.
// 2) Detecta outra aba da mesma aplicação via BroadcastChannel e, em vez de
//    duplicar a interface, mostra um aviso e tenta fechar a aba nova.
// 3) Quando o launcher pede foco, pisca o título e chama window.focus().
(function () {
  'use strict';

  var APP = 'go-music-player';
  var CHANNEL = APP + '.tabs';
  var HEARTBEAT_MS = 15000;
  var STARTED_AT = Date.now();
  var SELF_ID = Date.now().toString(36) + '-' + Math.random().toString(36).slice(2, 10);

  var duplicate = false;
  var accepted = false;
  var watching = false;
  var closed = false;
  var hbTimer = null;
  var focusMark = STARTED_AT;
  var bc = null;

  function send(msg) {
    try {
      if (bc) bc.postMessage(msg);
    } catch (_) {}
  }

  var baseTitle = document.title || APP;

  function focusMe() {
    // 1) tenta focar a aba/janela
    try { window.focus(); } catch (_) {}
    // 2) pisca o título para a aba ser encontrada na barra
    var base = document.title || baseTitle;
    var n = 0;
    var iv = setInterval(function () {
      document.title = (n % 2 ? base : '→ ' + base);
      if (++n > 6) {
        clearInterval(iv);
        document.title = base;
      }
    }, 400);
    // 3) notificação: clicar nela foca a aba (quando permitido)
    try {
      if ('Notification' in window && Notification.permission === 'granted') {
        var nf = new Notification(base, {
          body: 'A interface já está aberta nesta aba.',
          tag: APP + '-focus',
          silent: true,
        });
        nf.onclick = function () {
          try { window.focus(); } catch (_) {}
          nf.close();
        };
      }
    } catch (_) {}
  }

  // ---- heartbeat -------------------------------------------------------
  async function beat() {
    if (duplicate && !accepted) return;
    try {
      var res = await fetch('/api/ui/ping', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ id: SELF_ID }),
        cache: 'no-store',
        keepalive: true,
      });
      if (!res.ok) return;
      var j = await res.json();
      if (j && j.focus && j.focus > focusMark) {
        focusMark = j.focus;
        focusMe();
      }
    } catch (_) {}
  }

  function startHeartbeat() {
    if (hbTimer) return;
    beat();
    hbTimer = setInterval(beat, HEARTBEAT_MS);
    watchFocus();
  }

  function sleep(ms) {
    return new Promise(function (r) { setTimeout(r, ms); });
  }

  // Long-poll do servidor: reage ao "Abrir/focar" do ícone da bandeja na hora.
  function watchFocus() {
    if (watching) return;
    watching = true;
    (async function loop() {
      // Aborta o long-poll pendente ao sair/voltar do bfcache: sem isso a
      // conexão fica presa até o servidor responder.
      var ctl = null;
      var abortPending = function () { if (ctl) ctl.abort(); };
      window.addEventListener('pagehide', abortPending);
      // Aba em segundo plano não precisa do long-poll: cada aba ocupa uma
      // conexão HTTP/1.1 e o navegador limita ~6 por host, o que travava o
      // carregamento de novas abas. O heartbeat (15 s) continua avisando.
      var abortIfHidden = function () { if (document.hidden) abortPending(); };
      document.addEventListener('visibilitychange', abortIfHidden);
      while (!closed) {
        if (duplicate && !accepted) {
          await sleep(1000);
          continue;
        }
        if (document.hidden) {
          await sleep(1000);
          continue;
        }
        try {
          ctl = typeof AbortController !== 'undefined' ? new AbortController() : null;
          var res = await fetch('/api/ui/focus-wait?since=' + focusMark, { cache: 'no-store', signal: ctl ? ctl.signal : undefined });
          if (!res.ok) throw new Error('http ' + res.status);
          var j = await res.json();
          if (j && j.focus > focusMark) {
            focusMark = j.focus;
            focusMe();
          }
        } catch (_) {
          await sleep(3000);
        }
      }
      window.removeEventListener('pagehide', abortPending);
      document.removeEventListener('visibilitychange', abortIfHidden);
      ctl = null;
      watching = false;
    })();
  }

  function stopHeartbeat() {
    if (hbTimer) {
      clearInterval(hbTimer);
      hbTimer = null;
    }
  }

  function leave() {
    try {
      var body = JSON.stringify({ id: SELF_ID });
      if (navigator.sendBeacon) {
        navigator.sendBeacon('/api/ui/leave', new Blob([body], { type: 'application/json' }));
      } else {
        fetch('/api/ui/leave', { method: 'POST', body: body, keepalive: true });
      }
    } catch (_) {}
  }

  // ---- outra aba aberta ------------------------------------------------
  // Não fechamos a aba nova. Antes, quando já existia uma aba antiga (de uma
  // execução anterior), a guia recém-aberta chamava window.close() e sumia —
  // parecia que o aplicativo abria e fechava sozinho. Agora só avisamos.
  var duplicateNotified = false;
  function showDuplicate() {
    if (duplicateNotified) return;
    duplicateNotified = true;
    var msg = 'Outra aba do ' + APP + ' também está aberta. Esta continua funcionando.';
    // O app.js expõe o toast padrão; sem ele, cai no aviso inline abaixo.
    var paint = function () {
      if (typeof window.gmpToast === 'function') {
        window.gmpToast(msg, null, { duration: 8000 });
        return;
      }
      if (document.getElementById('ui-duplicate')) return;
      var el = document.createElement('div');
      el.id = 'ui-duplicate';
      el.setAttribute('role', 'status');
      el.textContent = msg;
      el.style.cssText = [
        'position:fixed', 'right:16px', 'bottom:16px', 'z-index:2147483647',
        'max-width:340px', 'padding:10px 14px',
        'border:1px solid #30363d', 'border-radius:10px', 'background:#151820',
        'color:#e6e6e6', 'font:13px/1.4 ui-sans-serif,system-ui,sans-serif',
        'box-shadow:0 10px 30px #000a',
      ].join(';');
      (document.body || document.documentElement).appendChild(el);
      setTimeout(function () { el.remove(); }, 8000);
    };
    if (document.readyState === 'loading') {
      document.addEventListener('DOMContentLoaded', paint);
    } else {
      paint();
    }
  }

  if ('BroadcastChannel' in window) {
    try {
      bc = new BroadcastChannel(CHANNEL);
      bc.onmessage = function (ev) {
        var m = ev.data || {};
        if (m.type === 'ping' && m.id && m.id !== SELF_ID) {
          // responde quem já estava aqui; em empate, o menor id vence.
          send({ type: 'pong', id: SELF_ID, to: m.id });
        } else if (m.type === 'pong' && m.to === SELF_ID && m.id < SELF_ID) {
          showDuplicate();
        } else if (m.type === 'focus') {
          focusMe();
        }
      };
      send({ type: 'ping', id: SELF_ID });
    } catch (_) {
      bc = null;
    }
  }

  document.addEventListener('visibilitychange', function () {
    if (document.visibilityState === 'visible') beat();
  });
  window.addEventListener('pageshow', function () { closed = false; startHeartbeat(); });
  window.addEventListener('pagehide', function () { closed = true; stopHeartbeat(); leave(); });

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', startHeartbeat);
  } else {
    startHeartbeat();
  }
})();
