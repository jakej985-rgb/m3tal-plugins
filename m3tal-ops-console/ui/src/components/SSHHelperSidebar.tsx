import React, { useEffect, useRef, useState } from 'react';
import { KeyRound, RefreshCw, Settings2, Terminal as TermIcon, X } from 'lucide-react';
import type { OpsAPIClient } from '../api/client';
import type { SessionSummary, SSHProfile } from '../types';

interface SSHHelperSidebarProps {
  client: OpsAPIClient;
  isOpen: boolean;
  onClose: () => void;
  sessions: SessionSummary[];
  activeSessionID: string;
  onSelectSession: (id: string) => void;
  onCloseSession: (id: string) => void;
  onConnectSSH: (profile: SSHProfile) => void;
  onManageSSH: () => void;
}

export const SSHHelperSidebar: React.FC<SSHHelperSidebarProps> = ({
  client,
  isOpen,
  onClose,
  sessions,
  activeSessionID,
  onSelectSession,
  onCloseSession,
  onConnectSSH,
  onManageSSH,
}) => {
  const sidebarRef = useRef<HTMLElement | null>(null);
  const [profiles, setProfiles] = useState<SSHProfile[]>([]);
  const [loading, setLoading] = useState(false);
  const [err, setErr] = useState('');

  const loadProfiles = async () => {
    setLoading(true);
    setErr('');
    try {
      const list = await client.listSSHProfiles();
      setProfiles(list);
    } catch (e) {
      setErr(e instanceof Error ? e.message : 'Failed to load SSH profiles');
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    if (!isOpen) return;
    void loadProfiles();
  }, [isOpen, client]);

  useEffect(() => {
    if (!isOpen) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return;
      // Preserve Escape for vim/less/tmux when focus is inside xterm.
      const isDrawer = typeof window !== 'undefined' && window.innerWidth <= 720;
      const focusInsideSidebar = Boolean(sidebarRef.current?.contains(document.activeElement));
      if (isDrawer || focusInsideSidebar) {
        onClose();
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [isOpen, onClose]);

  if (!isOpen) {
    return null;
  }

  const activeSSH = sessions.filter((s) => s.backend === 'ssh' && s.state !== 'closed');

  return (
    <>
      <button
        type="button"
        className="ops-ssh-backdrop"
        aria-label="Close SSH helper sidebar"
        onClick={onClose}
      />
      <aside ref={sidebarRef} id="ops-ssh-sidebar" className="ops-ssh-sidebar" aria-label="SSH Helper">
        <div className="ops-ssh-sidebar-head">
          <div className="ops-ssh-sidebar-title">
            <KeyRound size={14} color="#3b82f6" aria-hidden="true" />
            <span>SSH Helper</span>
          </div>
          <div className="ops-ssh-sidebar-actions">
            <button
              type="button"
              className="ops-icon-btn"
              aria-label="Refresh SSH profiles"
              disabled={loading}
              onClick={() => void loadProfiles()}
            >
              <RefreshCw size={13} />
            </button>
            <button
              type="button"
              className="ops-icon-btn"
              aria-label="Close SSH helper"
              onClick={onClose}
            >
              <X size={14} />
            </button>
          </div>
        </div>

        <div className="ops-ssh-sidebar-body">
          <section className="ops-ssh-section" aria-labelledby="ops-ssh-active-heading">
            <div className="ops-ssh-section-head">
              <h2 id="ops-ssh-active-heading">Active Connections</h2>
              <span className="ops-ssh-count">{activeSSH.length}</span>
            </div>
            {activeSSH.length === 0 ? (
              <p className="ops-ssh-empty">No active SSH sessions.</p>
            ) : (
              <ul className="ops-ssh-list">
                {activeSSH.map((session) => (
                  <li
                    key={session.id}
                    className={`ops-ssh-item ${session.id === activeSessionID ? 'active' : ''}`}
                  >
                    <button
                      type="button"
                      className="ops-ssh-item-main"
                      onClick={() => onSelectSession(session.id)}
                    >
                      <span className={`status-dot ${session.state}`} aria-hidden="true" />
                      <span className="ops-ssh-item-text">
                        <span className="ops-ssh-item-name">{session.title}</span>
                        {session.target && (
                          <span className="ops-ssh-item-meta">{session.target}</span>
                        )}
                      </span>
                    </button>
                    <button
                      type="button"
                      className="ops-icon-btn danger"
                      aria-label={`Disconnect ${session.title}`}
                      onClick={() => onCloseSession(session.id)}
                    >
                      <X size={12} />
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>

          <section className="ops-ssh-section" aria-labelledby="ops-ssh-profiles-heading">
            <div className="ops-ssh-section-head">
              <h2 id="ops-ssh-profiles-heading">Saved Profiles</h2>
              <span className="ops-ssh-count">{profiles.length}</span>
            </div>
            {err && (
              <p className="ops-ssh-error" role="alert">
                {err}
              </p>
            )}
            {loading && profiles.length === 0 ? (
              <p className="ops-ssh-empty">Loading profiles…</p>
            ) : profiles.length === 0 ? (
              <p className="ops-ssh-empty">No SSH profiles configured yet.</p>
            ) : (
              <ul className="ops-ssh-list">
                {profiles.map((profile) => (
                  <li key={profile.id} className="ops-ssh-profile">
                    <div className="ops-ssh-item-text">
                      <span className="ops-ssh-item-name">
                        {profile.name}
                        {!profile.enabled && <span className="ops-ssh-pill muted">disabled</span>}
                      </span>
                      <span className="ops-ssh-item-meta">
                        {profile.username}@{profile.host}:{profile.port}
                      </span>
                      <span className="ops-ssh-item-meta">auth: {profile.auth_mode}</span>
                    </div>
                    <button
                      type="button"
                      className="ops-btn ops-btn-primary ops-ssh-connect-btn"
                      disabled={!profile.enabled}
                      onClick={() => onConnectSSH(profile)}
                    >
                      <TermIcon size={12} /> Connect
                    </button>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </div>

        <div className="ops-ssh-sidebar-foot">
          <button type="button" className="ops-btn" style={{ width: '100%' }} onClick={onManageSSH}>
            <Settings2 size={13} /> Manage SSH
          </button>
        </div>
      </aside>
    </>
  );
};
