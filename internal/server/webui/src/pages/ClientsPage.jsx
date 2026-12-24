import { useDialogs, useToast } from '../dialogs.jsx';
import { nextFreeIP } from '../utils.js';
import { Icon, SaveBar } from '../ui.jsx';

export function ClientsPage(props) {
  var dialogs = useDialogs();
  var notify = useToast();
  var cfg = props.cfg;
  var clients = cfg.clients || [];

  function setClient(index, field, value) {
    props.updateConfig(function (next) {
      var c = next.clients[index];
      if (!c) return;
      if (field === 'name') {
        var oldName = String(c.name || '').trim();
        var newName = value;
        c.name = newName;
        if (oldName) {
          (next.services || []).forEach(function (s) {
            if (s.owner === oldName) s.owner = newName;
            if (Array.isArray(s['access-clients'])) {
              var mapped = [];
              s['access-clients'].forEach(function (n) {
                var replaced = n === oldName ? newName : n;
                if (mapped.indexOf(replaced) < 0) mapped.push(replaced);
              });
              s['access-clients'] = mapped;
            }
          });
        }
      } else {
        c[field] = value;
      }
    });
  }

  function addClient() {
    props.updateConfig(function (next) {
      if (!next.clients) next.clients = [];
      next.clients.push({
        name: '',
        description: '',
        'local-ip': nextFreeIP(next),
        'public-key': '',
        'created-at': new Date().toISOString(),
      });
    });
  }

  function autoIP(index) {
    props.updateConfig(function (next) {
      next.clients[index]['local-ip'] = nextFreeIP(next);
    });
  }

  async function removeClient(index) {
    var c = clients[index];
    var name = String(c.name || '').trim();
    var owned = name ? (cfg.services || []).filter(function (s) { return s.owner === name; }).length : 0;
    var accessRefs = name ? (cfg.services || []).filter(function (s) {
      return (s['access-clients'] || []).indexOf(name) >= 0;
    }).length : 0;
    var message = 'Remove client "' + (name || 'unnamed') + '" from the configuration?';
    if (owned || accessRefs) {
      message += '\n\n';
      if (owned) message += owned + ' service' + (owned === 1 ? '' : 's') + ' owned by this client will also be removed.\n';
      if (accessRefs) message += name + ' will be removed from the access list of ' + accessRefs + ' service' + (accessRefs === 1 ? '' : 's') + '.';
    }
    var ok = await dialogs.confirm({
      title: 'Remove client',
      message: message.trim(),
      confirmLabel: 'Remove client',
      danger: true,
    });
    if (!ok) return;
    props.updateConfig(function (next) {
      next.clients.splice(index, 1);
      if (name) {
        next.services = (next.services || []).filter(function (s) { return s.owner !== name; }).map(function (s) {
          if (Array.isArray(s['access-clients'])) {
            s['access-clients'] = s['access-clients'].filter(function (n) { return n !== name; });
          }
          return s;
        });
      }
    });
    notify('Client removed from the draft. Save to apply.');
  }

  return (
    <section className={'tab' + (props.active ? ' active' : '')} id="tab-clients">
      <section className="card">
        <div className="row">
          <h2 className="h0">Clients</h2>
          <button type="button" onClick={addClient}><Icon name="plus" /> Add client</button>
        </div>
        <div className="table-scroll">
          <table className="clients-table">
            <thead><tr>
              <th>Name</th><th>Description</th><th>Local IP</th><th>Public key</th><th>Created at</th><th></th>
            </tr></thead>
            <tbody>
              {!clients.length && <tr><td colSpan="6" className="muted">No clients configured.</td></tr>}
              {clients.map(function (c, i) {
                return (
                  <tr key={i}>
                    <td><input aria-label="Client name" value={c.name || ''} placeholder="name"
                      onInput={function (e) { setClient(i, 'name', e.target.value); }} /></td>
                    <td><input aria-label="Client description" value={c.description || ''}
                      onInput={function (e) { setClient(i, 'description', e.target.value); }} /></td>
                    <td>
                      <div className="iprow">
                        <input aria-label="Local IP" value={c['local-ip'] || ''} placeholder="127.0.42.2"
                          onInput={function (e) { setClient(i, 'local-ip', e.target.value); }} />
                        <button type="button" className="small" title="Auto-assign next free IP"
                          onClick={function () { autoIP(i); }}>auto</button>
                      </div>
                    </td>
                    <td><input aria-label="Public key" className="keyid" value={c['public-key'] || ''}
                      placeholder="umbralink-key-v1:…"
                      onInput={function (e) { setClient(i, 'public-key', e.target.value); }} /></td>
                    <td><input aria-label="Created at" value={c['created-at'] || ''} placeholder="now"
                      onInput={function (e) { setClient(i, 'created-at', e.target.value); }} /></td>
                    <td>
                      <button type="button" className="small danger" aria-label={'Remove client ' + (c.name || '')}
                        onClick={function () { removeClient(i); }}>
                        <Icon name="trash" /> Remove
                      </button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
        <SaveBar onSave={props.onSave} disabled={!props.canSave} saving={props.saving} status={props.status} />
      </section>
    </section>
  );
}
