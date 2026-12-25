import { apiError, regenerateJoinToken } from '../api.js';
import { useDialogs, useToast } from '../dialogs.jsx';
import { Field, Icon, SaveBar } from '../ui.jsx';

function ServerTextField(props) {
  return (
    <Field label={props.label} htmlFor={'s-' + props.name} hint={props.hint}>
      <input id={'s-' + props.name} value={(props.server && props.server[props.name]) || ''}
        placeholder={props.placeholder || ''}
        className={props.mono ? 'keyid' : ''}
        onInput={function (e) { props.onChange(props.name, e.target.value); }} />
    </Field>
  );
}

export function ServerSettingsPage(props) {
  var dialogs = useDialogs();
  var notify = useToast();
  var cfg = props.cfg;
  var server = (cfg && cfg.server) || {};

  function setField(name, value) {
    props.updateConfig(function (next) {
      if (!next.server) next.server = {};
      next.server[name] = value;
    });
  }

  async function regenerate() {
    var ok = await dialogs.confirm({
      title: 'Regenerate join token?',
      message: 'Existing join links will stop working immediately.\n\nThe configuration file is rewritten with the new join path.',
      confirmLabel: 'Regenerate token',
      danger: true,
    });
    if (!ok) return;
    try {
      var res = await regenerateJoinToken();
      if (!res.ok) {
        await dialogs.alert({ title: 'Could not regenerate token', message: apiError(res.data, 'HTTP ' + res.status) });
        return;
      }
      var joinPath = res.data['join-path'] || '';
      props.applyRegeneratedJoinPath(joinPath, res.data.revision || '');
      props.refreshStatus();
      notify('Join token regenerated.');
      await dialogs.prompt({
        title: 'New join endpoint',
        message: 'Share this endpoint with the client. The previous endpoint no longer accepts join requests.',
        label: 'Join endpoint',
        value: res.data['join-endpoint'] || '',
        readOnly: true,
        copy: true,
        confirmLabel: 'Close',
        cancelLabel: null,
      });
    } catch (e) {
      await dialogs.alert({ title: 'Could not regenerate token', message: e && e.message ? e.message : String(e) });
    }
  }

  return (
    <section className={'tab' + (props.active ? ' active' : '')} id="tab-settings">
      <section className="card">
        <h2>Server settings</h2>
        <div className="grid">
          <ServerTextField label="Name" name="name" server={server} placeholder="server" onChange={setField} />
          <ServerTextField label="Listen address" name="listen" server={server} placeholder="0.0.0.0:8443"
            hint="Requires a server restart." onChange={setField} />
          <ServerTextField label="Subnet" name="subnet" server={server} placeholder="127.0.42.0/24"
            hint="CIDR inside 127.0.0.0/8, at most /30" onChange={setField} />
          <ServerTextField label="Local IP" name="local-ip" server={server} placeholder="127.0.42.1" onChange={setField} />
          <ServerTextField label="Key expiry" name="key-expiry" server={server} placeholder="90d"
            hint="e.g. 90d, 24h, 30m" onChange={setField} />
          <ServerTextField label="Auth timeout" name="auth-timeout" server={server} placeholder="10s" onChange={setField} />
          <ServerTextField label="Service probe interval" name="service-probe-interval" server={server}
            placeholder="5s" onChange={setField} />
          <ServerTextField label="Join request expiry" name="join-request-expiry" server={server}
            placeholder="30d" onChange={setField} />
        </div>
        <Field label="Join path token" htmlFor="s-join-path"
          hint="16–24 chars of a-hjkmnp-tv-z2-9. Empty disables join requests (registered clients still connect on the default path).">
          <div className="iprow">
            <input id="s-join-path" className="keyid" value={server['join-path'] || ''}
              placeholder="(empty = joins disabled)"
              onInput={function (e) { setField('join-path', e.target.value); }} />
            <button type="button" className="small" onClick={regenerate}>
              <Icon name="refresh" /> Generate
            </button>
          </div>
        </Field>
        <SaveBar onSave={props.onSave} disabled={!props.canSave} saving={props.saving} status={props.status} />
      </section>
    </section>
  );
}
