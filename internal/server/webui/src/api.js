const CSRF_HEADER = 'X-Umbralink-CSRF';
const CSRF_VALUE = 'umbralink';

export async function request(url, options) {
  options = options || {};
  var method = options.method || 'GET';
  var headers = Object.assign({}, options.headers || {});
  var init = { method: method, headers: headers, credentials: 'same-origin' };
  if (options.body !== undefined) {
    headers['Content-Type'] = 'application/json';
    init.body = JSON.stringify(options.body);
  }
  if (method !== 'GET' && method !== 'HEAD') headers[CSRF_HEADER] = CSRF_VALUE;

  var res = await fetch(url, init);
  var text = await res.text();
  var data = null;
  if (text) {
    try { data = JSON.parse(text); } catch (e) { data = null; }
  }
  return { ok: res.ok, status: res.status, data: data, text: text };
}

export function apiError(data, fallback) {
  if (data && (data.error || data.detail)) return data.error || data.detail;
  if (typeof data === 'string' && data) return data;
  return fallback || 'request failed';
}

export async function getStatus() {
  return request('/api/status');
}

export async function getStructuredConfig() {
  return request('/api/config/structured');
}

export async function saveStructuredConfig(revision, config) {
  return request('/api/config/structured', {
    method: 'POST',
    body: { revision: revision, config: config },
  });
}

export async function validateStructuredConfig(config, signal) {
  if (signal) {
    var res = await fetch('/api/config/validate', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        [CSRF_HEADER]: CSRF_VALUE,
      },
      credentials: 'same-origin',
      body: JSON.stringify({ config: config }),
      signal: signal,
    });
    var text = await res.text();
    var data = null;
    try { data = text ? JSON.parse(text) : null; } catch (e) { data = null; }
    return { ok: res.ok, status: res.status, data: data };
  }
  return request('/api/config/validate', { method: 'POST', body: { config: config } });
}

export async function regenerateJoinToken() {
  return request('/api/join-path/regenerate', { method: 'POST' });
}

export async function getRawConfig() {
  return request('/api/config');
}

export async function saveRawConfig(yaml, revision) {
  return request('/api/config', { method: 'POST', body: { yaml: yaml, revision: revision } });
}

export async function getJoinRequests() {
  return request('/api/join-requests');
}

export async function joinRequestAction(action, fingerprint, ip) {
  return request('/api/join-requests/' + action, {
    method: 'POST',
    body: { fingerprint: fingerprint, ip: ip || '' },
  });
}

export async function getServiceRequests() {
  return request('/api/service-requests');
}

export async function serviceRequestAction(action, owner, service) {
  return request('/api/service-requests/' + action, {
    method: 'POST',
    body: { owner: owner, service: service },
  });
}

export async function getLogs(lines) {
  return request('/api/logs?lines=' + encodeURIComponent(lines));
}

export async function getHttpApi() {
  return request('/api/http-api');
}

export async function applyHttpApiSettings(settings) {
  return request('/api/http-api/settings', { method: 'POST', body: settings });
}

export async function createHttpApiToken(label) {
  return request('/api/http-api/tokens', { method: 'POST', body: { label: label } });
}

export async function revokeHttpApiToken(id) {
  return request('/api/http-api/tokens/revoke', { method: 'POST', body: { id: id } });
}

export async function getHttpApiLogs(tokenId) {
  var url = '/api/http-api/logs?limit=200';
  if (tokenId) url += '&tokenId=' + encodeURIComponent(tokenId);
  return request(url);
}
