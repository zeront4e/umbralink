import { createPortal } from 'preact/compat';
import { useEffect, useRef } from 'preact/hooks';

let dialogSeq = 0;
let openModals = 0;

const ICONS = {
  overview: [
    <rect x="3" y="3" width="7" height="7" rx="1" />,
    <rect x="14" y="3" width="7" height="7" rx="1" />,
    <rect x="14" y="14" width="7" height="7" rx="1" />,
    <rect x="3" y="14" width="7" height="7" rx="1" />,
  ],
  joins: [
    <path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2" />,
    <circle cx="9" cy="7" r="4" />,
    <line x1="19" y1="8" x2="19" y2="14" />,
    <line x1="22" y1="11" x2="16" y2="11" />,
  ],
  settings: [
    <line x1="4" y1="21" x2="4" y2="14" />, <line x1="4" y1="10" x2="4" y2="3" />,
    <line x1="12" y1="21" x2="12" y2="12" />, <line x1="12" y1="8" x2="12" y2="3" />,
    <line x1="20" y1="21" x2="20" y2="16" />, <line x1="20" y1="12" x2="20" y2="3" />,
    <line x1="1" y1="14" x2="7" y2="14" />, <line x1="9" y1="8" x2="15" y2="8" />,
    <line x1="17" y1="16" x2="23" y2="16" />,
  ],
  shield: [
    <path d="M12 22s8-4 8-10V5l-8-3-8 3v7c0 6 8 10 8 10z" />,
    <path d="M9 12l2 2 4-4" />,
  ],
  clients: [
    <path d="M17 21v-2a4 4 0 0 0-4-4H5a4 4 0 0 0-4 4v2" />,
    <circle cx="9" cy="7" r="4" />,
    <path d="M23 21v-2a4 4 0 0 0-3-3.87" />,
    <path d="M16 3.13a4 4 0 0 1 0 7.75" />,
  ],
  services: [
    <rect x="2" y="3" width="20" height="7" rx="2" />,
    <rect x="2" y="14" width="20" height="7" rx="2" />,
    <line x1="6" y1="6.5" x2="6.01" y2="6.5" />,
    <line x1="6" y1="17.5" x2="6.01" y2="17.5" />,
  ],
  logs: [
    <polyline points="4 17 10 11 4 5" />,
    <line x1="12" y1="19" x2="20" y2="19" />,
  ],
  api: [
    <path d="M4 7h16" />, <path d="M4 12h16" />, <path d="M4 17h10" />,
    <circle cx="19" cy="17" r="2" />,
  ],
  code: [
    <polyline points="16 18 22 12 16 6" />,
    <polyline points="8 6 2 12 8 18" />,
  ],
  moon: [<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z" />],
  sun: [
    <circle cx="12" cy="12" r="4" />,
    <line x1="12" y1="2" x2="12" y2="4" />, <line x1="12" y1="20" x2="12" y2="22" />,
    <line x1="4.93" y1="4.93" x2="6.34" y2="6.34" />, <line x1="17.66" y1="17.66" x2="19.07" y2="19.07" />,
    <line x1="2" y1="12" x2="4" y2="12" />, <line x1="20" y1="12" x2="22" y2="12" />,
    <line x1="6.34" y1="17.66" x2="4.93" y2="19.07" />, <line x1="17.66" y1="6.34" x2="19.07" y2="4.93" />,
  ],
  plus: [<line x1="12" y1="5" x2="12" y2="19" />, <line x1="5" y1="12" x2="19" y2="12" />],
  edit: [
    <path d="M12 20h9" />,
    <path d="M16.5 3.5a2.12 2.12 0 0 1 3 3L7 19l-4 1 1-4z" />,
  ],
  trash: [
    <polyline points="3 6 5 6 21 6" />,
    <path d="M19 6l-1 14H6L5 6" />,
    <path d="M10 11v6" />, <path d="M14 11v6" />,
    <path d="M9 6V4h6v2" />,
  ],
  search: [<circle cx="11" cy="11" r="7" />, <line x1="21" y1="21" x2="16.65" y2="16.65" />],
  copy: [
    <rect x="9" y="9" width="12" height="12" rx="2" />,
    <path d="M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1" />,
  ],
  close: [<line x1="6" y1="6" x2="18" y2="18" />, <line x1="18" y1="6" x2="6" y2="18" />],
  refresh: [
    <polyline points="23 4 23 10 17 10" />,
    <path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />,
  ],
  warning: [
    <path d="M10.29 3.86L1.82 18a2 2 0 0 0 1.71 3h16.94a2 2 0 0 0 1.71-3L13.71 3.86a2 2 0 0 0-3.42 0z" />,
    <line x1="12" y1="9" x2="12" y2="13" />, <line x1="12" y1="17" x2="12.01" y2="17" />,
  ],
};

export function Icon(props) {
  var name = props.name;
  var className = 'icon' + (props.className ? ' ' + props.className : '');
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor"
      stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      {ICONS[name] || null}
    </svg>
  );
}

