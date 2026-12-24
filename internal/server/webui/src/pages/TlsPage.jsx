import { useEffect, useState } from 'preact/hooks';
import { splitList } from '../utils.js';
import { Field, SaveBar } from '../ui.jsx';

function tlsModeFrom(t) {
  t = t || {};
  if (t['acme-domain']) return 'acme';
  if (t.cert || t.key) return 'cert';
  return 'selfsigned';
}

export function TlsPage(props) {
  var cfg = props.cfg;
  var tls = (cfg && cfg.server && cfg.server.tls) || {};
  var [mode, setMode] = useState(tlsModeFrom(tls));
  var [dnsText, setDnsText] = useState((tls['dns-names'] || []).join(', '));
  var [ipText, setIpText] = useState((tls['ip-addresses'] || []).join(', '));

  useEffect(function () {
    if (!props.cfg || !props.cfg.server) return;
    var t = props.cfg.server.tls || {};
    setMode(tlsModeFrom(t));
    setDnsText((t['dns-names'] || []).join(', '));
    setIpText((t['ip-addresses'] || []).join(', '));
  }, [props.loadVersion]);

  function setTls(mutator) {
    props.updateConfig(function (next) {
      if (!next.server) next.server = {};
      if (!next.server.tls) next.server.tls = {};
      mutator(next.server.tls);
    });
  }

  function setField(name, value) {
    setTls(function (t) { t[name] = value; });
  }

  function changeMode(nextMode) {
    setMode(nextMode);
    setTls(function (t) {
      if (nextMode === 'acme') {
        t['self-signed'] = false;
        t.cert = '';
        t.key = '';
      } else if (nextMode === 'cert') {
        t['self-signed'] = false;
        t['acme-domain'] = '';
        t['acme-email'] = '';
        t['acme-http-port'] = 0;
      } else {
        // Self-signed: leave the flag untouched to avoid a spurious diff;
        // buildTLS generates a self-signed certificate when cert/key are empty.
        t.cert = '';
        t.key = '';
        t['acme-domain'] = '';
        t['acme-email'] = '';
        t['acme-http-port'] = 0;
      }
    });
  }

  function onPort(e) {
    var n = parseInt(e.target.value, 10);
    setField('acme-http-port', isNaN(n) ? 0 : n);
  }

  return (
    <section className={'tab' + (props.active ? ' active' : '')} id="tab-tls">
      <section className="card">
        <h2>TLS certificate <span className="req">requires restart</span></h2>
        <fieldset className="plain-fieldset">
          <legend>Mode</legend>
          <div className="accessmode">
            <label className="chk">
              <input type="radio" name="tls-mode" value="selfsigned" checked={mode === 'selfsigned'}
                onChange={function () { changeMode('selfsigned'); }} /> Self-signed
            </label>
            <label className="chk">
              <input type="radio" name="tls-mode" value="cert" checked={mode === 'cert'}
                onChange={function () { changeMode('cert'); }} /> Certificate + key
            </label>
            <label className="chk">
              <input type="radio" name="tls-mode" value="acme" checked={mode === 'acme'}
                onChange={function () { changeMode('acme'); }} /> Let&apos;s Encrypt (ACME)
            </label>
          </div>
        </fieldset>

        {mode === 'selfsigned' && (
          <div className="grid">
            <Field label="Validity" htmlFor="t-validity" hint="Lifetime of the generated certificate.">
              <input id="t-validity" value={tls.validity || ''} placeholder="24h"
                onInput={function (e) { setField('validity', e.target.value); }} />
            </Field>
            <Field label="DNS names (comma separated)" htmlFor="t-dns-names">
              <input id="t-dns-names" value={dnsText} placeholder="vpn.example.com"
                onInput={function (e) {
                  setDnsText(e.target.value);
                  setField('dns-names', splitList(e.target.value));
                }} />
            </Field>
            <Field label="IP addresses (comma separated)" htmlFor="t-ip-addresses">
              <input id="t-ip-addresses" value={ipText} placeholder="192.168.1.10"
                onInput={function (e) {
                  setIpText(e.target.value);
                  setField('ip-addresses', splitList(e.target.value));
                }} />
            </Field>
          </div>
        )}

        {mode === 'cert' && (
          <div className="grid">
            <Field label="Certificate path" htmlFor="t-cert">
              <input id="t-cert" value={tls.cert || ''} placeholder="/etc/umbralink/server.crt"
                onInput={function (e) { setField('cert', e.target.value); }} />
            </Field>
            <Field label="Key path" htmlFor="t-key">
              <input id="t-key" value={tls.key || ''} placeholder="/etc/umbralink/server.key"
                onInput={function (e) { setField('key', e.target.value); }} />
            </Field>
          </div>
        )}

        {mode === 'acme' && (
          <>
            <div className="grid">
              <Field label="ACME domain" htmlFor="t-acme-domain">
                <input id="t-acme-domain" value={tls['acme-domain'] || ''} placeholder="vpn.example.com"
                  onInput={function (e) { setField('acme-domain', e.target.value); }} />
              </Field>
              <Field label="ACME email" htmlFor="t-acme-email">
                <input id="t-acme-email" value={tls['acme-email'] || ''} placeholder="admin@example.com"
                  onInput={function (e) { setField('acme-email', e.target.value); }} />
              </Field>
              <Field label="ACME HTTP-01 port" htmlFor="t-acme-http-port">
                <input id="t-acme-http-port" type="number" min="0" max="65535"
                  value={tls['acme-http-port'] ? String(tls['acme-http-port']) : ''} placeholder="80"
                  onInput={onPort} />
              </Field>
            </div>
            <div className="hint">Issued at startup; the server refuses to start if issuance fails. Mutually exclusive with self-signed / cert+key.</div>
          </>
        )}

        <SaveBar onSave={props.onSave} disabled={!props.canSave} saving={props.saving} status={props.status} />
      </section>
    </section>
  );
}
