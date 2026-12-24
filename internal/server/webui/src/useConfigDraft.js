import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { clone, formatClock, localValidationError } from './utils.js';
import {
  apiError, getStructuredConfig, saveStructuredConfig, validateStructuredConfig,
} from './api.js';

export function useConfigDraft() {
  var [cfg, setCfg] = useState(null);
  var [revision, setRevision] = useState('');
  var [dirty, setDirty] = useState(false);
  var [loading, setLoading] = useState(true);
  var [loadError, setLoadError] = useState('');
  var [validation, setValidation] = useState({ text: '', cls: 'muted' });
  var [saveStatus, setSaveStatus] = useState({ text: '', cls: 'muted' });
  var [saving, setSaving] = useState(false);
  var [restartFields, setRestartFields] = useState(null);
  var [loadVersion, setLoadVersion] = useState(0);
  var validateSeq = useRef(0);
  var validateAbort = useRef(null);

  var loadConfig = useCallback(async function () {
    var res = await getStructuredConfig();
    if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
    var data = res.data || {};
    setCfg(data.config || {});
    setRevision(data.revision || '');
    setDirty(false);
    setValidation({ text: '', cls: 'muted' });
    setSaveStatus({ text: '', cls: 'muted' });
    setRestartFields(null);
    setLoadError('');
    setLoadVersion(function (v) { return v + 1; });
    validateSeq.current++;
    if (validateAbort.current) {
      try { validateAbort.current.abort(); } catch (e) {}
      validateAbort.current = null;
    }
    return data;
  }, []);

  useEffect(function () {
    var alive = true;
    setLoading(true);
    loadConfig().catch(function (e) {
      if (alive) setLoadError(e && e.message ? e.message : String(e));
    }).finally(function () {
      if (alive) setLoading(false);
    });
    return function () { alive = false; };
  }, [loadConfig]);

  var updateConfig = useCallback(function (mutator) {
    setCfg(function (prev) {
      if (!prev) return prev;
      var next = clone(prev);
      mutator(next);
      return next;
    });
    setDirty(true);
    setSaveStatus({ text: '', cls: 'muted' });
  }, []);

  // Validate the whole draft whenever it changes. Local checks catch the one
  // state the server would silently normalize (a restricted service with no
  // selected clients); the server remains authoritative for everything else.
  useEffect(function () {
    if (!cfg || !dirty) return;
    var localErr = localValidationError(cfg);
    if (localErr) {
      setValidation({ text: localErr, cls: 'err' });
      return;
    }
    setValidation({ text: 'Checking…', cls: 'muted' });
    var seq = ++validateSeq.current;
    var controller = new AbortController();
    validateAbort.current = controller;
    var timer = setTimeout(function () {
      validateStructuredConfig(cfg, controller.signal).then(function (res) {
        if (seq !== validateSeq.current) return;
        if (res.data && res.data.valid) {
          if (seq === validateSeq.current) {
            setValidation({ text: 'Unsaved changes - all values valid.', cls: 'muted' });
          }
          return;
        }
        var msg = res.data && res.data.error ? res.data.error : ('Invalid configuration (HTTP ' + res.status + ').');
        if (seq === validateSeq.current) setValidation({ text: msg, cls: 'err' });
      }).catch(function (e) {
        if (e && e.name === 'AbortError') return;
        if (seq !== validateSeq.current) return;
        setValidation({ text: 'Validation could not be reached: ' + (e && e.message ? e.message : e), cls: 'err' });
      });
    }, 350);
    return function () {
      clearTimeout(timer);
      try { controller.abort(); } catch (e) {}
    };
  }, [cfg, dirty]);

  var save = useCallback(async function () {
    if (!cfg || saving) return false;
    var localErr = localValidationError(cfg);
    if (localErr) {
      setSaveStatus({ text: localErr, cls: 'err' });
      return false;
    }
    validateSeq.current++;
    if (validateAbort.current) {
      try { validateAbort.current.abort(); } catch (e) {}
      validateAbort.current = null;
    }
    setSaving(true);
    setSaveStatus({ text: 'Saving…', cls: 'muted' });
    try {
      var res = await saveStructuredConfig(revision, cfg);
      if (!res.ok) {
        setSaveStatus({ text: 'Save failed: ' + apiError(res.data, 'HTTP ' + res.status), cls: 'err' });
        return false;
      }
      setDirty(false);
      setValidation({ text: '', cls: 'muted' });
      if (res.data && res.data.revision) setRevision(res.data.revision);
      if (res.data && res.data['restart-required']) setRestartFields(res.data['restart-fields'] || []);
      else setRestartFields(null);
      setSaveStatus({ text: 'Saved at ' + formatClock() + '.', cls: 'ok' });
      return true;
    } catch (e) {
      setSaveStatus({ text: 'Save failed: ' + (e && e.message ? e.message : e), cls: 'err' });
      return false;
    } finally {
      setSaving(false);
    }
  }, [cfg, saving, revision]);

  var applyRegeneratedJoinPath = useCallback(function (joinPath, rev) {
    setCfg(function (prev) {
      if (!prev) return prev;
      var next = clone(prev);
      if (!next.server) next.server = {};
      next.server['join-path'] = joinPath;
      return next;
    });
    if (rev) setRevision(rev);
    setSaveStatus({ text: '', cls: 'muted' });
  }, []);

  var localErr = cfg ? localValidationError(cfg) : '';
  var status = saveStatus.text ? saveStatus : validation;
  var canSave = !!cfg && !localErr && validation.cls !== 'err' && !saving;

  return {
    cfg: cfg,
    revision: revision,
    dirty: dirty,
    loading: loading,
    loadError: loadError,
    validation: validation,
    status: status,
    saving: saving,
    canSave: canSave,
    restartFields: restartFields,
    loadVersion: loadVersion,
    loadConfig: loadConfig,
    updateConfig: updateConfig,
    save: save,
    applyRegeneratedJoinPath: applyRegeneratedJoinPath,
  };
}
