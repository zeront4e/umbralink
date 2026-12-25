import { useRef, useState } from 'preact/hooks';
import {
  clone, iconDataUrl, serviceOwnerOptions, uniqueClientNames, validateService,
} from '../utils.js';
import { Callout, Field, Icon, Modal } from '../ui.jsx';

var formSeq = 0;
var MAX_ICON_SOURCE_BYTES = 1536 * 1024;
var MAX_ICON_BYTES = 1536 * 1024;
var MAX_ICON_DIM = 512;
var MAX_SOUND_BYTES = 2 * 1024 * 1024;

function readFileAsDataURL(file) {
  return new Promise(function (resolve, reject) {
    var reader = new FileReader();
    reader.onload = function () { resolve(String(reader.result || '')); };
    reader.onerror = function () { reject(new Error('Could not read the selected file.')); };
    reader.readAsDataURL(file);
  });
}

function loadImageFile(file) {
  return new Promise(function (resolve, reject) {
    var url = URL.createObjectURL(file);
    var img = new Image();
    img.onload = function () { resolve({ img: img, url: url }); };
    img.onerror = function () {
      URL.revokeObjectURL(url);
      reject(new Error('The selected file is not a readable image.'));
    };
    img.src = url;
  });
}

// scaleToPNGBase64 draws the image scaled down to fit within
// MAX_ICON_DIM × MAX_ICON_DIM (aspect ratio preserved) and returns PNG base64.
function scaleToPNGBase64(img) {
  var w = img.naturalWidth;
  var h = img.naturalHeight;
  if (!w || !h) throw new Error('The selected image has no dimensions.');
  if (w > 8192 || h > 8192 || w * h > 16 * 1024 * 1024) {
    throw new Error('The image dimensions are too large to scale safely.');
  }
  var scale = Math.min(1, MAX_ICON_DIM / w, MAX_ICON_DIM / h);
  var nw = Math.max(1, Math.round(w * scale));
  var nh = Math.max(1, Math.round(h * scale));
  var canvas = document.createElement('canvas');
  canvas.width = nw;
  canvas.height = nh;
  var ctx = canvas.getContext('2d');
  if (!ctx) throw new Error('Could not prepare the image canvas.');
  ctx.drawImage(img, 0, 0, nw, nh);
  var dataUrl = canvas.toDataURL('image/png');
  var comma = dataUrl.indexOf(',');
  return comma >= 0 ? dataUrl.slice(comma + 1) : dataUrl;
}

