import { useState } from 'preact/hooks';
import { apiError, serviceRequestAction } from '../api.js';
import { useDialogs, useToast } from '../dialogs.jsx';
import { formatPorts, formatSeen, iconDataUrl } from '../utils.js';
import { Icon } from '../ui.jsx';

export function ServiceRequestsSection(props) {
  var dialogs = useDialogs();
  var notify = useToast();
  var requests = props.requests || [];
  var [busy, setBusy] = useState('');

  async function act(req, action) {
    if (action === 'accept') {
      var ok = await dialogs.confirm({
        title: 'Accept service configuration request',
        message: 'Accept service "' + req.service + '" offered by "' + req.owner + '"?\n\n' +
          'It is added to the configuration with owner-only access. You can widen access, ' +
          'add a sound or set a notification click URL afterwards in the service editor.',
        confirmLabel: 'Accept',
      });
      if (!ok) return;
    } else {
      var reject = await dialogs.confirm({
        title: 'Reject service configuration request',
        message: 'Reject service "' + req.service + '" offered by "' + req.owner + '"?\n\n' +
          'The request is removed. The client must announce its services again to re-request it.',
        confirmLabel: 'Reject',
        danger: true,
      });
      if (!reject) return;
    }

    setBusy(action + ':' + req.owner + '/' + req.service);

    try {
      var res = await serviceRequestAction(action, req.owner, req.service);

      if (!res.ok) {
        await dialogs.alert({
          title: 'Could not ' + action + ' service request',
          message: apiError(res.data, 'HTTP ' + res.status),
        });
        return;
      }

      if (action === 'accept') {
        try {
          await props.loadConfig();
        } catch (e) {
          notify('Service accepted, but the configuration could not be reloaded: ' + (e && e.message ? e.message : e), 'err');
        }
        notify('Service "' + req.service + '" accepted.');
      } else {
        notify('Service request rejected.');
      }

      await props.refreshRequests();
    } catch (e) {
      await dialogs.alert({
        title: 'Could not ' + action + ' service request',
        message: e && e.message ? e.message : String(e),
      });
    } finally {
      setBusy('');
    }
  }

  return (
    <section className="card">
      <h2>Service configuration requests{' '}
        <span className="muted">(announced by clients, not yet configured)</span>
      </h2>
      <div className="table-scroll">
        <table>
          <thead><tr>
            <th>Service</th><th>Owner</th><th>Ports</th><th>First seen</th><th>Attempts</th><th></th>
          </tr></thead>
          <tbody>
            {!requests.length && <tr><td colSpan="6" className="muted">none</td></tr>}
            {requests.map(function (q) {
              var icon = iconDataUrl(q.icon);
              var key = q.owner + '/' + q.service;
              var conflict = q.conflict || '';
              return (
                <tr key={key}>
                  <td data-label="Service">
                    <div className="service-identity">
                      {icon
                        ? <img className="service-icon" src={icon} alt="" />
                        : <span className="service-icon placeholder" aria-hidden="true"><Icon name="services" /></span>}
                      <div className="service-text">
                        <div className="service-name">
                          {q.service}
                          {q.http && <span className="pill accent">HTTP</span>}
                          {conflict && <span className="pill warn">conflict</span>}
                        </div>
                        {q.description && <div className="muted service-description">{q.description}</div>}
                      </div>
                    </div>
                  </td>
                  <td data-label="Owner">{q.owner}</td>
                  <td data-label="Ports" className="keyid port-cell">
                    {formatPorts(q)}
                    {conflict && <div className="field-error" role="alert">{conflict}</div>}
                  </td>
                  <td data-label="First seen">{formatSeen(q['first-seen'])}</td>
                  <td data-label="Attempts">{q.attempts}</td>
                  <td data-label="Actions">
                    <div className="inline-actions">
                      <button type="button" className="small" disabled={!!busy || !!conflict}
                        title={conflict || 'Accept this service configuration request'}
                        onClick={function () { act(q, 'accept'); }}>Accept</button>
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
  );
}
