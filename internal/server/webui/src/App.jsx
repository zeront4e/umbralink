import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { getJoinRequests, getServiceRequests, getStatus } from './api.js';
import { copyText, DialogProvider, ToastProvider, useDialogs, useToast } from './dialogs.jsx';
import { useConfigDraft } from './useConfigDraft.js';
import { Icon } from './ui.jsx';
import { OverviewPage } from './pages/OverviewPage.jsx';
import { JoinRequestsPage } from './pages/JoinRequestsPage.jsx';
import { ServerSettingsPage } from './pages/ServerSettingsPage.jsx';
import { TlsPage } from './pages/TlsPage.jsx';
import { ClientsPage } from './pages/ClientsPage.jsx';
import { ServicesPage } from './pages/ServicesPage.jsx';
import { LogsPage } from './pages/LogsPage.jsx';
import { HttpApiPage } from './pages/HttpApiPage.jsx';
import { AdvancedPage } from './pages/AdvancedPage.jsx';

var TABS = [
  { id: 'overview', label: 'Overview', icon: 'overview' },
  { id: 'joins', label: 'Join requests', icon: 'joins' },
  { id: 'settings', label: 'Server settings', icon: 'settings' },
  { id: 'tls', label: 'TLS', icon: 'shield' },
  { id: 'clients', label: 'Clients', icon: 'clients' },
  { id: 'services', label: 'Services', icon: 'services' },
  { id: 'logs', label: 'Logs', icon: 'logs' },
  { id: 'http-api', label: 'HTTP API', icon: 'api' },
  { id: 'advanced', label: 'Advanced (YAML)', icon: 'code' },
];

function currentMode() {
  return document.documentElement.getAttribute('data-mode') === 'light' ? 'light' : 'dark';
}

