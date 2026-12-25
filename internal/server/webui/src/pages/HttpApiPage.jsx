import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import {
  apiError, applyHttpApiSettings, createHttpApiToken, getHttpApi, getHttpApiLogs,
  revokeHttpApiToken,
} from '../api.js';
import { useDialogs, useToast } from '../dialogs.jsx';
import { formatClock, formatTimestamp, isLoopbackAddress } from '../utils.js';
import { Callout, Field, Icon, Modal } from '../ui.jsx';

function formFromData(data) {
  var s = (data && data.status && data.status.settings) || {};
  return {
    enabled: !!s.enabled,
    listenAddress: s.listenAddress || '127.0.0.1',
    port: String(s.port || 8008),
  };
}

function describeStatus(data) {
  var st = (data && data.status) || {};
  var s = st.settings || {};
  if (!s.enabled) return { text: 'Status: disabled.', cls: '' };
  var err = false;
  var msg;
  if (st.running) {
    msg = 'Status: listening on ' + st.url + '.';
    if (st.listenError) {
      msg += ' The desired address could not be bound (' + st.listenError + '), so the previous listener is still serving.';
      err = true;
    }
  } else {
    msg = st.listenError ? ('Status: enabled but not listening: ' + st.listenError + '.') : 'Status: enabled but not listening.';
    err = true;
  }
  if (st.accessLogError) {
    msg += '\nAccess log file error: ' + st.accessLogError;
    err = true;
  }
  return { text: msg, cls: err ? 'err' : '' };
}

function CreateTokenDialog(props) {
  var [label, setLabel] = useState('');
  var [error, setError] = useState('');
  var [busy, setBusy] = useState(false);

  async function submit(e) {
    e.preventDefault();
    setBusy(true);
    setError('');
    try {
      var res = await createHttpApiToken(label);
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      props.onCreated(res.data.token, res.data.state);
    } catch (err) {
      setError(err && err.message ? err.message : String(err));
      setBusy(false);
    }
  }

  return (
    <Modal title="Create access token" size="sm" onClose={props.onCancel} busy={busy}
      footer={
        <>
          <button type="button" onClick={props.onCancel} disabled={busy}>Cancel</button>
          <button type="submit" form="create-token-form" className="primary" disabled={busy}>
            {busy ? 'Creating…' : 'Create'}
          </button>
        </>
      }>
      <form id="create-token-form" onSubmit={submit}>
        <p className="dialog-message">Choose a label so you can recognize this token later. The token itself is shown only once after creation.</p>
        <Field label="Label" htmlFor="token-label">
          <input id="token-label" value={label} maxLength="64" placeholder="e.g. home automation" data-autofocus
            disabled={busy} onInput={function (e) { setLabel(e.target.value); }} />
        </Field>
        {error && <Callout kind="error">{error}</Callout>}
      </form>
    </Modal>
  );
}

