// Pure helpers shared by the server web UI. Keeping these free of DOM and
// Preact imports makes them directly testable and keeps feature components
// focused on rendering.

export function clone(value) {
  return JSON.parse(JSON.stringify(value));
}

export function pad2(n) {
  return n < 10 ? '0' + n : String(n);
}

export function formatClock(value) {
  var d = value instanceof Date ? value : new Date();
  return pad2(d.getHours()) + ':' + pad2(d.getMinutes()) + ':' + pad2(d.getSeconds());
}

export function formatTimestamp(value) {
  if (!value) return 'never';
  var d = new Date(value);
  if (isNaN(d.getTime())) return String(value);
  return d.getFullYear() + '-' + pad2(d.getMonth() + 1) + '-' + pad2(d.getDate()) + ' ' +
    pad2(d.getHours()) + ':' + pad2(d.getMinutes()) + ':' + pad2(d.getSeconds());
}

export function formatSeen(value) {
  if (!value) return '-';
  var d = new Date(value);
  if (isNaN(d.getTime())) return String(value);
  return pad2(d.getMonth() + 1) + '/' + pad2(d.getDate()) + ' ' +
    pad2(d.getHours()) + ':' + pad2(d.getMinutes());
}

export function splitList(value) {
  return String(value || '').split(',').map(function (x) { return x.trim(); }).filter(Boolean);
}

export function serverNameFromConfig(cfg) {
  var name = cfg && cfg.server && typeof cfg.server.name === 'string' ? cfg.server.name.trim() : '';
  return name || 'server';
}

export function uniqueClientNames(cfg) {
  var seen = {};
  var out = [];
  ((cfg && cfg.clients) || []).forEach(function (c) {
    var name = String(c.name || '').trim();
    if (!name || seen[name]) return;
    seen[name] = true;
    out.push(name);
  });
  return out;
}

export function newService(owner) {
  return {
    name: '',
    description: '',
    icon: '',
    sound: '',
    'notification-url': '',
    http: false,
    owner: owner || 'server',
    ports: [{ port: 0, protocol: 'tcp' }],
    'access-all': true,
    'access-clients': [],
    'listen-address': '',
  };
}

export function incAddress(a) {
  for (var i = 3; i >= 0; i--) {
    a[i] = (a[i] + 1) & 255;
    if (a[i] !== 0) break;
  }
}

export function nextFreeIP(cfg) {
  var subnet = (cfg && cfg.server && cfg.server.subnet) || '127.0.42.0/24';
  var m = String(subnet).match(/^(\d+)\.(\d+)\.(\d+)\.(\d+)\/(\d+)$/);
  if (!m) return '';
  var base = [+m[1], +m[2], +m[3], +m[4]];
  var prefix = +m[5];
  if (prefix < 0 || prefix > 32) return '';
  var first = base.slice();
  incAddress(first);
  var used = {};
  var local = cfg && cfg.server && cfg.server['local-ip'];
  used[local || first.join('.')] = true;
  ((cfg && cfg.clients) || []).forEach(function (c) {
    if (c['local-ip']) used[c['local-ip']] = true;
  });
  var total = Math.pow(2, 32 - prefix);
  var addr = first.slice();
  for (var i = 1; i < total - 1; i++) {
    var s = addr.join('.');
    if (!used[s]) return s;
    incAddress(addr);
  }
  return '';
}

export function browserPort(service) {
  var ports = service.ports || [];
  for (var i = 0; i < ports.length; i++) {
    if (String(ports[i].protocol).toLowerCase() === 'tcp') return ports[i].port;
  }
  if (ports.length) return ports[0].port;
  return 80;
}

export function localValidationError(cfg) {
  if (!cfg) return '';
  var services = cfg.services || [];
  for (var i = 0; i < services.length; i++) {
    var s = services[i];
    if (!s['access-all'] && (!s['access-clients'] || !s['access-clients'].length)) {
      return 'Service "' + (s.name || ('#' + (i + 1))) +
        '": select at least one client, or choose "Everyone".';
    }
  }
  return '';
}

