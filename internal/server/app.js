(function () {
  var cfg = null;
  var revision = '';
  var rawRevision = '';
  var joinCount = 0;
  var joinSeen = 0;
  var dirty = false;
  var validateTimer = null;
  var validateSeq = 0;

  function $(id) { return document.getElementById(id); }
  function esc(s) {
    return String(s == null ? '' : s)
      .replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;').replace(/'/g, '&#39;');
  }
  function val(id) { var e = $(id); return e ? e.value.trim() : ''; }
  function setVal(id, v) { var e = $(id); if (e) e.value = (v == null ? '' : v); }
  function intOr(id, def) { var n = parseInt(val(id), 10); return isNaN(n) ? def : n; }
  function splitList(s) { return s.split(',').map(function (x) { return x.trim(); }).filter(Boolean); }
  function fmtTime() {
    var d = new Date(); function p(n) { return n < 10 ? '0' + n : '' + n; }
    return p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }
  function setAllStatus(text, cls) {
    document.querySelectorAll('.status').forEach(function (e) { e.textContent = text; e.className = 'status ' + (cls || 'muted'); });
  }
  function setRadio(name, value) {
    document.querySelectorAll('input[name="' + name + '"]').forEach(function (r) { r.checked = (r.value === value); });
  }
  function getRadio(name) {
    var r = document.querySelector('input[name="' + name + '"]:checked'); return r ? r.value : '';
  }

  // ---------------- theme mode (dark default, persisted) ----------------
  var MODE_KEY = 'umbralink-mode';
  var modeIcon = {
    dark: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/></svg>',
    light: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="4"/><line x1="12" y1="2" x2="12" y2="4"/><line x1="12" y1="20" x2="12" y2="22"/><line x1="4.93" y1="4.93" x2="6.34" y2="6.34"/><line x1="17.66" y1="17.66" x2="19.07" y2="19.07"/><line x1="2" y1="12" x2="4" y2="12"/><line x1="20" y1="12" x2="22" y2="12"/><line x1="6.34" y1="17.66" x2="4.93" y2="19.07"/><line x1="17.66" y1="6.34" x2="19.07" y2="4.93"/></svg>'
  };
  function currentMode() {
    return document.documentElement.getAttribute('data-mode') === 'light' ? 'light' : 'dark';
  }
  function applyMode(m) {
    if (m === 'light') document.documentElement.setAttribute('data-mode', 'light');
    else document.documentElement.removeAttribute('data-mode');
    var btn = $('mode-toggle');
    if (btn) btn.innerHTML = modeIcon[m] + ' ' + (m === 'light' ? 'Light' : 'Dark');
  }
  applyMode(currentMode());
  $('mode-toggle').addEventListener('click', function () {
    var next = currentMode() === 'light' ? 'dark' : 'light';
    applyMode(next);
    try { localStorage.setItem(MODE_KEY, next); } catch (e) {}
  });

  // ---------------- tabs ----------------
  function activateTab(name) {
    document.querySelectorAll('nav.tabs button').forEach(function (x) {
      x.classList.toggle('active', x.getAttribute('data-tab') === name);
    });
    document.querySelectorAll('.tab').forEach(function (x) { x.classList.remove('active'); });
    var sec = $('tab-' + name);
    if (sec) sec.classList.add('active');
    if (name === 'advanced') refreshConfig().catch(function () {});
    if (name === 'joins') markJoinsSeen();
    if (name === 'logs') refreshLogs();
    if (name === 'http-api') refreshHTTPAPI().catch(function () {});
  }
  document.querySelectorAll('nav.tabs button').forEach(function (b) {
    b.addEventListener('click', function () { activateTab(b.getAttribute('data-tab')); });
  });

  // ---------------- status / overview ----------------
  // browserPort is the port a browser should open for a service: the first
  // TCP port, falling back to the first port of any protocol (80 when the
  // service has no ports at all).
  function browserPort(s) {
    var ports = s.ports || [];
    for (var i = 0; i < ports.length; i++) {
      if (String(ports[i].protocol).toLowerCase() === 'tcp') return ports[i].port;
    }
    if (ports.length) return ports[0].port;
    return 80;
  }
  // servicesCell renders the services of one peer. HTTP services are links
  // (target=_blank) that open the service in a new browser tab.
  function servicesCell(peer) {
    var services = peer.services || [];
    if (!services.length) return '-';
    return services.map(function (s) {
      var ports = (s.ports || []).map(function (p) { return p.port + '/' + p.protocol; }).join(', ');
      var label = s.name + (ports ? ' (' + ports + ')' : '');
      if (s.http && peer.ip) {
        var url = 'http://' + peer.ip + ':' + browserPort(s) + '/';
        return '<a href="' + esc(url) + '" target="_blank" rel="noopener noreferrer">' + esc(label) + '</a>';
      }
      return esc(label);
    }).join(', ');
  }
  function refreshStatus() {
    return fetch('/api/status').then(function (r) { if (!r.ok) return; return r.json(); }).then(function (d) {
      if (!d) return;
      $('server-info').textContent =
        d.server.name + '  ·  local IP ' + d.server['local-ip'] + '  ·  ' + d.server.url;
      var jeEl = $('join-endpoint');
      if (d.server['join-endpoint']) {
        jeEl.innerHTML = 'Join endpoint: <code>' + esc(d.server['join-endpoint']) + '</code> ' +
          '<button id="copy-join" class="small">copy</button>';
        jeEl.style.display = '';
        $('copy-join').addEventListener('click', function () {
          var t = d.server['join-endpoint'];
          if (navigator.clipboard) navigator.clipboard.writeText(t);
          else window.prompt('Copy this endpoint:', t);
        });
      } else {
        jeEl.style.display = 'none';
      }
      $('peers-body').innerHTML = d.peers.map(function (p) {
        return '<tr>' +
          '<td><span class="dot ' + (p.online ? 'on' : 'off') + '"></span>' + esc(p.id) +
          (p.server ? ' <span class="muted">(server)</span>' : '') + '</td>' +
          '<td>' + esc(p.ip) + '</td>' +
          '<td>' + (p.online ? servicesCell(p) : '-') + '</td>' +
          '</tr>';
      }).join('');
    }).catch(function () {});
  }

  // ---------------- join requests ----------------
  function fmtSeen(iso) {
    if (!iso) return '-';
    var d = new Date(iso);
    if (isNaN(d.getTime())) return iso;
    function p(n) { return n < 10 ? '0' + n : '' + n; }
    return p(d.getMonth() + 1) + '/' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes());
  }
  function joinAction(fingerprint, action) {
    var ip = '';
    if (action === 'approve') {
      ip = window.prompt('Assign local IP (leave empty to auto-assign):', '');
      if (ip === null) return;
    }
    return fetch('/api/join-requests/' + action, {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
      body: JSON.stringify({ fingerprint: fingerprint, ip: ip })
    }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
      .then(function (res) {
        if (!res.ok) alert('Failed: ' + ((res.d && res.d.error) || 'unknown error'));
        else loadStructured();
        refreshJoinRequests();
      }).catch(function (e) { alert('Failed: ' + e); });
  }
  // Header badge: always visible (independent of the selected tab) and marked
  // "new" (pulsing) until the Join requests tab is viewed.
  function updateJoinAlert() {
    var el = $('join-alert');
    if (!joinCount) { el.classList.add('hidden'); el.innerHTML = ''; return; }
    var isNew = joinCount > joinSeen;
    el.classList.remove('hidden');
    el.classList.toggle('new', isNew);
    el.innerHTML = (isNew ? 'New join request' : 'Join request') +
      (joinCount === 1 ? '' : 's') + ' <span class="cnt">' + joinCount + '</span>';
  }
  function markJoinsSeen() {
    joinSeen = joinCount;
    updateJoinAlert();
  }
  function isJoinsActive() { return $('tab-joins').classList.contains('active'); }
  $('join-alert').addEventListener('click', function (e) { e.preventDefault(); activateTab('joins'); });

  function refreshJoinRequests() {
    return fetch('/api/join-requests').then(function (r) { if (!r.ok) return null; return r.json(); }).then(function (d) {
      var body = $('join-body');
      var reqs = (d && d['join-requests']) || [];
      joinCount = reqs.length;
      if (isJoinsActive()) joinSeen = joinCount;
      updateJoinAlert();
      $('join-count').textContent = joinCount ? String(joinCount) : '';
      if (!reqs.length) { body.innerHTML = '<tr><td colspan="8" class="muted">none</td></tr>'; return; }
      body.innerHTML = reqs.map(function (q) {
        return '<tr>' +
          '<td class="keyid">' + esc(q['key-id']) + '</td>' +
          '<td>' + esc(q.name) + '</td>' +
          '<td class="keyid break-all">' + esc(q['public-key']) + '</td>' +
          '<td>' + esc(fmtSeen(q['created-at'])) + '</td>' +
          '<td>' + esc(fmtSeen(q['first-seen'])) + '</td>' +
          '<td>' + esc(q.attempts) + '</td>' +
          '<td>' + esc(q.source || '-') + '</td>' +
          '<td class="row row-end">' +
            '<button class="small" data-act="approve" data-fp="' + esc(q.fingerprint) + '">Approve</button> ' +
            '<button class="small" data-act="reject" data-fp="' + esc(q.fingerprint) + '">Reject</button>' +
          '</td></tr>';
      }).join('');
      body.querySelectorAll('button[data-fp]').forEach(function (b) {
        b.addEventListener('click', function () { joinAction(b.getAttribute('data-fp'), b.getAttribute('data-act')); });
      });
    }).catch(function () {});
  }

  // ---------------- logs ----------------
  function refreshLogs() {
    return fetch('/api/logs?lines=' + val('log-count')).then(function (r) {
      if (!r.ok) return null;
      return r.json();
    }).then(function (d) {
      if (!d) return;
      var lines = d.lines || [];
      $('log-view').textContent = lines.length ? lines.join('\n') : '(no log lines yet)';
      $('log-view').scrollTop = $('log-view').scrollHeight;
      $('log-total').textContent = 'showing the last ' + lines.length + ' of ' + d.total + ' line(s)';
    }).catch(function () {});
  }
  $('log-refresh').addEventListener('click', refreshLogs);
  setInterval(function () {
    if ($('log-auto').checked && $('tab-logs').classList.contains('active')) refreshLogs();
  }, 3000);

  // ---------------- structured config ----------------
  function loadStructured() {
    return fetch('/api/config/structured').then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    }).then(function (d) {
      cfg = d.config;
      revision = d.revision || '';
      rawRevision = revision;
      if (!cfg.clients) cfg.clients = [];
      if (!cfg.services) cfg.services = [];
      dirty = false;
      renderAll();
      setAllStatus('', 'muted');
      setSaveEnabled(true);
    });
  }
  function renderAll() {
    renderServerForm();
    renderTLSForm();
    renderClients();
    renderServices();
  }

  function renderServerForm() {
    var s = cfg.server || {};
    setVal('s-name', s.name); setVal('s-listen', s.listen); setVal('s-subnet', s.subnet);
    setVal('s-local-ip', s['local-ip']); setVal('s-key-expiry', s['key-expiry']);
    setVal('s-auth-timeout', s['auth-timeout']); setVal('s-service-probe-interval', s['service-probe-interval']);
    setVal('s-join-path', s['join-path']); setVal('s-join-request-expiry', s['join-request-expiry']);
  }
  function collectServer() {
    var s = cfg.server || (cfg.server = {});
    s.name = val('s-name'); s.listen = val('s-listen'); s.subnet = val('s-subnet');
    s['local-ip'] = val('s-local-ip'); s['key-expiry'] = val('s-key-expiry');
    s['auth-timeout'] = val('s-auth-timeout'); s['service-probe-interval'] = val('s-service-probe-interval');
    s['join-path'] = val('s-join-path'); s['join-request-expiry'] = val('s-join-request-expiry');
  }

  function tlsMode(t) {
    if (t['acme-domain']) return 'acme';
    if (t.cert || t.key) return 'cert';
    return 'selfsigned';
  }
  function renderTLSForm() {
    var t = (cfg.server && cfg.server.tls) || {};
    setRadio('tls-mode', tlsMode(t));
    setVal('t-cert', t.cert); setVal('t-key', t.key);
    setVal('t-validity', t.validity);
    setVal('t-dns-names', (t['dns-names'] || []).join(', '));
    setVal('t-ip-addresses', (t['ip-addresses'] || []).join(', '));
    setVal('t-acme-domain', t['acme-domain']); setVal('t-acme-email', t['acme-email']);
    setVal('t-acme-http-port', t['acme-http-port'] ? String(t['acme-http-port']) : '');
    updateTLSVisibility(getRadio('tls-mode'));
  }
  function updateTLSVisibility(mode) {
    document.querySelectorAll('.tls-group').forEach(function (g) {
      g.style.display = g.classList.contains('tls-' + mode) ? '' : 'none';
    });
  }
  function collectTLS() {
    var t = (cfg.server.tls) || (cfg.server.tls = {});
    t['dns-names'] = splitList(val('t-dns-names'));
    t['ip-addresses'] = splitList(val('t-ip-addresses'));
    t.validity = val('t-validity');
    var mode = getRadio('tls-mode');
    if (mode === 'acme') {
      t['acme-domain'] = val('t-acme-domain'); t['acme-email'] = val('t-acme-email');
      t['acme-http-port'] = intOr('t-acme-http-port', 0);
      t['self-signed'] = false; t.cert = ''; t.key = '';
    } else if (mode === 'cert') {
      t.cert = val('t-cert'); t.key = val('t-key');
      t['self-signed'] = false; t['acme-domain'] = ''; t['acme-email'] = ''; t['acme-http-port'] = 0;
    } else {
      // Self-signed mode: clearing cert/key/acme is enough - buildTLS
      // generates a self-signed cert whenever neither is set, so leave the
      // self-signed flag untouched to avoid a spurious config diff.
      t.cert = ''; t.key = '';
      t['acme-domain'] = ''; t['acme-email'] = ''; t['acme-http-port'] = 0;
    }
  }

  // ---------------- clients ----------------
  function renderClients() {
    var body = $('clients-body');
    if (!cfg.clients.length) {
      body.innerHTML = '<tr><td colspan="6" class="muted">No clients configured.</td></tr>';
      return;
    }
    body.innerHTML = cfg.clients.map(function (c, i) {
      return '<tr data-idx="' + i + '">' +
        '<td><input data-cf="name" value="' + esc(c.name) + '" placeholder="name"></td>' +
        '<td><input data-cf="description" value="' + esc(c.description) + '"></td>' +
        '<td><div class="iprow"><input data-cf="local-ip" value="' + esc(c['local-ip']) + '" placeholder="127.0.42.2">' +
          '<button type="button" class="small" data-auto="' + i + '" title="Auto-assign next free IP">auto</button></div></td>' +
        '<td><input data-cf="public-key" class="keyid" value="' + esc(c['public-key']) + '" placeholder="base64 Ed25519"></td>' +
        '<td><input data-cf="created-at" value="' + esc(c['created-at']) + '" placeholder="now"></td>' +
        '<td><button type="button" class="small" data-cdel="' + i + '">Remove</button></td>' +
        '</tr>';
    }).join('');
    body.querySelectorAll('input[data-cf]').forEach(function (inp) {
      inp.addEventListener('input', function () {
        var idx = +inp.closest('tr').getAttribute('data-idx');
        cfg.clients[idx][inp.getAttribute('data-cf')] = inp.value;
      });
    });
    body.querySelectorAll('button[data-cdel]').forEach(function (b) {
      b.addEventListener('click', function () {
        var idx = +b.getAttribute('data-cdel');
        var name = cfg.clients[idx].name;
        cfg.clients.splice(idx, 1);
        // Mirror `server client remove`: drop services owned by the client so
        // the document stays valid (a dangling owner would fail validation).
        if (name) cfg.services = cfg.services.filter(function (s) { return s.owner !== name; });
        renderClients(); renderServices();
        markDirty();
      });
    });
    body.querySelectorAll('button[data-auto]').forEach(function (b) {
      b.addEventListener('click', function () {
        cfg.clients[+b.getAttribute('data-auto')]['local-ip'] = nextFreeIP();
        renderClients();
        markDirty();
      });
    });
  }
  function inc4(a) { for (var i = 3; i >= 0; i--) { a[i] = (a[i] + 1) & 255; if (a[i] !== 0) break; } }
  function nextFreeIP() {
    var m = (cfg.server.subnet || '127.0.42.0/24').match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)\/(\d+)$/);
    if (!m) return '';
    var base = [+m[1], +m[2], +m[3], +m[4]], prefix = +m[5];
    var first = base.slice(); inc4(first);
    var used = {};
    used[cfg.server['local-ip'] || first.join('.')] = true;
    cfg.clients.forEach(function (c) { if (c['local-ip']) used[c['local-ip']] = true; });
    var total = Math.pow(2, 32 - prefix), addr = first.slice();
    for (var i = 1; i < total; i++) {
      var s = addr.join('.');
      if (!used[s]) return s;
      inc4(addr);
    }
    return '';
  }

  // ---------------- services ----------------
  // The server's effective name: the form's server name when set, otherwise
  // the built-in default. A service owner must be this name or a client name
  // (see config validation), so the owner options follow the live form value.
  function serverName() {
    var n = val('s-name');
    if (!n && cfg && cfg.server && typeof cfg.server.name === 'string') n = cfg.server.name;
    return (n || '').trim() || 'server';
  }
  function field(label, control, hint) {
    return '<div class="field"><label>' + esc(label) + '</label>' + control +
      (hint ? '<div class="hint">' + esc(hint) + '</div>' : '') + '</div>';
  }
  function renderServices() {
    var box = $('services-list');
    if (!cfg.services.length) { box.innerHTML = '<p class="muted">No services configured.</p>'; return; }
    box.innerHTML = cfg.services.map(serviceCard).join('');
  }
  function serviceCard(s, i) {
    var owners = [serverName()].concat(cfg.clients.map(function (c) { return c.name; }).filter(Boolean));
    if (s.owner && owners.indexOf(s.owner) < 0) owners.unshift(s.owner);
    var ownerOpts = owners.map(function (o) {
      return '<option value="' + esc(o) + '"' + (o === s.owner ? ' selected' : '') + '>' + esc(o) + '</option>';
    }).join('');
    var portRows = (s.ports || []).map(function (p, pi) {
      return '<div class="portrow" data-pi="' + pi + '">' +
        '<input type="number" data-pf="port" min="1" max="65535" value="' + (p.port || '') + '" placeholder="port">' +
        '<select data-pf="protocol"><option value="tcp"' + (p.protocol !== 'udp' ? ' selected' : '') + '>tcp</option>' +
        '<option value="udp"' + (p.protocol === 'udp' ? ' selected' : '') + '>udp</option></select>' +
        '<button type="button" class="small" data-pdel="' + pi + '">×</button></div>';
    }).join('');
    var accessBox = cfg.clients.map(function (c) {
      var checked = (s['access-clients'] || []).indexOf(c.name) >= 0;
      return '<label class="chk"><input type="checkbox" data-ac="' + esc(c.name) + '"' + (checked ? ' checked' : '') + '> ' + esc(c.name) + '</label>';
    }).join('') || '<span class="muted">no clients yet</span>';
    var iconPreview = s.icon ? '<img class="icon-preview" src="data:image/png;base64,' + esc(s.icon) + '">' : '';
    return '<div class="svc" data-idx="' + i + '">' +
      '<div class="svc-head"><input class="svc-name" data-sf="name" value="' + esc(s.name) + '" placeholder="service name">' +
        '<button type="button" class="small" data-sdel="' + i + '">Remove service</button></div>' +
      '<div class="grid">' +
        field('Description', '<input data-sf="description" value="' + esc(s.description) + '">') +
        field('Owner', '<select data-sf="owner">' + ownerOpts + '</select>', 'The server itself or a client name.') +
        field('Listen address', '<input data-sf="listen-address" value="' + esc(s['listen-address']) + '" placeholder="127.0.0.1">') +
      '</div>' +
      field('Ports', '<div class="ports">' + portRows + '</div><button type="button" class="small" data-padd="' + i + '">+ Add port</button>') +
      field('HTTP service', '<label class="chk"><input type="checkbox" data-sh="http"' + (s.http ? ' checked' : '') + '> HTTP (web) service', 'Links the service in the status table and adds a browser button in the client, opening it at "http://<ip>:<port>".') +
      '<div class="field"><label>Access</label><div class="accessmode">' +
        '<label class="chk"><input type="radio" name="acc-' + i + '" value="all"' + (s['access-all'] ? ' checked' : '') + '> Everyone</label>' +
        '<label class="chk"><input type="radio" name="acc-' + i + '" value="list"' + (!s['access-all'] ? ' checked' : '') + '> Only selected clients</label>' +
      '</div><div class="clients-access' + (s['access-all'] ? ' hidden' : '') + '">' + accessBox + '</div></div>' +
      field('Icon (PNG)', '<div class="iconrow">' + iconPreview +
        '<input type="file" accept="image/png" data-icon="' + i + '"><button type="button" class="small" data-iclear="' + i + '">Clear</button></div>') +
      '</div>';
  }

  var servicesList = $('services-list');
  function svcIdx(node) { return +node.closest('.svc').getAttribute('data-idx'); }
  servicesList.addEventListener('input', onServiceInput);
  servicesList.addEventListener('change', onServiceInput);
  function onServiceInput(e) {
    var t = e.target;
    if (t.hasAttribute('data-sf')) { cfg.services[svcIdx(t)][t.getAttribute('data-sf')] = t.value; return; }
    if (t.hasAttribute('data-sh')) { cfg.services[svcIdx(t)][t.getAttribute('data-sh')] = t.checked; return; }
    if (t.hasAttribute('data-pf')) {
      var row = t.closest('.portrow'), pi = +row.getAttribute('data-pi'), idx = svcIdx(t);
      if (t.getAttribute('data-pf') === 'port') cfg.services[idx].ports[pi].port = parseInt(t.value, 10) || 0;
      else cfg.services[idx].ports[pi].protocol = t.value;
      return;
    }
    if (t.hasAttribute('data-ac')) {
      var idx2 = svcIdx(t), svc = cfg.services[idx2];
      if (svc['access-all']) return;
      var list = [];
      t.closest('.svc').querySelectorAll('input[data-ac]').forEach(function (c) { if (c.checked) list.push(c.getAttribute('data-ac')); });
      svc['access-clients'] = list;
      return;
    }
    if (t.type === 'radio' && t.name && t.name.indexOf('acc-') === 0) {
      var idx3 = svcIdx(t);
      cfg.services[idx3]['access-all'] = (t.value === 'all');
      var box = t.closest('.svc').querySelector('.clients-access');
      box.style.display = cfg.services[idx3]['access-all'] ? 'none' : '';
      return;
    }
    if (t.hasAttribute('data-icon')) {
      var idx4 = +t.getAttribute('data-icon'), file = t.files && t.files[0];
      if (!file) return;
      var reader = new FileReader();
      reader.onload = function () {
        var res = String(reader.result);
        cfg.services[idx4].icon = res.indexOf(',') >= 0 ? res.slice(res.indexOf(',') + 1) : res;
        renderServices();
        markDirty();
      };
      reader.readAsDataURL(file);
      return;
    }
  }
  servicesList.addEventListener('click', function (e) {
    var t = e.target;
    if (t.hasAttribute('data-sdel')) { cfg.services.splice(+t.getAttribute('data-sdel'), 1); renderServices(); markDirty(); }
    else if (t.hasAttribute('data-padd')) { cfg.services[+t.getAttribute('data-padd')].ports.push({ port: 0, protocol: 'tcp' }); renderServices(); markDirty(); }
    else if (t.hasAttribute('data-pdel')) {
      var idx = svcIdx(t); cfg.services[idx].ports.splice(+t.getAttribute('data-pdel'), 1); renderServices(); markDirty();
    } else if (t.hasAttribute('data-iclear')) { cfg.services[+t.getAttribute('data-iclear')].icon = ''; renderServices(); markDirty(); }
  });

  // ---------------- add buttons ----------------
  $('add-client').addEventListener('click', function () {
    cfg.clients.push({ name: '', description: '', 'local-ip': nextFreeIP(), 'public-key': '', 'created-at': new Date().toISOString() });
    renderClients();
    markDirty();
  });
  $('add-service').addEventListener('click', function () {
    cfg.services.push({ name: '', description: '', icon: '', http: false, owner: serverName(), ports: [{ port: 0, protocol: 'tcp' }], 'access-all': true, 'access-clients': [], 'listen-address': '' });
    renderServices();
    markDirty();
  });

  // ---------------- live validation ----------------
  function setSaveEnabled(enabled) {
    document.querySelectorAll('.save-btn').forEach(function (b) { b.disabled = !enabled; });
  }
  function markDirty() { dirty = true; scheduleValidate(); }
  function onEdit(e) {
    if (e && e.target && e.target.closest && e.target.closest('#tab-advanced')) return;
    markDirty();
  }
  function scheduleValidate() {
    if (!cfg) return;
    setAllStatus('Checking…', 'muted');
    if (validateTimer) clearTimeout(validateTimer);
    validateTimer = setTimeout(runValidate, 350);
  }
  function runValidate() {
    if (!cfg) return;
    collectServer(); collectTLS();
    var localErr = validateLocal();
    if (localErr) { setAllStatus(localErr, 'err'); setSaveEnabled(false); return; }
    var seq = ++validateSeq;
    fetch('/api/config/validate', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
      body: JSON.stringify({ config: cfg })
    }).then(function (r) { return r.json(); }).then(function (d) {
      if (seq !== validateSeq || !d) return;
      if (d.valid) {
        setSaveEnabled(true);
        setAllStatus(dirty ? 'Unsaved changes - all values valid.' : '', 'muted');
      } else {
        setSaveEnabled(false);
        setAllStatus(d.error || 'Invalid configuration.', 'err');
      }
    }).catch(function () { setSaveEnabled(true); });
  }
  ['tab-settings', 'tab-tls', 'tab-clients', 'tab-services'].forEach(function (id) {
    var sec = $(id);
    sec.addEventListener('input', onEdit);
    sec.addEventListener('change', onEdit);
  });

  // ---------------- save ----------------
  function showRestartBanner(fields) {
    var b = $('restart-banner');
    b.innerHTML = 'Saved. <strong>' + esc((fields || []).join(', ')) +
      '</strong> only take(s) effect after a server restart.';
    b.classList.remove('hidden');
  }
  function hideRestartBanner() { $('restart-banner').classList.add('hidden'); }

  // validateLocal catches form states the server would silently normalize
  // (an empty "only selected clients" list is stored as unrestricted access).
  function validateLocal() {
    for (var i = 0; i < cfg.services.length; i++) {
      var s = cfg.services[i];
      if (!s['access-all'] && (!s['access-clients'] || !s['access-clients'].length)) {
        return 'Service "' + (s.name || ('#' + (i + 1))) + '": select at least one client, or choose "Everyone".';
      }
    }
    return '';
  }

  function save() {
    collectServer(); collectTLS();
    var localErr = validateLocal();
    if (localErr) { setAllStatus(localErr, 'err'); setSaveEnabled(false); return; }
    setAllStatus('Saving…', 'muted');
    fetch('/api/config/structured', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
      body: JSON.stringify({ revision: revision, config: cfg })
    }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, code: r.status, d: d }; }); })
      .then(function (res) {
        if (res.ok) {
          dirty = false;
          validateSeq++;
          if (validateTimer) { clearTimeout(validateTimer); validateTimer = null; }
          if (res.d.revision) revision = res.d.revision;
          if (res.d['restart-required']) showRestartBanner(res.d['restart-fields']); else hideRestartBanner();
          setAllStatus('Saved at ' + fmtTime() + '.', 'ok');
          setSaveEnabled(true);
          refreshStatus();
        } else {
          setAllStatus('Save failed: ' + ((res.d && res.d.error) || ('HTTP ' + res.code)), 'err');
          setSaveEnabled(true);
        }
      }).catch(function (e) { setAllStatus('Save failed: ' + e, 'err'); setSaveEnabled(true); });
  }
  document.querySelectorAll('.save-btn').forEach(function (b) { b.addEventListener('click', save); });

  function regenToken() {
    if (!window.confirm('Regenerate the join-path token? Existing join links stop working.')) return;
    fetch('/api/join-path/regenerate', { method: 'POST', headers: { 'X-Umbralink-CSRF': 'umbralink' } })
      .then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
      .then(function (res) {
        if (!res.ok) { alert('Failed: ' + ((res.d && res.d.error) || 'unknown')); return; }
        setVal('s-join-path', res.d['join-path']);
        if (cfg && cfg.server) cfg.server['join-path'] = res.d['join-path'];
        // The regenerate rewrote the file, so adopt the new revision or the
        // next structured Save would be rejected as stale.
        if (res.d.revision) revision = res.d.revision;
        refreshStatus();
        alert('New join endpoint:\n' + res.d['join-endpoint']);
      }).catch(function (e) { alert('Failed: ' + e); });
  }
  $('regen-token').addEventListener('click', regenToken);
  $('regen-token-2').addEventListener('click', regenToken);

  // ---------------- raw YAML (advanced) ----------------
  var yaml = $('yaml');
  function setStatus(text, cls) { var e = $('status'); e.textContent = text; e.className = cls || 'muted'; }
  function refreshConfig() {
    return fetch('/api/config').then(function (r) {
      if (!r.ok) throw new Error('HTTP ' + r.status);
      return r.json();
    }).then(function (d) {
      yaml.value = d.yaml;
      rawRevision = d.revision || '';
      $('cfg-path').textContent = d.path || '';
    });
  }
  $('save-yaml').addEventListener('click', function () {
    setStatus('saving…');
    fetch('/api/config', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
      body: JSON.stringify({ yaml: yaml.value, revision: rawRevision })
    }).then(function (r) { return r.json().then(function (d) { return { ok: r.ok, d: d }; }); })
      .then(function (res) {
        if (res.ok) {
          if (res.d.revision) { rawRevision = res.d.revision; revision = res.d.revision; }
          setStatus('Saved at ' + fmtTime() + ' - configuration applied.', 'ok');
          refreshStatus(); loadStructured();
        }
        else setStatus('Save failed: ' + (res.d && res.d.error || 'unknown error'), 'err');
      }).catch(function (e) { setStatus('Save failed: ' + e, 'err'); });
  });
  $('reload').addEventListener('click', function () {
    refreshConfig().then(function () { setStatus('Reloaded from file at ' + fmtTime(), 'ok'); })
      .catch(function (e) { setStatus('Reload failed: ' + e, 'err'); });
  });

  // ---------------- HTTP API ----------------
  var apiState = null;

  function apiEl(tag, cls, text) {
    var e = document.createElement(tag);

    if (cls) e.className = cls;

    if (text != null) e.textContent = text;

    return e;
  }

  function apiDate(iso) {
    if (!iso) return 'never';

    var d = new Date(iso);

    if (isNaN(d.getTime())) return iso;

    function p(n) { return n < 10 ? '0' + n : '' + n; }

    return d.getFullYear() + '-' + p(d.getMonth() + 1) + '-' + p(d.getDate()) + ' ' + p(d.getHours()) + ':' + p(d.getMinutes()) + ':' + p(d.getSeconds());
  }

  function apiErr(d, fallback) {
    if (d && (d.error || d.detail)) return d.error || d.detail;

    return fallback || 'request failed';
  }

  function apiJson(url, opts) {
    return fetch(url, opts).then(function (r) {
      return r.text().then(function (t) {
        var d = null;

        try { d = t ? JSON.parse(t) : null; } catch (e) {}

        return { ok: r.ok, status: r.status, d: d };
      });
    });
  }

  function closeAPIModal() {
    $('api-modal').classList.add('hidden');

    $('api-modal-body').replaceChildren();

    $('api-modal-actions').replaceChildren();
  }

  function openAPIModal(title, nodes, actions) {
    $('api-modal-title').textContent = title;

    var body = $('api-modal-body');

    body.replaceChildren();

    nodes.forEach(function (n) { body.appendChild(n); });

    var foot = $('api-modal-actions');

    foot.replaceChildren();

    actions.forEach(function (a) { foot.appendChild(a); });

    $('api-modal').classList.remove('hidden');
  }

  $('api-modal-close').addEventListener('click', closeAPIModal);

  $('api-modal').addEventListener('click', function (e) {
    if (e.target === $('api-modal')) closeAPIModal();
  });

  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape' && !$('api-modal').classList.contains('hidden')) closeAPIModal();
  });

  function apiButton(text, cls, fn) {
    var b = apiEl('button', cls || '', text);

    b.type = 'button';

    b.addEventListener('click', fn);

    return b;
  }

  function apiConfirm(title, message, confirmText, fn) {
    var p = apiEl('p', 'prewrap', message);

    openAPIModal(title, [p], [
      apiButton('Cancel', '', closeAPIModal),
      apiButton(confirmText, 'primary', function () { closeAPIModal(); fn(); })
    ]);
  }

  function renderHTTPAPI(d) {
    apiState = d;

    var st = d.status || {};
    var s = st.settings || {};

    $('api-enabled').checked = !!s.enabled;

    setVal('api-address', s.listenAddress || '127.0.0.1');

    setVal('api-port', s.port || 8008);

    var statusEl = $('api-status');

    statusEl.className = 'api-status';

    var msg = '';

    if (!s.enabled) msg = 'Status: disabled.';
    else if (st.running) {
      msg = 'Status: listening on ' + st.url + '.';

      if (st.listenError) msg += ' The desired address could not be bound (' + st.listenError + '), so the previous listener is still serving.';

      msg += '\nSwagger UI: ' + st.url + '/api/docs';
    } else {
      msg = st.listenError ? ('Status: enabled but not listening: ' + st.listenError + '.') : 'Status: enabled but not listening.';

      statusEl.classList.add('err');
    }

    if (st.accessLogError) {
      msg += '\nAccess log file error: ' + st.accessLogError;

      statusEl.classList.add('err');
    } else if (st.running && st.listenError) {
      statusEl.classList.add('err');
    }

    statusEl.textContent = msg;

    var warn = $('api-warning');

    if (s.listenAddress && !/^(127\.|::1$|localhost$)/.test(s.listenAddress) && s.enabled) {
      warn.textContent = 'Warning: this API is bound beyond loopback and uses plain HTTP. Access tokens and responses cross the network unencrypted.';

      warn.classList.remove('hidden');
    } else {
      warn.classList.add('hidden');
    }

    var tbody = $('api-tokens-body');

    tbody.replaceChildren();

    var tokens = d.tokens || [];

    if (!tokens.length) {
      var empty = apiEl('tr');
      var cell = apiEl('td', 'muted', 'No access tokens yet. Without a token every action request is rejected (401).');

      cell.colSpan = 5;

      empty.appendChild(cell);

      tbody.appendChild(empty);

      return;
    }

    tokens.forEach(function (tok) {
      var tr = apiEl('tr');

      tr.appendChild(apiEl('td', '', tok.label));

      var idCell = apiEl('td', 'keyid', tok.id);

      tr.appendChild(idCell);

      tr.appendChild(apiEl('td', '', apiDate(tok.createdAt)));

      tr.appendChild(apiEl('td', '', apiDate(tok.lastUsed)));

      var actions = apiEl('td');
      var logBtn = apiButton('Access log', 'small', function () { showAPILogs(tok.id, tok.label); });
      var revokeBtn = apiButton('Revoke', 'small', function () { confirmAPITokenRevoke(tok); });

      actions.appendChild(logBtn);

      actions.appendChild(document.createTextNode(' '));

      actions.appendChild(revokeBtn);

      tr.appendChild(actions);

      tbody.appendChild(tr);
    });
  }

  function refreshHTTPAPI() {
    return apiJson('/api/http-api').then(function (res) {
      if (!res.ok) throw new Error(apiErr(res.d, 'HTTP ' + res.status));

      renderHTTPAPI(res.d);

      $('api-settings-msg').textContent = '';
    }).catch(function (e) {
      var statusEl = $('api-status');

      statusEl.className = 'api-status err';

      statusEl.textContent = 'HTTP API is unavailable: ' + e.message;
    });
  }

  function applyHTTPAPI(next, msgEl) {
    msgEl.textContent = 'Applying…';

    msgEl.className = 'status muted';

    return apiJson('/api/http-api/settings', {
      method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
      body: JSON.stringify(next)
    }).then(function (res) {
      if (!res.ok) throw new Error(apiErr(res.d, 'HTTP ' + res.status));

      renderHTTPAPI(res.d);

      msgEl.textContent = 'Applied at ' + fmtTime() + '.';

      msgEl.className = 'status ok';
    }).catch(function (e) {
      msgEl.textContent = 'Not applied: ' + e.message;

      msgEl.className = 'status err';
    });
  }

  $('api-apply').addEventListener('click', function () {
    var port = parseInt(val('api-port'), 10);
    var next = { enabled: $('api-enabled').checked, listenAddress: val('api-address'), port: port };
    var msgEl = $('api-settings-msg');

    if (!next.listenAddress) { msgEl.textContent = 'Enter a listen IP address.'; msgEl.className = 'status err'; return; }

    if (isNaN(port) || port < 1 || port > 65535) { msgEl.textContent = 'Port must be between 1 and 65535.'; msgEl.className = 'status err'; return; }

    if (next.enabled && !/^(127\.|::1$|localhost$)/.test(next.listenAddress)) {
      apiConfirm('Expose the HTTP API beyond loopback?',
        'The API uses plain HTTP. Binding it to ' + next.listenAddress + ' sends access tokens and responses unencrypted over the network.\n\nContinue?',
        'Bind anyway', function () { applyHTTPAPI(next, msgEl); });

      return;
    }

    applyHTTPAPI(next, msgEl);
  });

  function showCreatedToken(token) {
    var p = apiEl('p', '', 'Copy this token now. It is stored only as a hash and cannot be shown again. If you lose it, revoke it and create a new one.');
    var input = apiEl('input', 'api-token-secret');

    input.readOnly = true;

    input.value = token.token;

    function copyIt() {
      if (navigator.clipboard) navigator.clipboard.writeText(token.token).then(function () {
        alert('Token copied to the clipboard.');
      }).catch(function () { input.select(); });
      else { input.focus(); input.select(); }
    }

    openAPIModal('Access token created', [p, input], [
      apiButton('Copy token', 'primary', copyIt),
      apiButton('Close', '', closeAPIModal)
    ]);

    input.focus();

    input.select();
  }

  $('api-create-token').addEventListener('click', function () {
    var label = apiEl('input');

    label.placeholder = 'e.g. home automation';

    label.maxLength = 64;

    var p = apiEl('p', '', 'Choose a label so you can recognize this token later. The token itself is shown only once after creation.');
    var msg = apiEl('div', 'status err');

    openAPIModal('Create access token', [p, label, msg], [
      apiButton('Cancel', '', closeAPIModal),
      apiButton('Create', 'primary', function () {
        msg.textContent = '';

        apiJson('/api/http-api/tokens', {
          method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
          body: JSON.stringify({ label: label.value })
        }).then(function (res) {
          if (!res.ok) throw new Error(apiErr(res.d, 'HTTP ' + res.status));

          renderHTTPAPI(res.d.state);

          showCreatedToken(res.d.token);
        }).catch(function (e) { msg.textContent = e.message; });
      })
    ]);

    label.focus();
  });

  function confirmAPITokenRevoke(tok) {
    apiConfirm('Revoke access token',
      'Revoke "' + tok.label + '" (ID ' + tok.id + ')?\n\nRequests using this token will fail immediately. This cannot be undone; create a new token instead.',
      'Revoke', function () {
        var msg = $('api-settings-msg');

        apiJson('/api/http-api/tokens/revoke', {
          method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Umbralink-CSRF': 'umbralink' },
          body: JSON.stringify({ id: tok.id })
        }).then(function (res) {
          if (!res.ok) throw new Error(apiErr(res.d, 'HTTP ' + res.status));

          renderHTTPAPI(res.d);
        }).catch(function (e) { msg.textContent = 'Revoke failed: ' + e.message; msg.className = 'status err'; });
      });
  }

  function showAPILogs(tokenId, title) {
    var wrap = apiEl('div', 'api-log-wrap');
    var table = apiEl('table', 'api-log-table');
    var thead = apiEl('thead');
    var hr = apiEl('tr');

    ['Time', 'Status', 'Duration', 'Endpoint', 'Remote', tokenId ? '' : 'Token'].forEach(function (h) {
      if (h) hr.appendChild(apiEl('th', '', h));
    });

    thead.appendChild(hr);

    table.appendChild(thead);

    var tbody = apiEl('tbody');

    table.appendChild(tbody);

    wrap.appendChild(table);

    function load() {
      tbody.replaceChildren();

      var loading = apiEl('tr');
      var c = apiEl('td', 'muted', 'loading…');

      c.colSpan = 6;

      loading.appendChild(c);

      tbody.appendChild(loading);

      var url = '/api/http-api/logs?limit=200' + (tokenId ? '&tokenId=' + encodeURIComponent(tokenId) : '');

      apiJson(url).then(function (res) {
        if (!res.ok) throw new Error(apiErr(res.d, 'HTTP ' + res.status));

        tbody.replaceChildren();

        var entries = res.d.entries || [];

        if (!entries.length) {
          var tr0 = apiEl('tr');
          var td0 = apiEl('td', 'muted', 'No API requests recorded for this view yet.');

          td0.colSpan = 6;

          tr0.appendChild(td0);

          tbody.appendChild(tr0);

          return;
        }

        entries.forEach(function (e) {
          var tr = apiEl('tr');

          tr.appendChild(apiEl('td', '', apiDate(e.time)));

          tr.appendChild(apiEl('td', '', String(e.status)));

          tr.appendChild(apiEl('td', '', (e.durationMs || 0) + ' ms'));

          tr.appendChild(apiEl('td', 'keyid', e.endpoint));

          tr.appendChild(apiEl('td', '', e.remote || '-'));

          if (!tokenId) tr.appendChild(apiEl('td', 'keyid', e.tokenId || 'unauthenticated'));

          tbody.appendChild(tr);
        });
      }).catch(function (e) {
        tbody.replaceChildren();

        var tr = apiEl('tr');
        var td = apiEl('td', 'status err', e.message);

        td.colSpan = 6;

        tr.appendChild(td);

        tbody.appendChild(tr);
      });
    }

    load();

    openAPIModal(title + ' · access log', [wrap], [
      apiButton('Refresh', '', load),
      apiButton('Close', 'primary', closeAPIModal)
    ]);
  }

  $('api-all-logs').addEventListener('click', function () { showAPILogs('', 'All requests'); });

  // ---------------- boot ----------------
  loadStructured().catch(function (e) { setAllStatus('Failed to load configuration: ' + e, 'err'); });
  refreshStatus();
  refreshJoinRequests();
  setInterval(refreshStatus, 3000);
  setInterval(refreshJoinRequests, 5000);
})();
