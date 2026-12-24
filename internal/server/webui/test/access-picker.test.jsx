// @vitest-environment jsdom
import { afterEach, describe, expect, it, vi } from 'vitest';
import { render } from 'preact';
import { ServiceDialog } from '../src/pages/ServiceDialog.jsx';
import { newService } from '../src/utils.js';

const cfg = {
  server: { name: 'srv', subnet: '127.0.42.0/24', 'local-ip': '127.0.42.1' },
  clients: [{ name: 'alice' }, { name: 'bob' }],
  services: [],
};

function tick() {
  return new Promise(resolve => setTimeout(resolve, 0));
}

async function settle() {
  await tick();
  await tick();
}

describe('AccessPicker inside the service editor', () => {
  let host;
  afterEach(() => {
    if (host) {
      render(null, host);
      host.remove();
      host = null;
    }
    document.body.innerHTML = '';
  });

  it('shows selectable clients as soon as "Only selected clients" is selected', async () => {
    host = document.createElement('div');
    document.body.appendChild(host);
    const service = Object.assign(newService('srv'), { name: 'web' });
    render(<ServiceDialog mode="edit" index={0} service={service} cfg={cfg} serverName="srv" onClose={() => {}} onApply={() => {}} />, host);
    await settle();

    // Preact portals the dialog to document.body.
    const listRadio = document.querySelector('input[type="radio"][value="list"]');
    expect(listRadio).toBeTruthy();
    expect(document.querySelector('.access-clients')).toBeNull();

    listRadio.click();
    await settle();
    const panel = document.querySelector('.access-clients');
    expect(panel).toBeTruthy();
    const labels = Array.from(panel.querySelectorAll('label')).map(el => el.textContent.trim());
    expect(labels).toEqual(['alice', 'bob']);
    // No stale hidden class or CSS-independent hidden wrapper.
    expect(panel.closest('.clients-access')).toBeNull();
    expect(panel.getAttribute('hidden')).toBeNull();
  });

  it('shows an actionable empty state when no clients exist', async () => {
    host = document.createElement('div');
    document.body.appendChild(host);
    const service = Object.assign(newService('srv'), { name: 'web', 'access-all': false });
    render(<ServiceDialog mode="edit" index={0} service={service} cfg={{ ...cfg, clients: [] }} serverName="srv" onClose={() => {}} onApply={() => {}} onGoClients={() => {}} />, host);
    await settle();
    expect(document.body.textContent).toMatch(/No named clients are configured yet/);
    expect(Array.from(document.querySelectorAll('button')).some(b => b.textContent.includes('Go to Clients'))).toBe(true);
  });

  it('submits the selected clients and validates an empty restricted list', async () => {
    host = document.createElement('div');
    document.body.appendChild(host);
    const service = Object.assign(newService('srv'), { name: 'web', 'access-all': false, 'access-clients': [], ports: [{ port: 80, protocol: 'tcp' }] });
    const onApply = vi.fn();
    render(<ServiceDialog mode="edit" index={0} service={service} cfg={cfg} serverName="srv" onClose={() => {}} onApply={onApply} />, host);
    await settle();

    const form = document.querySelector('form[id^="service-form-"]');
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await settle();
    expect(onApply).not.toHaveBeenCalled();
    expect(document.body.textContent).toMatch(/Select at least one client/);

    const alice = Array.from(document.querySelectorAll('.access-clients label')).find(l => l.textContent.includes('alice'));
    alice.querySelector('input').click();
    await settle();
    form.dispatchEvent(new Event('submit', { bubbles: true, cancelable: true }));
    await settle();
    expect(onApply).toHaveBeenCalledTimes(1);
    expect(onApply.mock.calls[0][0]['access-clients']).toEqual(['alice']);
  });
});