export function validateService(service, cfg, options) {
  options = options || {};
  var errors = {};
  var name = String(service.name || '').trim();
  if (!name) errors.name = 'Enter a service name.';
  else if (!/^[a-z0-9][a-z0-9-]{0,62}$/.test(name)) {
    errors.name = 'Use lowercase letters, digits and hyphens. Start with a letter or digit (max 63 characters).';
  } else if (options.otherServices && options.otherServices.some(function (other) {
    return String(other.name || '').trim() === name &&
      String(other.owner || '').trim() === String(service.owner || '').trim();
  })) {
    errors.name = 'This owner already has a service with this name.';
  }
  if (!String(service.owner || '').trim()) errors.owner = 'Choose an owner.';
  if (String(service.description || '').length > 256) {
    errors.description = 'Keep the description to 256 characters or fewer.';
  }
  var notifUrl = String(service['notification-url'] || '').trim();
  if (notifUrl) {
    var blocked = ['javascript', 'data', 'file', 'vbscript', 'intent', 'ms-msdt', 'search-ms', 'shell', 'content', 'android-app'];
    var schemeMatch = notifUrl.match(/^([a-zA-Z][a-zA-Z0-9+.-]*):/);
    var badChars = /[\u0000-\u0020\u007f]/.test(notifUrl);
    if (notifUrl.length > 2048) {
      errors['notification-url'] = 'Keep the notification URL to 2048 characters or fewer.';
    } else if (badChars) {
      errors['notification-url'] = 'The notification URL must not contain whitespace or control characters.';
    } else if (!schemeMatch) {
      errors['notification-url'] = 'Enter an absolute URL with a scheme (e.g. https://... or myapp://...).';
    } else if (blocked.indexOf(schemeMatch[1].toLowerCase()) >= 0) {
      errors['notification-url'] = 'The ' + schemeMatch[1].toLowerCase() + ': scheme is not allowed.';
    } else {
      var lowerScheme = schemeMatch[1].toLowerCase();
      if ((lowerScheme === 'http' || lowerScheme === 'https') && !/^https?:\/\/[^/?#]+/i.test(notifUrl)) {
        errors['notification-url'] = 'Enter a full http/https URL including the host.';
      }
    }
  }

  var ports = service.ports || [];
  if (!ports.length) {
    errors.ports = 'Add at least one port.';
  } else {
    var seen = {};
    for (var i = 0; i < ports.length; i++) {
      var p = ports[i];
      var port = Number(p.port);
      var proto = String(p.protocol || '').toLowerCase();
      if (!Number.isInteger(port) || port < 1 || port > 65535) {
        errors.ports = 'Every port must be a whole number between 1 and 65535.';
        break;
      }
      if (proto !== 'tcp' && proto !== 'udp') {
        errors.ports = 'Every port must use TCP or UDP.';
        break;
      }
      var key = port + '/' + proto;
      if (seen[key]) {
        errors.ports = 'Port ' + port + '/' + proto + ' is listed more than once.';
        break;
      }
      seen[key] = true;
    }
  }

  if (!service['access-all']) {
    var selected = service['access-clients'] || [];
    var known = options.clientNames || [];
    var unknown = selected.filter(function (n) { return known.indexOf(n) < 0; });
    if (!selected.length) {
      errors.access = 'Select at least one client, or choose "Everyone".';
    } else if (unknown.length) {
      errors.access = 'Remove the unknown client' + (unknown.length > 1 ? 's' : '') + ' (' +
        unknown.join(', ') + ') or configure ' + (unknown.length > 1 ? 'them' : 'it') + ' first.';
    }
  }
  return errors;
}

export function accessSummary(service) {
  if (service['access-all']) return 'Everyone';
  var names = service['access-clients'] || [];
  if (!names.length) return 'No clients selected';
  if (names.length <= 2) return names.join(', ');
  return names[0] + ', ' + names[1] + ' +' + (names.length - 2);
}

export function serviceSearchFields(service) {
  var ports = (service.ports || []).map(function (p) { return p.port + '/' + p.protocol; }).join(' ');
  var access = service['access-all'] ? 'everyone all' : 'selected clients ' + (service['access-clients'] || []).join(' ');
  return [
    service.name || '',
    service.description || '',
    service.owner || '',
    ports,
    access,
    service['listen-address'] || '',
    service['notification-url'] || '',
    service.http ? 'http web' : '',
  ].map(function (s) { return String(s); });
}

export function escapeRegExp(value) {
  return String(value).replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

export function wildcardRegExp(pattern) {
  var out = '';
  var s = String(pattern);
  for (var i = 0; i < s.length; i++) {
    var ch = s[i];
    if (ch === '*') out += '.*';
    else if (ch === '?') out += '.';
    else out += escapeRegExp(ch);
  }
  return new RegExp('^' + out + '$', 'i');
}

// serviceMatchesQuery accepts whitespace-separated terms. A term containing
// * or ? is matched as a whole-string wildcard against each searchable field;
// a plain term is a case-insensitive substring match. Terms are ANDed.
export function serviceMatchesQuery(service, query) {
  var terms = String(query || '').trim().split(/\s+/).filter(Boolean);
  if (!terms.length) return true;
  var fields = serviceSearchFields(service);
  for (var i = 0; i < terms.length; i++) {
    var term = terms[i];
    if (term.indexOf('*') >= 0 || term.indexOf('?') >= 0) {
      var re = wildcardRegExp(term);
      if (!fields.some(function (f) { return re.test(f); })) return false;
    } else {
      var lower = term.toLowerCase();
      if (!fields.some(function (f) { return f.toLowerCase().indexOf(lower) >= 0; })) return false;
    }
  }
  return true;
}

export function filterServices(services, filters, serverName) {
  filters = filters || {};
  return (services || []).filter(function (s) {
    if (filters.owner && filters.owner !== 'all' && s.owner !== filters.owner) return false;
    if (filters.protocol && filters.protocol !== 'all') {
      if (!(s.ports || []).some(function (p) {
        return String(p.protocol || '').toLowerCase() === filters.protocol;
      })) return false;
    }
    if (filters.access === 'everyone' && !s['access-all']) return false;
    if (filters.access === 'restricted' && s['access-all']) return false;
    return serviceMatchesQuery(s, filters.query);
  });
}

export function serviceOwnerOptions(cfg, serverName) {
  var names = [serverName].concat(uniqueClientNames(cfg));
  ((cfg && cfg.services) || []).forEach(function (s) {
    if (s.owner && names.indexOf(s.owner) < 0) names.push(s.owner);
  });
  return names;
}

export function iconDataUrl(icon) {
  if (!icon) return '';
  var clean = String(icon).replace(/\s+/g, '');
  if (!clean || !/^[A-Za-z0-9+/]+={0,2}$/.test(clean)) return '';
  return 'data:image/png;base64,' + clean;
}

export function isLoopbackAddress(address) {
  return /^(127\.|::1$|localhost$)/.test(String(address || ''));
}

export function formatPorts(service) {
  var ports = service.ports || [];
  if (!ports.length) return '-';
  return ports.map(function (p) { return p.port + '/' + p.protocol; }).join(', ');
}
