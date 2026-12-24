import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { apiError, getRawConfig, saveRawConfig } from '../api.js';
import { formatClock } from '../utils.js';
import { Icon } from '../ui.jsx';

export function AdvancedPage(props) {
  var active = !!props.active;
  var [yaml, setYaml] = useState('');
  var [path, setPath] = useState('');
  var [revision, setRevision] = useState('');
  var [status, setStatus] = useState({ text: '', cls: 'muted' });
  var [busy, setBusy] = useState(false);
  var seq = useRef(0);

  var reload = useCallback(function () {
    var my = ++seq.current;
    setBusy(true);
    return getRawConfig().then(function (res) {
      if (my !== seq.current) return;
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      var d = res.data || {};
      setYaml(d.yaml || '');
      setPath(d.path || '');
      setRevision(d.revision || '');
      setStatus({ text: 'Loaded from file at ' + formatClock() + '.', cls: 'muted' });
    }).catch(function (e) {
      if (my !== seq.current) return;
      setStatus({ text: 'Reload failed: ' + (e && e.message ? e.message : e), cls: 'err' });
    }).finally(function () {
      if (my === seq.current) setBusy(false);
    });
  }, []);

  useEffect(function () {
    if (!active) return;
    reload();
  }, [active, reload]);

  async function save() {
    setBusy(true);
    setStatus({ text: 'Saving…', cls: 'muted' });
    try {
      var res = await saveRawConfig(yaml, revision);
      if (!res.ok) {
        setStatus({ text: 'Save failed: ' + apiError(res.data, 'unknown error'), cls: 'err' });
        return;
      }
      if (res.data && res.data.revision) setRevision(res.data.revision);
      setStatus({ text: 'Saved at ' + formatClock() + ' - configuration applied.', cls: 'ok' });
      props.refreshStatus();
      try {
        await props.onConfigSaved();
      } catch (e) {
        setStatus({ text: 'Saved, but the form could not be reloaded: ' + (e && e.message ? e.message : e), cls: 'err' });
      }
    } catch (e) {
      setStatus({ text: 'Save failed: ' + (e && e.message ? e.message : e), cls: 'err' });
    } finally {
      setBusy(false);
    }
  }

  return (
    <section className={'tab' + (active ? ' active' : '')} id="tab-advanced">
      <section className="card">
        <div className="row">
          <h2 className="h0">Configuration <span className="muted">{path}</span></h2>
          <div className="row">
            <button type="button" disabled={busy} onClick={reload}><Icon name="refresh" /> Reload from file</button>
            <button type="button" className="primary" disabled={busy} onClick={save}>Save</button>
          </div>
        </div>
        <textarea id="yaml" aria-label="Raw YAML configuration" spellCheck={false} placeholder="loading…"
          value={yaml} onInput={function (e) { setYaml(e.target.value); }} />
        <div className={'status ' + (status.cls || 'muted')} role={status.cls === 'err' ? 'alert' : 'status'}>{status.text}</div>
      </section>
    </section>
  );
}