export function ServiceDialog(props) {
  var cfg = props.cfg;
  var isEdit = props.mode === 'edit';
  var [draft, setDraft] = useState(function () { return clone(props.service); });
  var [errors, setErrors] = useState({});
  var [iconBusy, setIconBusy] = useState(false);
  var [soundBusy, setSoundBusy] = useState(false);
  var busy = iconBusy || soundBusy;
  var formIdRef = useRef(null);
  if (!formIdRef.current) formIdRef.current = 'service-form-' + (++formSeq);
  var radioName = 'service-access-' + formSeq;
  var serverName = props.serverName;
  var clientNames = uniqueClientNames(cfg);
  var unnamedClients = (cfg.clients || []).filter(function (c) { return !String(c.name || '').trim(); }).length;
  var ownerOptions = serviceOwnerOptions(cfg, serverName);
  if (draft.owner && ownerOptions.indexOf(draft.owner) < 0) ownerOptions = [draft.owner].concat(ownerOptions);

  function patch(fn) {
    setDraft(function (prev) {
      var next = clone(prev);
      fn(next);
      return next;
    });
    setErrors(function (prev) {
      var next = Object.assign({}, prev);
      ['name', 'owner', 'description', 'ports', 'access', 'icon', 'sound', 'notification-url'].forEach(function (k) { delete next[k]; });
      return next;
    });
  }

  function setPort(index, field, value) {
    patch(function (d) {
      if (field === 'port') {
        var n = parseInt(value, 10);
        d.ports[index].port = isNaN(n) ? 0 : n;
      } else {
        d.ports[index].protocol = value;
      }
    });
  }

  function addPort() {
    patch(function (d) { d.ports.push({ port: 0, protocol: 'tcp' }); });
  }

  function removePort(index) {
    patch(function (d) { d.ports.splice(index, 1); });
  }

  function setAccessAll(all) {
    patch(function (d) { d['access-all'] = all; });
  }

  function toggleClient(name, checked) {
    patch(function (d) {
      var list = d['access-clients'] || [];
      if (checked && list.indexOf(name) < 0) list.push(name);
      if (!checked) list = list.filter(function (n) { return n !== name; });
      d['access-clients'] = list;
    });
  }

  async function onIconFile(e) {
    var file = e.target.files && e.target.files[0];
    e.target.value = '';
    if (!file) return;
    if (file.type && file.type.indexOf('image/') !== 0) {
      setErrors(function (prev) { return Object.assign({}, prev, { icon: 'Choose an image (PNG, JPEG, GIF or WebP).' }); });
      return;
    }
    if (file.size > MAX_ICON_SOURCE_BYTES) {
      setErrors(function (prev) { return Object.assign({}, prev, { icon: 'The icon file must be 1.5 MiB or smaller.' }); });
      return;
    }
    setIconBusy(true);
    try {
      var loaded = await loadImageFile(file);
      var b64 = '';
      try {
        b64 = scaleToPNGBase64(loaded.img);
      } finally {
        URL.revokeObjectURL(loaded.url);
      }
      if (b64.length > MAX_ICON_BYTES) {
        throw new Error('The scaled icon payload must be 1.5 MiB or smaller (base64-encoded PNG).');
      }
      patch(function (d) { d.icon = b64; });
    } catch (err) {
      setErrors(function (prev) { return Object.assign({}, prev, { icon: err && err.message ? err.message : String(err) }); });
    } finally {
      setIconBusy(false);
    }
  }

  async function onSoundFile(e) {
    var file = e.target.files && e.target.files[0];
    e.target.value = '';
    if (!file) return;
    var lower = String(file.name || '').toLowerCase();
    if (!/\.(wav|ogg|mp3)$/.test(lower)) {
      setErrors(function (prev) { return Object.assign({}, prev, { sound: 'Choose a WAV, OGG or MP3 audio file.' }); });
      return;
    }
    if (file.size > MAX_SOUND_BYTES) {
      setErrors(function (prev) { return Object.assign({}, prev, { sound: 'The sound file must be 2 MiB or smaller.' }); });
      return;
    }
    setSoundBusy(true);
    try {
      var dataUrl = await readFileAsDataURL(file);
      var comma = dataUrl.indexOf(',');
      var b64 = comma >= 0 ? dataUrl.slice(comma + 1) : dataUrl;
      if (b64.length > MAX_SOUND_BYTES) {
        throw new Error('The sound payload is too large (the base64-encoded audio must fit the 2 MiB limit).');
      }
      patch(function (d) { d.sound = b64; });
    } catch (err) {
      setErrors(function (prev) { return Object.assign({}, prev, { sound: err && err.message ? err.message : String(err) }); });
    } finally {
      setSoundBusy(false);
    }
  }

  function submit(e) {
    e.preventDefault();
    var otherServices = (cfg.services || []).filter(function (_, i) { return i !== props.index; })
      .map(function (s) { return { name: s.name, owner: s.owner }; });
    var errs = validateService(draft, cfg, { clientNames: clientNames, otherServices: otherServices });
    setErrors(errs);
    if (Object.keys(errs).length) return;
    var cleaned = clone(draft);
    cleaned.name = String(cleaned.name).trim();
    cleaned.owner = String(cleaned.owner).trim();
    cleaned['listen-address'] = String(cleaned['listen-address'] || '').trim();
    cleaned['notification-url'] = String(cleaned['notification-url'] || '').trim();
    cleaned.description = String(cleaned.description || '');
    cleaned.ports = cleaned.ports.map(function (p) {
      return { port: Number(p.port), protocol: String(p.protocol || 'tcp').toLowerCase() };
    });
    if (cleaned['access-all']) {
      // Retain the previous selection so switching back to "Only selected
      // clients" restores it, matching the behaviour of the old editor.
    } else {
      var seen = {};
      cleaned['access-clients'] = (cleaned['access-clients'] || []).filter(function (n) {
        if (seen[n]) return false;
        seen[n] = true;
        return true;
      });
    }
    props.onApply(cleaned);
  }

  var selected = draft['access-clients'] || [];
  var unknownSelected = selected.filter(function (n) { return clientNames.indexOf(n) < 0; });
  var preview = iconDataUrl(draft.icon);
  var owners = ownerOptions;
  var footer = (
    <>
      <button type="button" onClick={props.onClose}>Cancel</button>
      <button type="submit" form={formIdRef.current} className="primary" disabled={busy}>
        {isEdit ? 'Apply changes' : 'Add service'}
      </button>
    </>
  );

  return (
    <Modal title={isEdit ? 'Edit service' : 'Add service'} size="wide" onClose={props.onClose} busy={busy} footer={footer}>
      <form id={formIdRef.current} onSubmit={submit} noValidate>
        <div className="form-grid">
          <Field label="Service name" htmlFor="svc-name" error={errors.name} hint="Lowercase letters, digits and hyphens.">
            <input id="svc-name" value={draft.name || ''} placeholder="e.g. web" data-autofocus
              className={errors.name ? 'input-error' : ''}
              onInput={function (e) { patch(function (d) { d.name = e.target.value; }); }} />
          </Field>
          <Field label="Owner" htmlFor="svc-owner" error={errors.owner} hint="The server itself or a configured client.">
            <select id="svc-owner" value={draft.owner || ''}
              onInput={function (e) { patch(function (d) { d.owner = e.target.value; }); }}>
              {owners.map(function (o) {
                return <option key={o} value={o}>{o}{o === serverName ? ' (server)' : ''}</option>;
              })}
            </select>
          </Field>
        </div>

        <Field label="Description" htmlFor="svc-description" error={errors.description}>
          <input id="svc-description" value={draft.description || ''}
            onInput={function (e) { patch(function (d) { d.description = e.target.value; }); }} />
        </Field>

        <Field label="Listen address" htmlFor="svc-listen" hint="Where the owner is reached locally. Leave empty for 127.0.0.1.">
          <input id="svc-listen" value={draft['listen-address'] || ''} placeholder="127.0.0.1"
            onInput={function (e) { patch(function (d) { d['listen-address'] = e.target.value; }); }} />
        </Field>

        <fieldset className={'plain-fieldset' + (errors.ports ? ' has-error' : '')}>
          <legend>Ports</legend>
          <div className="ports-editor">
            {(draft.ports || []).map(function (p, i) {
              return (
                <div className="portrow" key={i}>
                  <input type="number" min="1" max="65535" aria-label={'Port ' + (i + 1)}
                    value={p.port ? String(p.port) : ''} placeholder="port"
                    onInput={function (e) { setPort(i, 'port', e.target.value); }} />
                  <select aria-label={'Protocol for port ' + (i + 1)} value={p.protocol === 'udp' ? 'udp' : 'tcp'}
                    onInput={function (e) { setPort(i, 'protocol', e.target.value); }}>
                    <option value="tcp">tcp</option>
                    <option value="udp">udp</option>
                  </select>
                  <button type="button" className="small icon-button" aria-label={'Remove port ' + (i + 1)}
                    onClick={function () { removePort(i); }}>
                    <Icon name="trash" />
                  </button>
                </div>
              );
            })}
          </div>
          <button type="button" className="small" onClick={addPort}><Icon name="plus" /> Add port</button>
          {errors.ports && <div className="field-error" role="alert">{errors.ports}</div>}
        </fieldset>

        <div className="field">
          <label className="chk">
            <input type="checkbox" checked={!!draft.http}
              onChange={function (e) { patch(function (d) { d.http = e.target.checked; }); }} />
            HTTP (web) service
          </label>
          <div className="hint">Links the service in the status table and adds a browser button in the client, opening it at &quot;http://&lt;ip&gt;:&lt;port&gt;&quot;.</div>
        </div>

        <fieldset className={'plain-fieldset' + (errors.access ? ' has-error' : '')}>
          <legend>Access</legend>
          <div className="accessmode">
            <label className="chk">
              <input type="radio" name={radioName} value="all" checked={!!draft['access-all']}
                onChange={function () { setAccessAll(true); }} /> Everyone
            </label>
            <label className="chk">
              <input type="radio" name={radioName} value="list" checked={!draft['access-all']}
                onChange={function () { setAccessAll(false); }} /> Only selected clients
            </label>
          </div>

          {!draft['access-all'] && (
            <div className="access-clients-panel">
              {clientNames.length === 0 ? (
                <Callout kind="warning">
                  <div>No named clients are configured yet. Add a client first, then select it here.</div>
                  {unnamedClients > 0 && (
                    <div className="mt6">There {unnamedClients === 1 ? 'is' : 'are'} {unnamedClients} unnamed client{unnamedClients === 1 ? '' : 's'} in the configuration.</div>
                  )}
                  {props.onGoClients && (
                    <button type="button" className="small mt6" onClick={props.onGoClients}>Go to Clients</button>
                  )}
                  {unknownSelected.length > 0 && (
                    <div className="access-clients mt6">
                      {unknownSelected.map(function (name) {
                        return (
                          <label className="chk access-client unknown" key={'unknown-' + name}>
                            <input type="checkbox" checked
                              onChange={function (e) { toggleClient(name, e.target.checked); }} />
                            <span>{name || '(empty name)'} <span className="pill warn">unknown client</span></span>
                          </label>
                        );
                      })}
                    </div>
                  )}
                </Callout>
              ) : (
                <>
                  <div className="access-clients" role="group" aria-label="Clients allowed to access this service">
                    {clientNames.map(function (name) {
                      var checked = selected.indexOf(name) >= 0;
                      return (
                        <label className="chk access-client" key={name}>
                          <input type="checkbox" checked={checked}
                            onChange={function (e) { toggleClient(name, e.target.checked); }} />
                          <span>{name}</span>
                        </label>
                      );
                    })}
                    {unknownSelected.map(function (name) {
                      return (
                        <label className="chk access-client unknown" key={'unknown-' + name}>
                          <input type="checkbox" checked
                            onChange={function (e) { toggleClient(name, e.target.checked); }} />
                          <span>{name || '(empty name)'} <span className="pill warn">unknown client</span></span>
                        </label>
                      );
                    })}
                  </div>
                  {unnamedClients > 0 && (
                    <div className="hint">{unnamedClients} unnamed client{unnamedClients === 1 ? '' : 's'} cannot be selected until renamed.</div>
                  )}
                </>
              )}
              {errors.access && <div className="field-error" role="alert">{errors.access}</div>}
            </div>
          )}
          {draft['access-all'] && (
            <div className="hint">Every connected client (and the server itself) can reach this service.</div>
          )}
        </fieldset>

        <fieldset className={'plain-fieldset' + (errors.sound ? ' has-error' : '')}>
          <legend>Notification sound (WAV, OGG or MP3)</legend>
          <div className="iconrow">
            <span className="hint">{draft.sound ? 'Custom notification sound configured.' : 'No custom sound configured.'}</span>
            <input type="file" accept=".wav,.ogg,.mp3,audio/wav,audio/ogg,audio/mpeg" onChange={onSoundFile} disabled={busy}
              aria-label="Upload service notification sound" />
            <button type="button" className="small" disabled={!draft.sound || busy}
              onClick={function () { patch(function (d) { d.sound = ''; }); }}>Clear</button>
          </div>
          <div className="hint">Optional. At most 15 seconds and 2 MiB. Used by service notifications unless a receiving client chooses its own sound.</div>
          {soundBusy && <div className="hint">Reading audio…</div>}
          {errors.sound && <div className="field-error" role="alert">{errors.sound}</div>}
        </fieldset>

        <Field label="Notification click URL" htmlFor="svc-notification-url" error={errors['notification-url']} hint="Optional. Opened when a service notification is clicked, e.g. https://example.com/page or myapp://xyz. http, https and custom app schemes are allowed. Javascript/data/file/intent are blocked.">
          <input id="svc-notification-url" value={draft['notification-url'] || ''} placeholder="https://example.com/ or myapp://xyz"
            className={errors['notification-url'] ? 'input-error' : ''}
            onInput={function (e) { patch(function (d) { d['notification-url'] = e.target.value; }); }} />
        </Field>

        <fieldset className={'plain-fieldset' + (errors.icon ? ' has-error' : '')}>
          <legend>Icon (PNG)</legend>
          <div className="iconrow">
            {preview
              ? <img className="icon-preview" src={preview} alt="Current service icon" />
              : <span className="icon-placeholder" aria-hidden="true"><Icon name="services" /></span>}
            <input type="file" accept="image/png,image/jpeg,image/gif,image/webp" onChange={onIconFile} disabled={iconBusy}
              aria-label="Upload service icon" />
            <button type="button" className="small" disabled={!draft.icon || iconBusy}
              onClick={function () { patch(function (d) { d.icon = ''; }); }}>Clear</button>
          </div>
          <div className="hint">PNG, JPEG, GIF or WebP up to 1.5 MiB. Automatically scaled to 512×512.</div>
          {iconBusy && <div className="hint">Scaling image…</div>}
          {errors.icon && <div className="field-error" role="alert">{errors.icon}</div>}
        </fieldset>
      </form>
    </Modal>
  );
}