function focusableElements(root) {
  if (!root) return [];
  return Array.prototype.slice.call(root.querySelectorAll(
    'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'
  )).filter(function (el) {
    return !el.hasAttribute('hidden') && el.getClientRects().length > 0;
  });
}

export function Modal(props) {
  var titleIdRef = useRef(null);
  if (!titleIdRef.current) titleIdRef.current = 'dialog-title-' + (++dialogSeq);
  var boxRef = useRef(null);
  var onCloseRef = useRef(props.onClose);
  var busyRef = useRef(!!props.busy);
  onCloseRef.current = props.onClose;
  busyRef.current = !!props.busy;

  useEffect(function () {
    var previous = document.activeElement;
    var box = boxRef.current;
    openModals++;
    document.body.classList.add('modal-open');

    var target = box && (box.querySelector('[data-autofocus]') || focusableElements(box)[0] || box);
    if (target && target.focus) target.focus();

    function onKeyDown(e) {
      if (e.key === 'Escape') {
        if (!busyRef.current && onCloseRef.current) {
          e.preventDefault();
          e.stopPropagation();
          onCloseRef.current();
        }
        return;
      }
      if (e.key !== 'Tab' || !box) return;
      var items = focusableElements(box);
      if (!items.length) {
        e.preventDefault();
        box.focus();
        return;
      }
      var first = items[0];
      var last = items[items.length - 1];
      if (e.shiftKey && document.activeElement === first) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault();
        first.focus();
      }
    }

    document.addEventListener('keydown', onKeyDown, true);
    return function () {
      document.removeEventListener('keydown', onKeyDown, true);
      openModals = Math.max(0, openModals - 1);
      if (!openModals) document.body.classList.remove('modal-open');
      if (previous && previous.focus && document.contains(previous)) {
        try { previous.focus(); } catch (e) {}
      }
    };
  }, []);

  var sizeClass = ' modal-' + (props.size || 'md');
  var backdrop = (
    <div className="modal-backdrop" onMouseDown={function (e) {
      if (e.target === e.currentTarget && !props.busy && props.onClose) props.onClose();
    }}>
      <div className={'modal-box' + sizeClass} role="dialog" aria-modal="true"
        aria-labelledby={titleIdRef.current} tabIndex={-1} ref={boxRef}>
        <div className="modal-head">
          <h2 id={titleIdRef.current}>{props.title}</h2>
          {props.onClose && (
            <button type="button" className="small icon-button" aria-label="Close dialog"
              onClick={props.onClose} disabled={props.busy}>
              <Icon name="close" />
            </button>
          )}
        </div>
        <div className="modal-body">{props.children}</div>
        {props.footer && <div className="modal-actions">{props.footer}</div>}
      </div>
    </div>
  );
  return createPortal(backdrop, document.body);
}

export function SaveBar(props) {
  var status = props.status || { text: '', cls: 'muted' };
  return (
    <div className="savebar">
      <button type="button" className="primary" onClick={props.onSave}
        disabled={!!props.disabled || !!props.saving}>
        {props.saving ? 'Saving…' : (props.label || 'Save')}
      </button>
      <div className={'status ' + (status.cls || 'muted')} role={status.cls === 'err' ? 'alert' : 'status'}>
        {status.text || ''}
      </div>
    </div>
  );
}

export function Callout(props) {
  var kind = props.kind || 'info';
  return (
    <div className={'callout ' + kind} role={kind === 'error' ? 'alert' : undefined}>
      {kind === 'warning' && <Icon name="warning" />}
      <div>{props.children}</div>
    </div>
  );
}

export function Field(props) {
  var error = props.error;
  var id = props.htmlFor;
  return (
    <div className={'field' + (props.className ? ' ' + props.className : '')}>
      {props.label && <label htmlFor={id}>{props.label}{props.required && <span className="req"> required</span>}</label>}
      {props.children}
      {props.hint && <div className="hint">{props.hint}</div>}
      {error && <div className="field-error" role="alert">{error}</div>}
    </div>
  );
}

export function Spinner(props) {
  return <span className="spinner" aria-hidden="true" />;
}