function Application() {
  var draft = useConfigDraft();
  var dialogs = useDialogs();
  var notify = useToast();
  var [tab, setTabState] = useState('overview');
  var tabRef = useRef(tab);
  tabRef.current = tab;
  var [mode, setMode] = useState(currentMode());
  var [status, setStatus] = useState(null);
  var [joinRequests, setJoinRequests] = useState([]);
  var [joinSeen, setJoinSeen] = useState(0);
  var [serviceRequests, setServiceRequests] = useState([]);
  var [serviceSeen, setServiceSeen] = useState(0);

  var refreshStatus = useCallback(function () {
    return getStatus().then(function (res) {
      if (!res.ok || !res.data) return;
      setStatus(res.data);
    }).catch(function () {});
  }, []);

  var refreshJoinRequests = useCallback(function () {
    return getJoinRequests().then(function (res) {
      if (!res.ok || !res.data) return;
      var reqs = res.data['join-requests'] || [];
      setJoinRequests(reqs);
      if (tabRef.current === 'joins') setJoinSeen(reqs.length);
      return reqs;
    }).catch(function () {});
  }, []);

  var refreshServiceRequests = useCallback(function () {
    return getServiceRequests().then(function (res) {
      if (!res.ok || !res.data) return;
      var reqs = res.data['service-requests'] || [];
      setServiceRequests(reqs);
      if (tabRef.current === 'services') setServiceSeen(reqs.length);
      return reqs;
    }).catch(function () {});
  }, []);

  useEffect(function () {
    refreshStatus();
    refreshJoinRequests();
    refreshServiceRequests();
    var s = setInterval(refreshStatus, 3000);
    var j = setInterval(refreshJoinRequests, 5000);
    var r = setInterval(refreshServiceRequests, 5000);
    return function () { clearInterval(s); clearInterval(j); clearInterval(r); };
  }, [refreshStatus, refreshJoinRequests, refreshServiceRequests]);

  useEffect(function () {
    if (tab === 'joins') setJoinSeen(joinRequests.length);
    if (tab === 'services') setServiceSeen(serviceRequests.length);
  }, [tab, joinRequests.length, serviceRequests.length]);

  function setTab(next) {
    setTabState(next);
    if (next === 'joins') setJoinSeen(joinRequests.length);
    if (next === 'services') setServiceSeen(serviceRequests.length);
  }

  function toggleMode() {
    var next = mode === 'light' ? 'dark' : 'light';
    setMode(next);
    if (next === 'light') document.documentElement.setAttribute('data-mode', 'light');
    else document.documentElement.removeAttribute('data-mode');
    try { localStorage.setItem('umbralink-mode', next); } catch (e) {}
  }

  async function handleSave() {
    var ok = await draft.save();
    if (ok) refreshStatus();
    return ok;
  }

  async function copyJoinEndpoint() {
    var endpoint = status && status.server && status.server['join-endpoint'];
    if (!endpoint) return;
    var ok = await copyText(endpoint);
    if (ok) {
      notify('Join endpoint copied to the clipboard.');
      return;
    }
    await dialogs.prompt({
      title: 'Copy join endpoint',
      message: 'Clipboard access is unavailable in this browser. Select the endpoint and copy it manually.',
      label: 'Join endpoint',
      value: endpoint,
      readOnly: true,
      copy: true,
      confirmLabel: 'Close',
      cancelLabel: null,
    });
  }

  async function retryLoad() {
    try {
      await draft.loadConfig();
    } catch (e) {
      notify('Could not reload configuration: ' + (e && e.message ? e.message : e), 'err');
    }
  }

  var server = (status && status.server) || {};
  var joinCount = joinRequests.length;
  var joinIsNew = joinCount > joinSeen;
  var joinLabel = joinIsNew ? 'New join request' : 'Join request';
  if (joinCount !== 1) joinLabel += 's';
  var serviceReqCount = serviceRequests.length;
  var serviceReqIsNew = serviceReqCount > serviceSeen;
  var serviceReqLabel = serviceReqIsNew ? 'New service request' : 'Service request';
  if (serviceReqCount !== 1) serviceReqLabel += 's';

  return (
    <>
      <header>
        <div className="brand">
          <img className="logo" src="/logo.png" alt="umbralink logo" />
          <div className="brand-text">
            <h1>umbralink <span className="tag">server</span></h1>
            <div className="server-info muted">
              {status ? (server.name + '  ·  local IP ' + server['local-ip'] + '  ·  ' + server.url) : 'loading…'}
            </div>
            {server['join-endpoint'] && (
              <div className="join-endpoint muted">
                Join endpoint: <code>{server['join-endpoint']}</code>{' '}
                <button type="button" className="small" onClick={copyJoinEndpoint}>
                  <Icon name="copy" /> copy
                </button>
              </div>
            )}
          </div>
        </div>
        <div className="header-actions">
          {joinCount > 0 && (
            <button type="button" className={'join-alert' + (joinIsNew ? ' new' : '')}
              title="View pending join requests" onClick={function () { setTab('joins'); }}>
              {joinLabel} <span className="cnt">{joinCount}</span>
            </button>
          )}
          {serviceReqCount > 0 && (
            <button type="button" className={'join-alert' + (serviceReqIsNew ? ' new' : '')}
              title="View pending service configuration requests" onClick={function () { setTab('services'); }}>
              {serviceReqLabel} <span className="cnt">{serviceReqCount}</span>
            </button>
          )}
          <button type="button" className="mode-toggle" title="Toggle dark / light mode" onClick={toggleMode}>
            <Icon name={mode === 'light' ? 'sun' : 'moon'} /> {mode === 'light' ? 'Light' : 'Dark'}
          </button>
        </div>
      </header>

      <nav className="tabs" aria-label="Server management">
        {TABS.map(function (t) {
          return (
            <button key={t.id} type="button" data-tab={t.id} className={tab === t.id ? 'active' : ''}
              aria-current={tab === t.id ? 'page' : undefined} onClick={function () { setTab(t.id); }}>
              <Icon name={t.icon} /> {t.label}
              {t.id === 'joins' && joinCount > 0 && <span className="badge">{joinCount}</span>}
              {t.id === 'services' && serviceReqCount > 0 && <span className="badge">{serviceReqCount}</span>}
            </button>
          );
        })}
      </nav>

      <main>
        {draft.restartFields && (
          <div className="banner" role="status">
            Saved. <strong>{draft.restartFields.join(', ')}</strong> only take(s) effect after a server restart.
          </div>
        )}

        {draft.loadError && !draft.cfg && (
          <section className="card">
            <div className="callout error" role="alert">
              <div>
                <div>Failed to load configuration: {draft.loadError}</div>
                <button type="button" className="small mt6" onClick={retryLoad}>Retry</button>
              </div>
            </div>
          </section>
        )}

        {!draft.loadError && !draft.cfg && (
          <section className="card"><p className="muted">Loading configuration…</p></section>
        )}

        {draft.cfg && (
          <>
            <OverviewPage active={tab === 'overview'} status={status} />
            <JoinRequestsPage active={tab === 'joins'} requests={joinRequests}
              refreshRequests={refreshJoinRequests} loadConfig={draft.loadConfig} />
            <ServerSettingsPage active={tab === 'settings'} cfg={draft.cfg}
              updateConfig={draft.updateConfig} onSave={handleSave} canSave={draft.canSave}
              saving={draft.saving} status={draft.status} refreshStatus={refreshStatus}
              applyRegeneratedJoinPath={draft.applyRegeneratedJoinPath} />
            <TlsPage active={tab === 'tls'} cfg={draft.cfg} loadVersion={draft.loadVersion}
              updateConfig={draft.updateConfig} onSave={handleSave} canSave={draft.canSave}
              saving={draft.saving} status={draft.status} />
            <ClientsPage active={tab === 'clients'} cfg={draft.cfg}
              updateConfig={draft.updateConfig} onSave={handleSave} canSave={draft.canSave}
              saving={draft.saving} status={draft.status} />
            <ServicesPage active={tab === 'services'} cfg={draft.cfg}
              updateConfig={draft.updateConfig} onSave={handleSave} canSave={draft.canSave}
              saving={draft.saving} status={draft.status}
              serviceRequests={serviceRequests} refreshServiceRequests={refreshServiceRequests}
              loadConfig={draft.loadConfig}
              onGoClients={function () { setTab('clients'); }} />
            <LogsPage active={tab === 'logs'} />
            <HttpApiPage active={tab === 'http-api'} />
            <AdvancedPage active={tab === 'advanced'} refreshStatus={refreshStatus}
              onConfigSaved={async function () {
                await draft.loadConfig();
                refreshStatus();
              }} />
          </>
        )}
      </main>

      <footer>
        <div className="footer-inner">
          <strong>Protect this page:</strong> run <code>umbralink server webui-secret</code> to generate a
          random password, or create a <code>server-webui-secret.txt</code> (regular file, mode
          0600) containing the hex SHA&#8209;256 of a high&#8209;entropy password next to the
          umbralink server binary (or in its working directory). The page then requires HTTP basic
          auth (any username). The web UI refuses to start without this file, and if it is deleted
          every request is refused (503) until it is restored.
        </div>
      </footer>
    </>
  );
}

export function App() {
  return (
    <ToastProvider>
      <DialogProvider>
        <Application />
      </DialogProvider>
    </ToastProvider>
  );
}
