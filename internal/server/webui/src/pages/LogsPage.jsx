import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { apiError, getLogs } from '../api.js';
import { Icon } from '../ui.jsx';

export function LogsPage(props) {
  var active = !!props.active;
  var [linesCount, setLinesCount] = useState(200);
  var [auto, setAuto] = useState(true);
  var [lines, setLines] = useState([]);
  var [total, setTotal] = useState(0);
  var [loaded, setLoaded] = useState(false);
  var [error, setError] = useState('');
  var viewRef = useRef(null);
  var seq = useRef(0);

  var refresh = useCallback(function () {
    var my = ++seq.current;
    return getLogs(linesCount).then(function (res) {
      if (my !== seq.current) return;
      if (!res.ok) throw new Error(apiError(res.data, 'HTTP ' + res.status));
      var d = res.data || {};
      setLines(d.lines || []);
      setTotal(d.total || 0);
      setLoaded(true);
      setError('');
    }).catch(function (e) {
      if (my !== seq.current) return;
      setLoaded(true);
      setError(e && e.message ? e.message : String(e));
    });
  }, [linesCount]);

  useEffect(function () {
    if (!active) return;
    refresh();
  }, [active, refresh]);

  useEffect(function () {
    if (!active || !auto) return;
    var timer = setInterval(refresh, 3000);
    return function () { clearInterval(timer); };
  }, [active, auto, refresh]);

  useEffect(function () {
    if (viewRef.current) viewRef.current.scrollTop = viewRef.current.scrollHeight;
  }, [lines]);

  return (
    <section className={'tab' + (active ? ' active' : '')} id="tab-logs">
      <section className="card">
        <div className="row">
          <h2 className="h0">Server logs <span className="muted">(most recent lines, kept in memory)</span></h2>
          <div className="row log-controls">
            <select aria-label="Number of log lines to show" value={String(linesCount)} title="How many recent lines to show"
              onChange={function (e) { setLinesCount(parseInt(e.target.value, 10)); }}>
              <option value="200">200 lines</option>
              <option value="500">500 lines</option>
              <option value="1000">1000 lines</option>
            </select>
            <label className="chk"><input type="checkbox" checked={auto}
              onChange={function (e) { setAuto(e.target.checked); }} /> auto-refresh</label>
            <button type="button" onClick={refresh}><Icon name="refresh" /> Refresh</button>
          </div>
        </div>
        <div className="muted mt10" role="status">
          {error ? ('Could not load logs: ' + error) : (loaded ? ('showing the last ' + lines.length + ' of ' + total + ' line(s)') : 'Loading logs…')}
        </div>
        <pre className="log-view" ref={viewRef}>{lines.length ? lines.join('\n') : (loaded ? '(no log lines yet)' : '')}</pre>
      </section>
    </section>
  );
}