function ApiLogsDialog(props) {
  var [entries, setEntries] = useState(null);
  var [error, setError] = useState('');
  var [busy, setBusy] = useState(false);
  var seq = useRef(0);

  var load = useCallback(function () {
    var my = ++seq.current;
    setBusy(true);
    setError('');
    return getHttpApiLogs(props.tokenId).then(function (res) {
      if (my !== seq.current) return;
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      setEntries((res.data && res.data.entries) || []);
    }).catch(function (e) {
      if (my !== seq.current) return;
      setEntries(null);
      setError(e && e.message ? e.message : String(e));
    }).finally(function () {
      if (my === seq.current) setBusy(false);
    });
  }, [props.tokenId]);

  useEffect(function () { load(); }, [load]);

  var showToken = !props.tokenId;
  return (
    <Modal title={(props.label || 'All requests') + ' · access log'} size="wide" onClose={props.onClose}
      footer={
        <>
          <button type="button" onClick={load} disabled={busy}><Icon name="refresh" /> Refresh</button>
          <button type="button" className="primary" onClick={props.onClose}>Close</button>
        </>
      }>
      <div className="api-log-wrap">
        <table className="api-log-table">
          <thead><tr>
            <th>Time</th><th>Status</th><th>Duration</th><th>Endpoint</th><th>Remote</th>
            {showToken && <th>Token</th>}
          </tr></thead>
          <tbody>
            {busy && entries === null && <tr><td colSpan={showToken ? 6 : 5} className="muted">loading…</td></tr>}
            {error && <tr><td colSpan={showToken ? 6 : 5} className="status err">{error}</td></tr>}
            {entries && entries.length === 0 && (
              <tr><td colSpan={showToken ? 6 : 5} className="muted">No API requests recorded for this view yet.</td></tr>
            )}
            {entries && entries.map(function (e, i) {
              return (
                <tr key={i}>
                  <td>{formatTimestamp(e.time)}</td>
                  <td>{String(e.status)}</td>
                  <td>{(e.durationMs || 0) + ' ms'}</td>
                  <td className="keyid">{e.endpoint}</td>
                  <td>{e.remote || '-'}</td>
                  {showToken && <td className="keyid">{e.tokenId || 'unauthenticated'}</td>}
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
    </Modal>
  );
}

export function HttpApiPage(props) {
  var active = !!props.active;
  var dialogs = useDialogs();
  var notify = useToast();
  var [data, setData] = useState(null);
  var [loadError, setLoadError] = useState('');
  var [loading, setLoading] = useState(false);
  var [form, setForm] = useState({ enabled: false, listenAddress: '127.0.0.1', port: '8008' });
  var [settingsMsg, setSettingsMsg] = useState({ text: '', cls: 'muted' });
  var [applyBusy, setApplyBusy] = useState(false);
  var [createOpen, setCreateOpen] = useState(false);
  var [logsFor, setLogsFor] = useState(null);
  var seq = useRef(0);

  var refresh = useCallback(function () {
    var my = ++seq.current;
    setLoading(true);
    return getHttpApi().then(function (res) {
      if (my !== seq.current) return;
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      setData(res.data || {});
      setForm(formFromData(res.data || {}));
      setLoadError('');
    }).catch(function (e) {
      if (my !== seq.current) return;
      setLoadError(e && e.message ? e.message : String(e));
    }).finally(function () {
      if (my === seq.current) setLoading(false);
    });
  }, []);

  useEffect(function () {
    if (active) refresh();
  }, [active, refresh]);

  function applySettings(next) {
    setApplyBusy(true);
    setSettingsMsg({ text: 'Applying…', cls: 'muted' });
    return applyHttpApiSettings(next).then(function (res) {
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      setData(res.data || {});
      setForm(formFromData(res.data || {}));
      setLoadError('');
      setSettingsMsg({ text: 'Applied at ' + formatClock() + '.', cls: 'ok' });
    }).catch(function (e) {
      setSettingsMsg({ text: 'Not applied: ' + (e && e.message ? e.message : e), cls: 'err' });
    }).finally(function () {
      setApplyBusy(false);
    });
  }

  async function apply(e) {
    e.preventDefault();
    var listenAddress = String(form.listenAddress || '').trim();
    var port = parseInt(form.port, 10);
    if (!listenAddress) {
      setSettingsMsg({ text: 'Enter a listen IP address.', cls: 'err' });
      return;
    }
    if (isNaN(port) || port < 1 || port > 65535) {
      setSettingsMsg({ text: 'Port must be between 1 and 65535.', cls: 'err' });
      return;
    }
    var next = { enabled: !!form.enabled, listenAddress: listenAddress, port: port };
    if (next.enabled && !isLoopbackAddress(listenAddress)) {
      var ok = await dialogs.confirm({
        title: 'Expose the HTTP API beyond loopback?',
        message: 'The API uses plain HTTP. Binding it to ' + listenAddress + ' sends access tokens and responses unencrypted over the network.\n\nContinue?',
        confirmLabel: 'Bind anyway',
        danger: true,
      });
      if (!ok) return;
    }
    await applySettings(next);
  }

  async function onTokenCreated(token, state) {
    setData(state || null);
    setCreateOpen(false);
    notify('Access token created.');
    await dialogs.prompt({
      title: 'Access token created',
      message: 'Copy this token now. It is stored only as a hash and cannot be shown again. If you lose it, revoke it and create a new one.',
      label: 'Access token',
      value: token.token,
      readOnly: true,
      copy: true,
      confirmLabel: 'Close',
      cancelLabel: null,
    });
  }

  async function revoke(token) {
    var ok = await dialogs.confirm({
      title: 'Revoke access token',
      message: 'Revoke "' + token.label + '" (ID ' + token.id + ')?\n\nRequests using this token will fail immediately. This cannot be undone. Create a new token instead.',
      confirmLabel: 'Revoke',
      danger: true,
    });
    if (!ok) return;
    try {
      var res = await revokeHttpApiToken(token.id);
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      setData(res.data || null);
      notify('Access token revoked.');
    } catch (e) {
      await dialogs.alert({ title: 'Revoke failed', message: e && e.message ? e.message : String(e) });
    }
  }

  var s = (data && data.status && data.status.settings) || {};
  var statusInfo = data ? describeStatus(data) : null;
  var running = !!(data && data.status && data.status.running);
  var warning = data && s.enabled && (running ? !data.status.loopbackOnly : !isLoopbackAddress(s.listenAddress));
  var docsUrl = running && data.status.url ? data.status.url + '/api/docs' : '/api/docs';
  var tokens = (data && data.tokens) || [];

  return (
    <section className={'tab' + (active ? ' active' : '')} id="tab-http-api">
      <section className="card">
        <h2>HTTP API</h2>
        <p className="muted">Expose typed actions to software on this host. Off by default. Every action requires a Bearer access token created below. Tokens are stored only as hashes and shown once.</p>
        {loadError && (
          <Callout kind="error">
            <div>HTTP API is unavailable: {loadError}</div>
            <button type="button" className="small mt6" onClick={refresh} disabled={loading}>Retry</button>
          </Callout>
        )}
        <form onSubmit={apply}>
          <div className="field">
            <label className="chk">
              <input type="checkbox" checked={form.enabled}
                onChange={function (e) { setForm(Object.assign({}, form, { enabled: e.target.checked })); }} />
              Enable HTTP API
            </label>
          </div>
          <div className="grid">
            <Field label="Listen interface (IP address)" htmlFor="api-address"
              hint="Default 127.0.0.1. A non-loopback bind uses plain HTTP and exposes tokens on the network.">
              <input id="api-address" value={form.listenAddress} placeholder="127.0.0.1"
                onInput={function (e) { setForm(Object.assign({}, form, { listenAddress: e.target.value })); }} />
            </Field>
            <Field label="Port (1-65535)" htmlFor="api-port">
              <input id="api-port" type="number" min="1" max="65535" value={form.port} placeholder="8008"
                onInput={function (e) { setForm(Object.assign({}, form, { port: e.target.value })); }} />
            </Field>
          </div>
          {warning && (
            <Callout kind="warning">This API is bound beyond loopback and uses plain HTTP. Access tokens and responses cross the network unencrypted.</Callout>
          )}
          <div className="savebar">
            <button type="submit" className="primary" disabled={applyBusy || !data}>
              {applyBusy ? 'Applying…' : 'Apply HTTP API settings'}
            </button>
            <div className={'status ' + (settingsMsg.cls || 'muted')} role={settingsMsg.cls === 'err' ? 'alert' : 'status'}>
              {settingsMsg.text}
            </div>
          </div>
        </form>
        {statusInfo && (
          <div className={'api-status ' + statusInfo.cls} role="status">{statusInfo.text}</div>
        )}
        {statusInfo && data && data.status && data.status.running && (
          <div className="muted mt10">
            Swagger UI: <a href={docsUrl} target="_blank" rel="noopener noreferrer">{docsUrl}</a>
          </div>
        )}
        {loading && !data && <p className="muted">Loading HTTP API settings…</p>}
      </section>

      <section className="card">
        <div className="row">
          <h2 className="h0">Access tokens</h2>
          <button type="button" className="primary" disabled={!data} onClick={function () { setCreateOpen(true); }}>
            <Icon name="plus" /> Create access token
          </button>
        </div>
        <p className="muted">Each token authorizes every action on this server&apos;s API. Labels are not secret. Revocation takes effect immediately.</p>
        <div className="table-scroll">
          <table>
            <thead><tr><th>Label</th><th>Token ID</th><th>Created</th><th>Last used</th><th></th></tr></thead>
            <tbody>
              {!data && <tr><td colSpan="5" className="muted">{loading ? 'loading…' : 'unavailable'}</td></tr>}
              {data && tokens.length === 0 && (
                <tr><td colSpan="5" className="muted">No access tokens yet. Without a token every action request is rejected (401).</td></tr>
              )}
              {data && tokens.map(function (tok) {
                return (
                  <tr key={tok.id}>
                    <td>{tok.label}</td>
                    <td className="keyid">{tok.id}</td>
                    <td>{formatTimestamp(tok.createdAt)}</td>
                    <td>{formatTimestamp(tok.lastUsed)}</td>
                    <td>
                      <div className="inline-actions">
                        <button type="button" className="small"
                          onClick={function () { setLogsFor({ tokenId: tok.id, label: tok.label }); }}>
                          Access log
                        </button>
                        <button type="button" className="small danger"
                          onClick={function () { revoke(tok); }}>Revoke</button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <div className="row mt10">
          <button type="button" disabled={!data} onClick={function () { setLogsFor({ tokenId: '', label: 'All requests' }); }}>
            View all API requests
          </button>
        </div>
      </section>

      {createOpen && (
        <CreateTokenDialog onCancel={function () { setCreateOpen(false); }} onCreated={onTokenCreated} />
      )}
      {logsFor && (
        <ApiLogsDialog tokenId={logsFor.tokenId} label={logsFor.label} onClose={function () { setLogsFor(null); }} />
      )}
    </section>
  );
}
