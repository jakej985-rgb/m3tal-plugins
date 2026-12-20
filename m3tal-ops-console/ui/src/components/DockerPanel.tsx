import React, { useEffect, useState } from 'react';
import { RefreshCw, ScrollText, Terminal as TermIcon } from 'lucide-react';
import { OpsAPIClient } from '../api/client';
import type { DockerContainer } from '../types';

interface DockerPanelProps {
  client: OpsAPIClient;
  dockerEnabled: boolean;
  lifecycleEnabled: boolean;
  execEnabled: boolean;
  onExecContainer: (container: DockerContainer) => void;
}

export const DockerPanel: React.FC<DockerPanelProps> = ({
  client,
  dockerEnabled,
  lifecycleEnabled,
  execEnabled,
  onExecContainer,
}) => {
  const [containers, setContainers] = useState<DockerContainer[]>([]);
  const [filter, setFilter] = useState('');
  const [logsTarget, setLogsTarget] = useState('');
  const [logsText, setLogsText] = useState('');
  const [inspectTarget, setInspectTarget] = useState('');
  const [inspectJson, setInspectJson] = useState('');
  const [confirmAction, setConfirmAction] = useState<{ container: DockerContainer; action: 'start' | 'stop' | 'restart' } | null>(null);
  const [err, setErr] = useState('');

  const refresh = async () => {
    if (!dockerEnabled) return;
    setErr('');
    try {
      setContainers(await client.listDockerContainers());
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to query Docker adapter');
    }
  };

  useEffect(() => {
    void refresh();
  }, [dockerEnabled]);

  if (!dockerEnabled) {
    return (
      <div className="ops-panel">
        <div className="ops-card">
          <strong>Controlled Docker Operations Disabled</strong>
          <p style={{ color: 'var(--text-secondary)', marginBottom: 0 }}>
            Docker diagnostics and container exec remain off by default. Enable <code>docker_enabled</code> in settings to use the controlled read-only-first adapter (no raw socket is ever exposed to terminal shells).
          </p>
        </div>
      </div>
    );
  }

  const filtered = containers.filter((c) => {
    const q = filter.trim().toLowerCase();
    if (!q) return true;
    return (
      c.name.toLowerCase().includes(q) ||
      c.image.toLowerCase().includes(q) ||
      (c.compose_project || '').toLowerCase().includes(q)
    );
  });

  const handleLifecycle = async (c: DockerContainer, action: 'start' | 'stop' | 'restart') => {
    setConfirmAction(null);
    setErr('');
    try {
      await client.dockerLifecycle(c.name, action, true);
      await refresh();
    } catch (e) {
      setErr(e instanceof Error ? e.message : `Lifecycle ${action} failed`);
    }
  };

  return (
    <div className="ops-panel">
      {err && <div className="ops-card" style={{ borderColor: 'rgba(239,68,68,0.5)', color: '#fca5a5' }}>{err}</div>}

      <div className="ops-card" style={{ display: 'flex', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}>
        <strong style={{ marginRight: 'auto' }}>Container Troubleshooting (Controlled Adapter)</strong>
        <input
          className="ops-input"
          placeholder="Filter by name, image, or Compose project..."
          value={filter}
          onChange={(e) => setFilter(e.target.value)}
        />
        <button className="ops-btn" type="button" onClick={() => void refresh()}>
          <RefreshCw size={13} /> Refresh
        </button>
      </div>

      <div className="ops-card" style={{ overflowX: 'auto' }}>
        <table className="ops-table">
          <thead>
            <tr>
              <th>Container</th>
              <th>Image</th>
              <th>Compose</th>
              <th>State</th>
              <th>Troubleshooting</th>
            </tr>
          </thead>
          <tbody>
            {filtered.map((c) => (
              <tr key={c.id}>
                <td><strong>{c.name}</strong><div style={{ fontSize: 11, color: 'var(--text-muted)' }}>{c.short_id}</div></td>
                <td><code>{c.image}</code></td>
                <td>{c.compose_project ? `${c.compose_project}/${c.compose_service || ''}` : '-'}</td>
                <td>{c.state} · <span style={{ color: 'var(--text-secondary)' }}>{c.status}</span></td>
                <td style={{ display: 'flex', gap: 6, flexWrap: 'wrap' }}>
                  <button
                    className="ops-btn"
                    type="button"
                    onClick={async () => {
                      setInspectTarget('');
                      setLogsTarget(c.name);
                      try {
                        const res = await client.getDockerLogs(c.name, 200);
                        setLogsText(res.logs || '(no logs)');
                      } catch (e) {
                        setErr(e instanceof Error ? e.message : 'Failed to load logs');
                      }
                    }}
                  >
                    <ScrollText size={12} /> Logs
                  </button>
                  <button
                    className="ops-btn"
                    type="button"
                    onClick={async () => {
                      setLogsTarget('');
                      setInspectTarget(c.name);
                      try {
                        const data = await client.inspectDockerContainer(c.name);
                        setInspectJson(JSON.stringify(data, null, 2));
                      } catch (e) {
                        setErr(e instanceof Error ? e.message : 'Inspect failed');
                      }
                    }}
                  >
                    Inspect
                  </button>
                  {execEnabled && c.state === 'running' && (
                    <button className="ops-btn ops-btn-primary" type="button" onClick={() => onExecContainer(c)}>
                      <TermIcon size={12} /> Exec
                    </button>
                  )}
                  {lifecycleEnabled && (
                    <>
                      <button className="ops-btn" type="button" onClick={() => setConfirmAction({ container: c, action: 'restart' })}>Restart</button>
                      <button className="ops-btn ops-btn-danger" type="button" onClick={() => setConfirmAction({ container: c, action: 'stop' })}>Stop</button>
                    </>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      {logsTarget && (
        <div className="ops-card">
          <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 8 }}>
            <strong>Logs: {logsTarget}</strong>
            <button className="ops-btn" type="button" onClick={() => setLogsTarget('')}>Close</button>
          </div>
          <pre style={{ margin: 0, maxHeight: 320, overflow: 'auto', fontSize: 12, background: '#080b0f', padding: 10, borderRadius: 6 }}>
            {logsText}
          </pre>
        </div>
      )}

      {inspectTarget && (
        <div className="ops-card">
          <div style={{ display: 'flex', justifyContent: 'space-between', marginBottom: 8 }}>
            <strong>Inspect: {inspectTarget} (env secrets redacted)</strong>
            <button className="ops-btn" type="button" onClick={() => setInspectTarget('')}>Close</button>
          </div>
          <pre style={{ margin: 0, maxHeight: 320, overflow: 'auto', fontSize: 12, background: '#080b0f', padding: 10, borderRadius: 6 }}>
            {inspectJson}
          </pre>
        </div>
      )}

      {confirmAction && (
        <div className="ops-modal-backdrop" onClick={() => setConfirmAction(null)}>
          <div className="ops-modal" onClick={(e) => e.stopPropagation()}>
            <strong>Confirm Container Action</strong>
            <div style={{ fontSize: 13, color: 'var(--text-secondary)' }}>
              Confirm <code>{confirmAction.action}</code> for allowlisted container <strong>{confirmAction.container.name}</strong>?
            </div>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button className="ops-btn" type="button" onClick={() => setConfirmAction(null)}>Cancel</button>
              <button
                className="ops-btn ops-btn-danger"
                type="button"
                onClick={() => void handleLifecycle(confirmAction.container, confirmAction.action)}
              >
                Confirm {confirmAction.action}
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
