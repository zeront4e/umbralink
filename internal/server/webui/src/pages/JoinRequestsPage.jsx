import { useState } from 'preact/hooks';
import { apiError, joinRequestAction } from '../api.js';
import { formatSeen } from '../utils.js';
import { useDialogs } from '../dialogs.jsx';
import { useToast } from '../dialogs.jsx';

export function JoinRequestsPage(props) {
  var dialogs = useDialogs();
  var notify = useToast();
  var requests = props.requests || [];
  var [busy, setBusy] = useState('');

  async function act(req, action) {
    var ip = '';
    if (action === 'approve') {
      var answer = await dialogs.prompt({
        title: 'Approve join request',
        message: 'Approve "' + req.name + '"' + (req['key-id'] ? ' (key ' + req['key-id'] + ')' : '') + '?\n\n' +
          'Optionally assign a local IP address. Leave it empty to assign the next free address automatically.',
        label: 'Local IP address',
        initialValue: '',
        placeholder: 'auto-assign',
        confirmLabel: 'Approve',
        hint: 'The claimed client name and public key are kept as signed.',
      });
      if (answer === null) return;
      ip = String(answer).trim();
    } else {
      var ok = await dialogs.confirm({
        title: 'Reject join request',
        message: 'Reject the join request from "' + req.name + '"?\n\nThe request is discarded and the client must try again.',
        confirmLabel: 'Reject',
        danger: true,
      });
      if (!ok) return;
    }
    setBusy(action + ':' + req.fingerprint);
    try {
      var res = await joinRequestAction(action, req.fingerprint, ip);
      if (!res.ok) {
        await dialogs.alert({ title: 'Could not ' + action + ' request', message: apiError(res.data, 'HTTP ' + res.status) });
        return;
      }
      if (action === 'approve') {
        try {
          await props.loadConfig();
        } catch (e) {
          notify('Client approved, but the configuration could not be reloaded: ' + (e.message || e), 'err');
        }
        notify('Client "' + req.name + '" approved.');
      } else {
        notify('Join request rejected.');
      }
      await props.refreshRequests();
    } catch (e) {
      await dialogs.alert({ title: 'Could not ' + action + ' request', message: e && e.message ? e.message : String(e) });
    } finally {
      setBusy('');
    }
  }

  return (
    <section className={'tab' + (props.active ? ' active' : '')} id="tab-joins">
      <section className="card">
        <h2>Join requests <span className="muted">(unregistered clients awaiting approval)</span></h2>
        <div className="table-scroll">
          <table>
            <thead><tr>
              <th>Key ID</th><th>Name</th><th>Public key</th><th>Created</th>
              <th>First seen</th><th>Attempts</th><th>Source</th><th></th>
            </tr></thead>
            <tbody>
              {!requests.length && <tr><td colSpan="8" className="muted">none</td></tr>}
              {requests.map(function (q) {
                return (
                  <tr key={q.fingerprint}>
                    <td className="keyid">{q['key-id']}</td>
                    <td>{q.name}</td>
                    <td className="keyid break-all">{q['public-key']}</td>
                    <td>{formatSeen(q['created-at'])}</td>
                    <td>{formatSeen(q['first-seen'])}</td>
                    <td>{q.attempts}</td>
                    <td>{q.source || '-'}</td>
                    <td>
                      <div className="inline-actions">
                        <button type="button" className="small" disabled={!!busy}
                          onClick={function () { act(q, 'approve'); }}>Approve</button>
                        <button type="button" className="small danger" disabled={!!busy}
                          onClick={function () { act(q, 'reject'); }}>Reject</button>
                      </div>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      </section>
    </section>
  );
}
