import { describe, expect, it } from 'vitest';
import {
  filterServices, iconDataUrl, localValidationError, nextFreeIP, serviceMatchesQuery,
  validateService, wildcardRegExp,
} from '../src/utils.js';

const baseCfg = {
  server: { name: 'srv', subnet: '127.0.42.0/24', 'local-ip': '127.0.42.1' },
  clients: [{ name: 'alice', 'local-ip': '127.0.42.2' }, { name: 'bob', 'local-ip': '127.0.42.3' }],
  services: [],
};

function svc(overrides) {
  return Object.assign({
    name: 'web', description: 'Internal wiki', owner: 'alice', icon: '', http: true,
    ports: [{ port: 8080, protocol: 'tcp' }], 'access-all': true, 'access-clients': [],
    'listen-address': '127.0.0.1',
  }, overrides || {});
}

describe('wildcard search and service filters', () => {
  it('matches plain terms as case-insensitive substrings and supports * and ?', () => {
    const s = svc({ name: 'home-web', description: 'Dashboard for the home', owner: 'alice' });
    expect(serviceMatchesQuery(s, 'wiki')).toBe(false);
    expect(serviceMatchesQuery(s, 'DASH')).toBe(true);
    expect(serviceMatchesQuery(s, 'home*')).toBe(true);
    expect(serviceMatchesQuery(s, 'h?me-*')).toBe(true);
    expect(serviceMatchesQuery(s, 'home-* alice')).toBe(true);
    expect(serviceMatchesQuery(s, 'home-* bob')).toBe(false);
    expect(serviceMatchesQuery(s, '*80*')).toBe(true);
  });

  it('escapes regular-expression characters in searches', () => {
    const re = wildcardRegExp('a.b*');
    expect(re.test('a.b-anything')).toBe(true);
    expect(re.test('axb-anything')).toBe(false);
    const s = svc({ name: 'api', description: 'uses [brackets].' });
    expect(serviceMatchesQuery(s, '[brackets].')).toBe(true);
    expect(serviceMatchesQuery(s, '.*')).toBe(false);
  });

  it('combines owner, protocol and access filters', () => {
    const services = [
      svc({ name: 'web', owner: 'alice' }),
      svc({ name: 'dns', owner: 'bob', http: false, ports: [{ port: 53, protocol: 'udp' }] }),
      svc({ name: 'admin', owner: 'srv', 'access-all': false, 'access-clients': ['alice'] }),
    ];
    expect(filterServices(services, { owner: 'bob' }, 'srv').map(s => s.name)).toEqual(['dns']);
    expect(filterServices(services, { protocol: 'udp' }, 'srv').map(s => s.name)).toEqual(['dns']);
    expect(filterServices(services, { access: 'restricted' }, 'srv').map(s => s.name)).toEqual(['admin']);
    expect(filterServices(services, { access: 'everyone', owner: 'alice' }, 'srv').map(s => s.name)).toEqual(['web']);
    expect(filterServices(services, { query: 'adm*', protocol: 'tcp' }, 'srv').map(s => s.name)).toEqual(['admin']);
  });
});

describe('service validation and access state', () => {
  it('accepts a valid restricted service and rejects an empty selection', () => {
    const restricted = svc({ 'access-all': false, 'access-clients': ['alice'] });
    expect(validateService(restricted, baseCfg, { clientNames: ['alice', 'bob'] })).toEqual({});
    const empty = svc({ 'access-all': false, 'access-clients': [] });
    expect(validateService(empty, baseCfg, { clientNames: ['alice', 'bob'] }).access).toMatch(/Select at least one client/);
  });

  it('only treats duplicate names on the same owner as a conflict', () => {
    const service = svc({ name: 'web', owner: 'alice' });
    expect(validateService(service, baseCfg, {
      clientNames: ['alice', 'bob'], otherServices: [{ name: 'web', owner: 'bob' }],
    })).toEqual({});
    expect(validateService(service, baseCfg, {
      clientNames: ['alice', 'bob'], otherServices: [{ name: 'web', owner: 'alice' }],
    }).name).toMatch(/already has a service/);
  });

  it('reports unknown clients and invalid ports', () => {
    const bad = svc({
      'access-all': false, 'access-clients': ['ghost'],
      ports: [{ port: 0, protocol: 'tcp' }],
    });
    const errors = validateService(bad, baseCfg, { clientNames: ['alice'] });
    expect(errors.access).toMatch(/ghost/);
    expect(errors.ports).toMatch(/between 1 and 65535/);
  });

  it('validates the notification click URL scheme policy', () => {
    expect(validateService(svc({ 'notification-url': 'https://example.com/x' }), baseCfg, {}))
      .toEqual({});
    expect(validateService(svc({ 'notification-url': 'myapp://xyz' }), baseCfg, {})).toEqual({});
    expect(validateService(svc({ 'notification-url': 'javascript:alert(1)' }), baseCfg, {})['notification-url'])
      .toMatch(/not allowed/);
    expect(validateService(svc({ 'notification-url': 'file:///etc/passwd' }), baseCfg, {})['notification-url'])
      .toMatch(/not allowed/);
    expect(validateService(svc({ 'notification-url': 'no-scheme' }), baseCfg, {})['notification-url'])
      .toMatch(/absolute URL/);
    expect(validateService(svc({ 'notification-url': 'https://' }), baseCfg, {})['notification-url'])
      .toMatch(/including the host/);
    expect(validateService(svc({ 'notification-url': 'https://example.com/a b' }), baseCfg, {})['notification-url'])
      .toMatch(/whitespace/);
  });

  it('local validation catches restricted services without clients', () => {
    const cfg = Object.assign({}, baseCfg, { services: [svc({ name: 'x', 'access-all': false, 'access-clients': [] })] });
    expect(localValidationError(cfg)).toMatch(/select at least one client/);
  });
});

describe('helpers', () => {
  it('assigns the next free loopback address', () => {
    expect(nextFreeIP(baseCfg)).toBe('127.0.42.4');
    const noneFreeCfg = Object.assign({}, baseCfg, {
      server: { subnet: '127.0.42.0/30', 'local-ip': '127.0.42.1' },
      clients: [{ name: 'a', 'local-ip': '127.0.42.2' }],
    });
    expect(nextFreeIP(noneFreeCfg)).toBe('');
  });

  it('only turns plausible base64 into image data URLs', () => {
    expect(iconDataUrl('iVBORw0KGgo=')).toBe('data:image/png;base64,iVBORw0KGgo=');
    expect(iconDataUrl('"><script>')).toBe('');
    expect(iconDataUrl('')).toBe('');
  });
});
