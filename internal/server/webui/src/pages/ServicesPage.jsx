import { useMemo, useState } from 'preact/hooks';
import { useDialogs, useToast } from '../dialogs.jsx';
import {
  accessSummary, filterServices, formatPorts, iconDataUrl, newService,
  serverNameFromConfig, serviceOwnerOptions, uniqueClientNames,
} from '../utils.js';
import { Icon, SaveBar } from '../ui.jsx';
import { ServiceDialog } from './ServiceDialog.jsx';
import { ServiceRequestsSection } from './ServiceRequestsSection.jsx';

var EMPTY_FILTERS = { query: '', owner: 'all', protocol: 'all', access: 'all' };

export function ServicesPage(props) {
  var dialogs = useDialogs();
  var notify = useToast();
  var cfg = props.cfg;
  var services = cfg.services || [];
  var serverName = serverNameFromConfig(cfg);
  var [filters, setFilters] = useState(EMPTY_FILTERS);
  var [modal, setModal] = useState(null);

  var owners = serviceOwnerOptions(cfg, serverName);
  var filtered = useMemo(function () {
    return filterServices(services, filters, serverName);
  }, [cfg, filters.query, filters.owner, filters.protocol, filters.access, serverName]);

  var filterActive = filters.query.trim() !== '' || filters.owner !== 'all' ||
    filters.protocol !== 'all' || filters.access !== 'all';

  function setFilter(name, value) {
    setFilters(function (prev) { return Object.assign({}, prev, { [name]: value }); });
  }

  function clearFilters() { setFilters(EMPTY_FILTERS); }

  function openCreate() {
    setModal({ mode: 'create', index: -1, service: newService(serverName) });
  }

  function openEdit(service, index) {
    setModal({ mode: 'edit', index: index, service: service });
  }

  function applyService(updated) {
    var m = modal;
    props.updateConfig(function (next) {
      if (!next.services) next.services = [];
      if (m.mode === 'edit') next.services[m.index] = updated;
      else next.services.push(updated);
    });
    setModal(null);
    notify(m.mode === 'edit' ? 'Service updated in the draft. Save to apply.' : 'Service added to the draft. Save to apply.');
  }

  async function deleteService(service, index) {
    var name = String(service.name || '').trim() || ('service #' + (index + 1));
    var ok = await dialogs.confirm({
      title: 'Delete service',
      message: 'Delete "' + name + '"' + (service.description ? ' (' + service.description + ')' : '') + '?\n\n' +
        'It is removed from the draft. Other unsaved edits are kept. Save the configuration to apply the removal.',
      confirmLabel: 'Delete service',
      danger: true,
    });
    if (!ok) return;
    props.updateConfig(function (next) {
      next.services.splice(index, 1);
    });
    notify('Service "' + name + '" removed from the draft. Save to apply.');
  }

  return (
    <section className={'tab' + (props.active ? ' active' : '')} id="tab-services">
      <ServiceRequestsSection
        active={props.active}
        requests={props.serviceRequests || []}
        refreshRequests={props.refreshServiceRequests}
        loadConfig={props.loadConfig} />

      <section className="card">
        <div className="row">
          <div>
            <h2 className="h0">Services</h2>
            <div className="muted">Manage the services the server and its clients expose.</div>
          </div>
          <button type="button" className="primary" onClick={openCreate}><Icon name="plus" /> Add service</button>
        </div>

        {!!services.length && (
          <div className="service-toolbar" role="search" aria-label="Filter services">
            <div className="toolbar-field search-field">
              <label htmlFor="svc-search">Search</label>
              <div className="search-input">
                <Icon name="search" />
                <input id="svc-search" value={filters.query} placeholder="Name, owner, port… (* and ? wildcards)"
                  onInput={function (e) { setFilter('query', e.target.value); }} />
              </div>
            </div>
            <div className="toolbar-field">
              <label htmlFor="svc-filter-owner">Owner</label>
              <select id="svc-filter-owner" value={filters.owner}
                onChange={function (e) { setFilter('owner', e.target.value); }}>
                <option value="all">All owners</option>
                {owners.map(function (o) {
                  return <option key={o} value={o}>{o}{o === serverName ? ' (server)' : ''}</option>;
                })}
              </select>
            </div>
            <div className="toolbar-field">
              <label htmlFor="svc-filter-protocol">Protocol</label>
              <select id="svc-filter-protocol" value={filters.protocol}
                onChange={function (e) { setFilter('protocol', e.target.value); }}>
                <option value="all">TCP and UDP</option>
                <option value="tcp">TCP</option>
                <option value="udp">UDP</option>
              </select>
            </div>
            <div className="toolbar-field">
              <label htmlFor="svc-filter-access">Access</label>
              <select id="svc-filter-access" value={filters.access}
                onChange={function (e) { setFilter('access', e.target.value); }}>
                <option value="all">Any access</option>
                <option value="everyone">Everyone</option>
                <option value="restricted">Selected clients</option>
              </select>
            </div>
            {filterActive && (
              <button type="button" className="small toolbar-clear" onClick={clearFilters}>Clear filters</button>
            )}
          </div>
        )}

        {!!services.length && (
          <div className="result-summary muted" role="status">
            Showing {filtered.length} of {services.length} service{services.length === 1 ? '' : 's'}
            {filterActive ? ' matching the current filters' : ''}.
          </div>
        )}

        {!services.length && (
          <div className="empty-state">
            <div className="empty-icon" aria-hidden="true"><Icon name="services" /></div>
            <h3>No services configured</h3>
            <p className="muted">Add a service to expose a TCP or UDP port through the server.</p>
            <button type="button" className="primary" onClick={openCreate}><Icon name="plus" /> Add service</button>
          </div>
        )}

        {!!services.length && filtered.length === 0 && (
          <div className="empty-state">
            <div className="empty-icon" aria-hidden="true"><Icon name="search" /></div>
            <h3>No services match these filters</h3>
            <p className="muted">Try a broader search or clear the active filters.</p>
            <button type="button" onClick={clearFilters}>Clear filters</button>
          </div>
        )}

        {!!filtered.length && (
          <div className="service-grid-wrap">
            <table className="service-grid">
              <thead>
                <tr>
                  <th>Service</th><th>Owner</th><th>Ports</th><th>Access</th><th>Listen address</th><th><span className="sr-only">Actions</span></th>
                </tr>
              </thead>
              <tbody>
                {filtered.map(function (s) {
                  var index = services.indexOf(s);
                  var icon = iconDataUrl(s.icon);
                  var accessNames = (s['access-clients'] || []).join(', ');
                  return (
                    <tr key={index}>
                      <td data-label="Service">
                        <div className="service-identity">
                          {icon
                            ? <img className="service-icon" src={icon} alt="" />
                            : <span className="service-icon placeholder" aria-hidden="true"><Icon name="services" /></span>}
                          <div className="service-text">
                            <div className="service-name">
                              {s.name || <span className="muted">(unnamed)</span>}
                              {s.http && <span className="pill accent">HTTP</span>}
                            </div>
                            {s.description && <div className="muted service-description">{s.description}</div>}
                          </div>
                        </div>
                      </td>
                      <td data-label="Owner">
                        {s.owner || <span className="muted">-</span>}
                        {s.owner === serverName && <span className="muted"> (server)</span>}
                      </td>
                      <td data-label="Ports" className="keyid port-cell">{formatPorts(s)}</td>
                      <td data-label="Access">
                        <span className={'pill ' + (s['access-all'] ? 'ok' : 'accent')}
                          title={s['access-all'] ? 'Everyone can access this service' : ('Only: ' + (accessNames || 'none selected'))}>
                          {accessSummary(s)}
                        </span>
                      </td>
                      <td data-label="Listen address" className="keyid">
                        {s['listen-address'] || <span className="muted">default (127.0.0.1)</span>}
                      </td>
                      <td data-label="Actions" className="service-actions">
                        <div className="inline-actions">
                          <button type="button" className="small" aria-label={'Edit service ' + (s.name || '')}
                            onClick={function () { openEdit(s, index); }}>
                            <Icon name="edit" /> Edit
                          </button>
                          <button type="button" className="small danger" aria-label={'Delete service ' + (s.name || '')}
                            onClick={function () { deleteService(s, index); }}>
                            <Icon name="trash" /> Delete
                          </button>
                        </div>
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}

        <SaveBar onSave={props.onSave} disabled={!props.canSave} saving={props.saving} status={props.status} />
      </section>

      {modal && (
        <ServiceDialog
          mode={modal.mode}
          index={modal.index}
          service={modal.service}
          cfg={cfg}
          serverName={serverName}
          onClose={function () { setModal(null); }}
          onApply={applyService}
          onGoClients={function () {
            setModal(null);
            if (props.onGoClients) props.onGoClients();
          }}
        />
      )}
    </section>
  );
}
