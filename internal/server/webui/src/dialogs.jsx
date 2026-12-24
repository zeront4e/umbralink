import { createContext } from 'preact';
import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'preact/hooks';
import { Icon, Modal } from './ui.jsx';

export async function copyText(text) {
  if (navigator.clipboard && navigator.clipboard.writeText) {
    try {
      await navigator.clipboard.writeText(text);
      return true;
    } catch (e) {}
  }
  try {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.setAttribute('readonly', '');
    ta.className = 'clipboard-shim';
    document.body.appendChild(ta);
    ta.select();
    var ok = document.execCommand && document.execCommand('copy');
    document.body.removeChild(ta);
    return !!ok;
  } catch (e) {
    return false;
  }
}

const ToastContext = createContext(function () {});

export function ToastProvider(props) {
  var [items, setItems] = useState([]);
  var seq = useRef(0);
  var timers = useRef({});

  useEffect(function () {
    return function () {
      Object.keys(timers.current).forEach(function (k) { clearTimeout(timers.current[k]); });
      timers.current = {};
    };
  }, []);

  var notify = useCallback(function (message, kind) {
    var id = ++seq.current;
    setItems(function (prev) { return prev.concat([{ id: id, message: message, kind: kind || 'ok' }]); });
    timers.current[id] = setTimeout(function () {
      delete timers.current[id];
      setItems(function (prev) { return prev.filter(function (it) { return it.id !== id; }); });
    }, 3600);
    return id;
  }, []);

  var dismiss = useCallback(function (id) {
    if (timers.current[id]) {
      clearTimeout(timers.current[id]);
      delete timers.current[id];
    }
    setItems(function (prev) { return prev.filter(function (it) { return it.id !== id; }); });
  }, []);

  return (
    <ToastContext.Provider value={notify}>
      {props.children}
      <div className="toasts" aria-live="polite" aria-atomic="false">
        {items.map(function (it) {
          return (
            <div key={it.id} className={'toast ' + it.kind} role="status">
              <span>{it.message}</span>
              <button type="button" className="toast-close" aria-label="Dismiss notification"
                onClick={function () { dismiss(it.id); }}>
                <Icon name="close" />
              </button>
            </div>
          );
        })}
      </div>
    </ToastContext.Provider>
  );
}

export function useToast() {
  return useContext(ToastContext);
}

const DialogContext = createContext(null);

export function useDialogs() {
  var ctx = useContext(DialogContext);
  if (!ctx) throw new Error('useDialogs must be used inside DialogProvider');
  return ctx;
}

export function DialogProvider(props) {
  var [dlg, setDlg] = useState(null);
  var activeResolve = useRef(null);

  var open = useCallback(function (next) {
    return new Promise(function (resolve) {
      activeResolve.current = resolve;
      setDlg(next);
    });
  }, []);

  var close = useCallback(function (result) {
    var resolve = activeResolve.current;
    activeResolve.current = null;
    setDlg(null);
    if (resolve) resolve(result);
  }, []);

  var api = useMemo(function () {
    return {
      confirm: function (opts) { return open({ kind: 'confirm', opts: opts || {} }); },
      prompt: function (opts) { return open({ kind: 'prompt', opts: opts || {} }); },
      alert: function (opts) { return open({ kind: 'alert', opts: typeof opts === 'string' ? { message: opts } : (opts || {}) }); },
    };
  }, [open]);

  var content = null;
  if (dlg && dlg.kind === 'confirm') content = <ConfirmDialog opts={dlg.opts} onDone={close} />;
  else if (dlg && dlg.kind === 'prompt') content = <PromptDialog opts={dlg.opts} onDone={close} />;
  else if (dlg && dlg.kind === 'alert') content = <AlertDialog opts={dlg.opts} onDone={close} />;

  return (
    <DialogContext.Provider value={api}>
      {props.children}
      {content}
    </DialogContext.Provider>
  );
}

function ConfirmDialog(props) {
  var o = props.opts;
  return (
    <Modal title={o.title || 'Confirm'} size="sm" onClose={function () { props.onDone(false); }}
      footer={
        <FragmentButtons>
          <button type="button" data-autofocus={o.danger ? '' : undefined}
            onClick={function () { props.onDone(false); }}>
            {o.cancelLabel || 'Cancel'}
          </button>
          <button type="button" className={o.danger ? 'danger primary' : 'primary'}
            data-autofocus={o.danger ? undefined : ''}
            onClick={function () { props.onDone(true); }}>
            {o.confirmLabel || 'Confirm'}
          </button>
        </FragmentButtons>
      }>
      {o.message && <p className="prewrap dialog-message">{o.message}</p>}
      {o.detail && <p className="muted prewrap">{o.detail}</p>}
    </Modal>
  );
}

function AlertDialog(props) {
  var o = props.opts;
  return (
    <Modal title={o.title || 'Notice'} size="sm" onClose={function () { props.onDone(); }}
      footer={
        <button type="button" className="primary" data-autofocus onClick={function () { props.onDone(); }}>
          {o.confirmLabel || 'OK'}
        </button>
      }>
      {o.message && <p className="prewrap dialog-message">{o.message}</p>}
      {o.detail && <p className="muted prewrap">{o.detail}</p>}
    </Modal>
  );
}

let promptSeq = 0;

function PromptDialog(props) {
  var o = props.opts;
  var notify = useToast();
  var formIdRef = useRef(null);
  if (!formIdRef.current) formIdRef.current = 'prompt-form-' + (++promptSeq);
  var inputIdRef = useRef(null);
  if (!inputIdRef.current) inputIdRef.current = 'prompt-input-' + promptSeq;
  var initial = o.value !== undefined ? o.value : (o.initialValue !== undefined ? o.initialValue : '');
  var [value, setValue] = useState(initial);

  async function doCopy() {
    var ok = await copyText(value);
    notify(ok ? 'Copied to the clipboard.' : 'Copy failed. Select the text and copy it manually.', ok ? 'ok' : 'err');
  }

  function submit(e) {
    e.preventDefault();
    props.onDone(value);
  }

  var hasCancel = o.cancelLabel !== null;
  return (
    <Modal title={o.title || 'Input'} size="md" onClose={function () { props.onDone(null); }}
      footer={
        <FragmentButtons>
          {o.copy && (
            <button type="button" onClick={doCopy}>
              <Icon name="copy" /> Copy
            </button>
          )}
          {hasCancel && (
            <button type="button" onClick={function () { props.onDone(null); }}>
              {o.cancelLabel || 'Cancel'}
            </button>
          )}
          <button type="submit" form={formIdRef.current} className="primary">
            {o.confirmLabel || 'Continue'}
          </button>
        </FragmentButtons>
      }>
      <form id={formIdRef.current} onSubmit={submit}>
        {o.message && <p className="prewrap dialog-message">{o.message}</p>}
        {o.label && <label className="field-label" htmlFor={inputIdRef.current}>{o.label}</label>}
        <input id={inputIdRef.current} type={o.inputType || 'text'} value={value} readOnly={!!o.readOnly}
          placeholder={o.placeholder || ''} className={(o.monotone || o.readOnly) ? 'keyid' : ''}
          data-autofocus onFocus={function (e) { if (o.readOnly || o.selectOnFocus) e.target.select(); }}
          onInput={function (e) { setValue(e.target.value); }} />
        {o.hint && <div className="hint">{o.hint}</div>}
      </form>
    </Modal>
  );
}

// Preact renders arrays as children; this wrapper simply keeps the footer
// readable without affecting layout.
function FragmentButtons(props) {
  return <>{props.children}</>;
}
