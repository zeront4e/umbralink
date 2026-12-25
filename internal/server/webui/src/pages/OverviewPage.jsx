import { browserPort } from '../utils.js';

function ServicesCell(props) {
  var peer = props.peer;
  var services = peer.services || [];
  if (!services.length) return <span className="muted">-</span>;
  return (
    <span className="service-links">
      {services.map(function (s, i) {
        var ports = (s.ports || []).map(function (p) { return p.port + '/' + p.protocol; }).join(', ');
        var label = s.name + (ports ? ' (' + ports + ')' : '');
        var url = s.http && peer.ip ? 'http://' + peer.ip + ':' + browserPort(s) + '/' : '';
        return (
          <span key={s.name + '-' + i}>
            {i > 0 && ', '}
            {url
              ? <a href={url} target="_blank" rel="noopener noreferrer">{label}</a>
              : label}
          </span>
        );
      })}
    </span>
  );
}

export function OverviewPage(props) {
  var status = props.status;
  var peers = (status && status.peers) || [];
  return (
    <section className={'tab' + (props.active ? ' active' : '')} id="tab-overview">
      <section className="card">
        <div className="row">
          <h2 className="h0">Peers <span className="muted">(auto-refreshes)</span></h2>
        </div>
        {!status && <p className="muted">Loading peers…</p>}
        {status && (
          <div className="table-scroll">
            <table>
              <thead><tr><th>Peer</th><th>Local IP</th><th>Services</th></tr></thead>
              <tbody>
                {!peers.length && <tr><td colSpan="3" className="muted">No peers connected.</td></tr>}
                {peers.map(function (p, i) {
                  return (
                    <tr key={(p.id || 'peer') + '-' + i}>
                      <td>
                        <span className={'dot ' + (p.online ? 'on' : 'off')} />
                        {p.id}
                        {p.server && <span className="muted"> (server)</span>}
                      </td>
                      <td>{p.ip}</td>
                      <td>{p.online ? <ServicesCell peer={p} /> : <span className="muted">-</span>}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </section>
  );
}
