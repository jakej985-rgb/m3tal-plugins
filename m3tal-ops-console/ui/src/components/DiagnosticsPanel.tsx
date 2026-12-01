import React, { useEffect, useState } from 'react';
import { RefreshCw, ShieldAlert, ShieldCheck } from 'lucide-react';
import { OpsAPIClient } from '../api/client';
import type { AuditEvent, HealthReport } from '../types';

interface DiagnosticsPanelProps {
  client: OpsAPIClient;
  isAdmin: boolean;
}

export const DiagnosticsPanel: React.FC<DiagnosticsPanelProps> = ({ client, isAdmin }) => {
  const [health, setHealth] = useState<HealthReport | null>(null);
  const [audit, setAudit] = useState<AuditEvent[]>([]);
  const [err, setErr] = useState('');

  const refresh = async () => {
    setErr('');
    try {
      const h = await client.getHealth();
      setHealth(h);
      if (isAdmin) {
        setAudit(await client.getAuditEvents());
      }
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load diagnostics');
    }
  };

  useEffect(() => {
    void refresh();
  }, [isAdmin]);

  return (
    <div className="ops-panel">
      <div className="ops-card" style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
        <div>
          <strong>System Capabilities & Adapter Health</strong>
          <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>
            Linux-first Bubblewrap probe, cgroups v2, seccomp, and optional adapter readiness
          </div>
        </div>
        <button className="ops-btn" type="button" onClick={() => void refresh()}>
          <RefreshCw size={13} /> Refresh
        </button>
      </div>

      {err && <div className="ops-card" style={{ borderColor: 'rgba(239,68,68,0.5)', color: '#fca5a5' }}>{err}</div>}

      {health && (
        <>
          <div className="ops-grid">
            <div className="ops-card">
              <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>Status / Version</div>
              <div style={{ fontSize: 18, fontWeight: 700, marginTop: 4 }}>
                {health.status.toUpperCase()} · v{health.version}
              </div>
              <div style={{ fontSize: 12, color: 'var(--text-secondary)', marginTop: 4 }}>
                Listener: <code>{health.listen_addr}</code> · Default: <code>{health.default_backend}</code>
              </div>
            </div>
            <div className="ops-card">
              <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>Kernel Sandbox Probes</div>
              <div style={{ fontSize: 12, marginTop: 6, display: 'grid', gridTemplateColumns: '1fr 1fr', gap: 4 }}>
                <span>Bubblewrap: {health.capabilities.bubblewrap_available ? 'OK' : 'Missing'}</span>
                <span>User NS: {health.capabilities.user_namespaces ? 'OK' : 'Blocked'}</span>
                <span>cgroups v2: {health.capabilities.cgroups_v2 ? 'OK' : 'Fallback'}</span>
                <span>Seccomp: {health.capabilities.seccomp_supported ? 'OK' : 'No'}</span>
                <span>systemd-run: {health.capabilities.systemd_run_available ? 'OK' : 'No'}</span>
                <span>Docker CLI: {health.capabilities.docker_available ? 'Present' : 'Absent'}</span>
              </div>
            </div>
          </div>

          <div className="ops-card">
            <strong style={{ display: 'block', marginBottom: 8 }}>Execution Backends</strong>
            <table className="ops-table">
              <thead>
                <tr><th>Backend</th><th>Enabled</th><th>Available</th><th>Details</th></tr>
              </thead>
              <tbody>
                {health.capabilities.backends.map((b) => (
                  <tr key={b.name}>
                    <td><code>{b.name}</code></td>
                    <td>{b.enabled ? 'Yes' : 'No'}</td>
                    <td>
                      <span style={{ display: 'inline-flex', alignItems: 'center', gap: 4, color: b.available ? 'var(--ok)' : 'var(--text-muted)' }}>
                        {b.available ? <ShieldCheck size={13} /> : <ShieldAlert size={13} />}
                        {b.available ? 'Ready' : 'Unavailable'}
                      </span>
                    </td>
                    <td style={{ color: 'var(--text-secondary)' }}>{b.errors?.[0] || b.details || '-'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}

      {isAdmin && (
        <div className="ops-card">
          <strong style={{ display: 'block', marginBottom: 8 }}>Recent Security Audit Events (Terminal I/O Excluded)</strong>
          <table className="ops-table">
            <thead>
              <tr><th>Time</th><th>Category</th><th>Action</th><th>Actor</th><th>Target</th><th>Outcome</th></tr>
            </thead>
            <tbody>
              {audit.slice().reverse().map((ev) => (
                <tr key={ev.event_id}>
                  <td style={{ fontSize: 11, color: 'var(--text-secondary)' }}>{new Date(ev.timestamp).toLocaleTimeString()}</td>
                  <td>{ev.category}</td>
                  <td><code>{ev.action}</code></td>
                  <td>{ev.actor || '-'}</td>
                  <td><code>{ev.target || '-'}</code></td>
                  <td style={{ color: ev.outcome === 'allow' ? 'var(--ok)' : 'var(--danger)' }}>{ev.outcome}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
};
