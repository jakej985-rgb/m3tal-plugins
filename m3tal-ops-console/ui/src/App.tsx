import React, { useEffect, useMemo, useState } from 'react';
import {
  Activity,
  Container,
  FolderOpen,
  KeyRound,
  PanelRight,
  Plus,
  Settings,
  Terminal as TermIcon,
  X,
} from 'lucide-react';
import { OpsAPIClient } from './api/client';
import { TerminalPane } from './components/TerminalPane';
import { WorkspacePanel } from './components/WorkspacePanel';
import { SSHPanel } from './components/SSHPanel';
import { SSHHelperSidebar } from './components/SSHHelperSidebar';
import { DockerPanel } from './components/DockerPanel';
import { DiagnosticsPanel } from './components/DiagnosticsPanel';
import {
  DEFAULT_PREFS,
  type AuthContextInfo,
  type DockerContainer,
  type NavSection,
  type SessionSummary,
  type SSHProfile,
  type TerminalPreferences,
} from './types';

const PREFS_STORAGE_KEY = 'm3tal_ops_console_prefs_v1';
const SSH_SIDEBAR_STORAGE_KEY = 'm3tal_ops_console_ssh_sidebar_open_v1';

function loadSSHSidebarOpen(): boolean {
  if (typeof window === 'undefined') return false;
  try {
    const saved = localStorage.getItem(SSH_SIDEBAR_STORAGE_KEY);
    if (saved === 'true' || saved === 'false') {
      return saved === 'true';
    }
  } catch {
    // ignore storage access errors
  }
  return window.innerWidth >= 960;
}

function defaultBaseURL(): string {
  if (typeof window !== 'undefined' && (window.location.protocol === 'http:' || window.location.protocol === 'https:')) {
    return window.location.origin;
  }
  return 'http://127.0.0.1:7685';
}

function loadPrefs(): TerminalPreferences {
  try {
    const raw = localStorage.getItem(PREFS_STORAGE_KEY);
    if (!raw) return DEFAULT_PREFS;
    return { ...DEFAULT_PREFS, ...JSON.parse(raw) };
  } catch {
    return DEFAULT_PREFS;
  }
}

export const App: React.FC = () => {
  const initialBase = useMemo(() => defaultBaseURL(), []);
  const client = useMemo(() => new OpsAPIClient(initialBase), [initialBase]);

  const [authInfo, setAuthInfo] = useState<AuthContextInfo | null>(null);
  const [authState, setAuthState] = useState<'bootstrapping' | 'ready' | 'manual'>('bootstrapping');
  const [authErr, setAuthErr] = useState('');
  const [manualBase, setManualBase] = useState(initialBase);
  const [manualTicket, setManualTicket] = useState('');

  const [section, setSection] = useState<NavSection>('terminal');
  const [sessions, setSessions] = useState<SessionSummary[]>([]);
  const [activeSessionID, setActiveSessionID] = useState('');
  const [nonces, setNonces] = useState<Record<string, string>>({});
  const [prefs, setPrefs] = useState<TerminalPreferences>(loadPrefs);
  const [showPrefs, setShowPrefs] = useState(false);
  const [showNewSession, setShowNewSession] = useState(false);
  const [newTitle, setNewTitle] = useState('');
  const [newBackend, setNewBackend] = useState<'native' | 'docker'>('native');
  const [renameTarget, setRenameTarget] = useState<SessionSummary | null>(null);
  const [renameInput, setRenameInput] = useState('');
  const [errorBanner, setErrorBanner] = useState('');
  const [sshSidebarOpen, setSSHSidebarOpen] = useState<boolean>(loadSSHSidebarOpen);

  useEffect(() => {
    try {
      localStorage.setItem(SSH_SIDEBAR_STORAGE_KEY, String(sshSidebarOpen));
    } catch {
      // ignore storage quota errors
    }
  }, [sshSidebarOpen]);

  useEffect(() => {
    try {
      localStorage.setItem(PREFS_STORAGE_KEY, JSON.stringify(prefs));
    } catch {
      // ignore storage quota errors
    }
  }, [prefs]);

  const initSessionList = async () => {
    const list = await client.listSessions();
    setSessions(list);
    if (list.length > 0) {
      setActiveSessionID(list[0].id);
    }
  };

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const info = await client.bootstrapFromCore();
        if (cancelled) return;
        setAuthInfo(info);
        setNewBackend(info.default_backend || 'native');
        setAuthState('ready');
        await initSessionList();
      } catch (err) {
        if (cancelled) return;
        setAuthErr(err instanceof Error ? err.message : 'Core ticket bootstrap unavailable');
        setAuthState('manual');
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [client]);

  const createTerminalSession = async (opts: {
    title?: string;
    backend?: string;
    workspace_ids?: string[];
    ssh_profile_id?: string;
    docker_container_id?: string;
  }) => {
    setErrorBanner('');
    try {
      const res = await client.createSession({
        title: opts.title,
        backend: opts.backend || authInfo?.default_backend || 'native',
        cols: 100,
        rows: 30,
        workspace_ids: opts.workspace_ids,
        ssh_profile_id: opts.ssh_profile_id,
        docker_container_id: opts.docker_container_id,
      });
      setNonces((prev) => ({ ...prev, [res.session.id]: res.ws_nonce }));
      setSessions((prev) => [res.session, ...prev]);
      setActiveSessionID(res.session.id);
      setSection('terminal');
      setShowNewSession(false);
      setNewTitle('');
    } catch (e) {
      setErrorBanner(e instanceof Error ? e.message : 'Failed to create terminal session');
    }
  };

  const handleCloseSession = async (id: string) => {
    try {
      await client.closeSession(id);
      const remaining = sessions.filter((s) => s.id !== id);
      setSessions(remaining);
      if (activeSessionID === id) {
        setActiveSessionID(remaining[0]?.id || '');
      }
    } catch (e) {
      setErrorBanner(e instanceof Error ? e.message : 'Failed to close session');
    }
  };

  const openRenameModal = (s: SessionSummary) => {
    setRenameTarget(s);
    setRenameInput(s.title);
  };

  const submitRenameSession = async () => {
    if (!renameTarget) return;
    const trimmed = renameInput.trim();
    if (!trimmed || trimmed === renameTarget.title) {
      setRenameTarget(null);
      return;
    }
    try {
      const updated = await client.renameSession(renameTarget.id, trimmed);
      setSessions((prev) => prev.map((x) => (x.id === renameTarget.id ? updated : x)));
      setRenameTarget(null);
    } catch (e) {
      setErrorBanner(e instanceof Error ? e.message : 'Rename failed');
    }
  };

  if (authState === 'bootstrapping') {
    return (
      <div className="ops-shell" style={{ alignItems: 'center', justifyContent: 'center' }}>
        <div className="ops-card" style={{ textAlign: 'center' }}>
          <strong>M3tal Ops Console</strong>
          <div style={{ color: 'var(--text-secondary)', marginTop: 6 }}>Authenticating via M3tal Core...</div>
        </div>
      </div>
    );
  }

  if (authState === 'manual') {
    return (
      <div className="ops-shell" style={{ alignItems: 'center', justifyContent: 'center', padding: 16 }}>
        <form
          className="ops-modal"
          onSubmit={async (e) => {
            e.preventDefault();
            setAuthErr('');
            try {
              const info = await client.exchangeTicket(manualBase, manualTicket);
              setAuthInfo(info);
              setAuthState('ready');
              await initSessionList();
            } catch (err) {
              setAuthErr(err instanceof Error ? err.message : 'Authentication failed');
            }
          }}
        >
          <strong style={{ fontSize: 16 }}>Connect to M3tal Ops Console</strong>
          <div style={{ fontSize: 12, color: 'var(--text-secondary)' }}>
            Automatic Core ticket bootstrap was unavailable ({authErr}). Enter your Ops Console URL and a single-use bootstrap ticket from Core.
          </div>
          <input className="ops-input" value={manualBase} onChange={(e) => setManualBase(e.target.value)} placeholder="http://127.0.0.1:7685" />
          <input className="ops-input" type="password" value={manualTicket} onChange={(e) => setManualTicket(e.target.value)} placeholder="Single-use bootstrap ticket" />
          <div style={{ display: 'flex', gap: 8 }}>
            <button className="ops-btn ops-btn-primary" type="submit" style={{ flex: 1 }}>Authenticate</button>
            <button
              className="ops-btn"
              type="button"
              onClick={async () => {
                setAuthErr('');
                try {
                  const info = await client.bootstrapFromCore(manualBase);
                  setAuthInfo(info);
                  setAuthState('ready');
                  await initSessionList();
                } catch (err) {
                  setAuthErr(err instanceof Error ? err.message : 'Core retry failed');
                }
              }}
            >
              Retry Core
            </button>
          </div>
        </form>
      </div>
    );
  }

  return (
    <div className="ops-shell">
      <header className="ops-topbar">
        <div className="ops-brand">
          <TermIcon size={16} color="#3b82f6" />
          <span>OPS CONSOLE</span>
          <span className="ops-brand-badge">{authInfo?.default_backend === 'docker' ? 'DOCKER' : 'NATIVE SANDBOX'}</span>
        </div>

        <nav className="ops-nav" aria-label="Ops Console sections">
          <button type="button" className={`ops-nav-btn ${section === 'terminal' ? 'active' : ''}`} onClick={() => setSection('terminal')}>
            <TermIcon size={14} /> <span className="label-hide-sm">Terminal</span>
          </button>
          <button type="button" className={`ops-nav-btn ${section === 'workspaces' ? 'active' : ''}`} onClick={() => setSection('workspaces')}>
            <FolderOpen size={14} /> <span className="label-hide-sm">Workspaces</span>
          </button>
          <button type="button" className={`ops-nav-btn ${section === 'ssh' ? 'active' : ''}`} onClick={() => setSection('ssh')}>
            <KeyRound size={14} /> <span className="label-hide-sm">SSH</span>
          </button>
          <button type="button" className={`ops-nav-btn ${section === 'docker' ? 'active' : ''}`} onClick={() => setSection('docker')}>
            <Container size={14} /> <span className="label-hide-sm">Containers</span>
          </button>
          <button type="button" className={`ops-nav-btn ${section === 'diagnostics' ? 'active' : ''}`} onClick={() => setSection('diagnostics')}>
            <Activity size={14} /> <span className="label-hide-sm">Health</span>
          </button>
          <button type="button" className="ops-nav-btn" onClick={() => setShowPrefs(true)} title="Terminal preferences">
            <Settings size={14} />
          </button>
        </nav>
      </header>

      {errorBanner && (
        <div style={{ background: 'rgba(239,68,68,0.16)', borderBottom: '1px solid rgba(239,68,68,0.4)', color: '#fca5a5', padding: '6px 12px', fontSize: 12, display: 'flex', justifyContent: 'space-between' }}>
          <span>{errorBanner}</span>
          <button type="button" onClick={() => setErrorBanner('')} style={{ background: 'none', border: 'none', color: 'inherit', cursor: 'pointer' }}>
            <X size={13} />
          </button>
        </div>
      )}

      <main className="ops-main">
        {section === 'terminal' && (
          <>
            <div className="ops-tabbar">
              {sessions.map((s) => (
                <div
                  key={s.id}
                  className={`ops-tab ${s.id === activeSessionID ? 'active' : ''}`}
                  onClick={() => setActiveSessionID(s.id)}
                  onDoubleClick={() => openRenameModal(s)}
                  role="tab"
                  aria-selected={s.id === activeSessionID}
                >
                  <span className={`status-dot ${s.state}`} />
                  <span>{s.title}</span>
                  <button
                    type="button"
                    aria-label={`Close ${s.title}`}
                    onClick={(e) => {
                      e.stopPropagation();
                      void handleCloseSession(s.id);
                    }}
                    style={{ background: 'none', border: 'none', color: 'var(--text-muted)', cursor: 'pointer', padding: 0, display: 'inline-flex' }}
                  >
                    <X size={12} />
                  </button>
                </div>
              ))}
              <button className="ops-btn ops-btn-primary" type="button" onClick={() => setShowNewSession(true)}>
                <Plus size={13} /> New Terminal
              </button>
              {authInfo?.ssh_enabled && (
                <button
                  type="button"
                  className={`ops-btn ops-ssh-toggle-btn ${sshSidebarOpen ? 'active' : ''}`}
                  aria-expanded={sshSidebarOpen}
                  aria-controls="ops-ssh-sidebar"
                  onClick={() => setSSHSidebarOpen((prev) => !prev)}
                >
                  <PanelRight size={13} /> SSH Helper
                </button>
              )}
            </div>

            <div className="ops-terminal-layout">
              <div className="ops-terminal-stage">
                {sessions.length > 0 ? (
                  sessions.map((s) => (
                    <TerminalPane
                      key={s.id}
                      client={client}
                      session={s}
                      initialNonce={nonces[s.id]}
                      prefs={prefs}
                      isActive={s.id === activeSessionID}
                      onStatusChange={(st) => {
                        setSessions((prev) =>
                          prev.map((x) => (x.id === s.id ? { ...x, state: st as SessionSummary['state'] } : x)),
                        );
                      }}
                    />
                  ))
                ) : (
                  <div className="ops-panel" style={{ alignItems: 'center', justifyContent: 'center' }}>
                    <div className="ops-card" style={{ maxWidth: 460, textAlign: 'center' }}>
                      <TermIcon size={28} color="#3b82f6" />
                      <h3 style={{ margin: '10px 0 6px' }}>Sandboxed Operations Terminal</h3>
                      <p style={{ color: 'var(--text-secondary)', fontSize: 13 }}>
                        Default sessions run inside an isolated Bubblewrap Linux namespace with minimal read-only OS binaries, private <code>/tmp</code>, and cgroup resource limits.
                      </p>
                      <button className="ops-btn ops-btn-primary" type="button" onClick={() => void createTerminalSession({ backend: authInfo?.default_backend || 'native' })}>
                        <Plus size={14} /> Launch Sandbox Terminal
                      </button>
                    </div>
                  </div>
                )}
              </div>

              {authInfo?.ssh_enabled && (
                <SSHHelperSidebar
                  client={client}
                  isOpen={sshSidebarOpen}
                  onClose={() => setSSHSidebarOpen(false)}
                  sessions={sessions}
                  activeSessionID={activeSessionID}
                  onSelectSession={(id) => {
                    setActiveSessionID(id);
                    if (typeof window !== 'undefined' && window.innerWidth <= 720) {
                      setSSHSidebarOpen(false);
                    }
                  }}
                  onCloseSession={(id) => void handleCloseSession(id)}
                  onConnectSSH={(p) => {
                    void createTerminalSession({ title: `${p.username}@${p.host}`, backend: 'ssh', ssh_profile_id: p.id });
                    if (typeof window !== 'undefined' && window.innerWidth <= 720) {
                      setSSHSidebarOpen(false);
                    }
                  }}
                  onManageSSH={() => setSection('ssh')}
                />
              )}
            </div>
          </>
        )}

        {section === 'workspaces' && (
          <WorkspacePanel
            client={client}
            onOpenTerminalWithWorkspace={(wsID) =>
              void createTerminalSession({ title: `ws:${wsID}`, backend: 'native', workspace_ids: [wsID] })
            }
          />
        )}

        {section === 'ssh' && (
          <SSHPanel
            client={client}
            sshEnabled={Boolean(authInfo?.ssh_enabled)}
            onConnectSSH={(p: SSHProfile) =>
              void createTerminalSession({ title: `${p.username}@${p.host}`, backend: 'ssh', ssh_profile_id: p.id })
            }
          />
        )}

        {section === 'docker' && (
          <DockerPanel
            client={client}
            dockerEnabled={Boolean(authInfo?.docker_enabled)}
            lifecycleEnabled={Boolean(authInfo?.docker_lifecycle_enabled)}
            execEnabled={Boolean(authInfo?.docker_exec_enabled)}
            onExecContainer={(c: DockerContainer) =>
              void createTerminalSession({ title: `exec:${c.name}`, backend: 'docker-exec', docker_container_id: c.name })
            }
          />
        )}

        {section === 'diagnostics' && (
          <DiagnosticsPanel client={client} isAdmin={authInfo?.principal.role === 'admin'} />
        )}
      </main>

      {showNewSession && (
        <div className="ops-modal-backdrop" onClick={() => setShowNewSession(false)}>
          <form
            className="ops-modal"
            onClick={(e) => e.stopPropagation()}
            onSubmit={(e) => {
              e.preventDefault();
              void createTerminalSession({ title: newTitle.trim() || undefined, backend: newBackend });
            }}
          >
            <strong>New Terminal Session</strong>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12 }}>
              Session Title (optional)
              <input className="ops-input" placeholder="e.g. sandbox-1" value={newTitle} onChange={(e) => setNewTitle(e.target.value)} />
            </label>
            <label style={{ display: 'flex', flexDirection: 'column', gap: 4, fontSize: 12 }}>
              Execution Backend
              <select className="ops-select" value={newBackend} onChange={(e) => setNewBackend(e.target.value as 'native' | 'docker')}>
                <option value="native">Native Linux Sandbox (Bubblewrap + Namespaces)</option>
                {authInfo?.docker_terminal_enabled && <option value="docker">Optional Docker Sandbox Container</option>}
              </select>
            </label>
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button className="ops-btn" type="button" onClick={() => setShowNewSession(false)}>Cancel</button>
              <button className="ops-btn ops-btn-primary" type="submit">Start Session</button>
            </div>
          </form>
        </div>
      )}

      {renameTarget && (
        <div className="ops-modal-backdrop" onClick={() => setRenameTarget(null)}>
          <form
            className="ops-modal"
            onClick={(e) => e.stopPropagation()}
            onSubmit={(e) => {
              e.preventDefault();
              void submitRenameSession();
            }}
          >
            <strong>Rename Terminal Tab</strong>
            <input
              className="ops-input"
              value={renameInput}
              onChange={(e) => setRenameInput(e.target.value)}
              maxLength={64}
              autoFocus
            />
            <div style={{ display: 'flex', justifyContent: 'flex-end', gap: 8 }}>
              <button className="ops-btn" type="button" onClick={() => setRenameTarget(null)}>Cancel</button>
              <button className="ops-btn ops-btn-primary" type="submit">Save</button>
            </div>
          </form>
        </div>
      )}

      {showPrefs && (
        <div className="ops-modal-backdrop" onClick={() => setShowPrefs(false)}>
          <div className="ops-modal" onClick={(e) => e.stopPropagation()}>
            <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center' }}>
              <strong>Terminal Preferences</strong>
              <button className="ops-btn" type="button" onClick={() => setShowPrefs(false)}><X size={13} /></button>
            </div>
            <label style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              Font Size ({prefs.fontSize}px)
              <input type="range" min={11} max={22} value={prefs.fontSize} onChange={(e) => setPrefs({ ...prefs, fontSize: Number(e.target.value) })} />
            </label>
            <label style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              Cursor Style
              <select className="ops-select" value={prefs.cursorStyle} onChange={(e) => setPrefs({ ...prefs, cursorStyle: e.target.value as TerminalPreferences['cursorStyle'] })}>
                <option value="block">Block</option>
                <option value="underline">Underline</option>
                <option value="bar">Bar</option>
              </select>
            </label>
            <label style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              Cursor Blink
              <input type="checkbox" checked={prefs.cursorBlink} onChange={(e) => setPrefs({ ...prefs, cursorBlink: e.target.checked })} />
            </label>
            <label style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              Scrollback Lines
              <input className="ops-input" style={{ width: 90 }} type="number" min={500} max={20000} value={prefs.scrollback} onChange={(e) => setPrefs({ ...prefs, scrollback: Number(e.target.value) })} />
            </label>
            <label style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', fontSize: 13 }}>
              Mobile Key Toolbar
              <select className="ops-select" value={prefs.showMobileToolbar} onChange={(e) => setPrefs({ ...prefs, showMobileToolbar: e.target.value as TerminalPreferences['showMobileToolbar'] })}>
                <option value="auto">Auto (Touch / Narrow)</option>
                <option value="always">Always Show</option>
                <option value="off">Hidden</option>
              </select>
            </label>
            <div style={{ display: 'grid', gridTemplateColumns: '1fr 1fr 1fr', gap: 8, fontSize: 12 }}>
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                Search (Ctrl+Shift+)
                <input className="ops-input" maxLength={1} value={prefs.shortcuts?.searchKey || 'F'} onChange={(e) => setPrefs({ ...prefs, shortcuts: { ...(prefs.shortcuts || DEFAULT_PREFS.shortcuts), searchKey: e.target.value.toUpperCase() } })} />
              </label>
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                Copy (Ctrl+Shift+)
                <input className="ops-input" maxLength={1} value={prefs.shortcuts?.copyKey || 'C'} onChange={(e) => setPrefs({ ...prefs, shortcuts: { ...(prefs.shortcuts || DEFAULT_PREFS.shortcuts), copyKey: e.target.value.toUpperCase() } })} />
              </label>
              <label style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                Paste (Ctrl+Shift+)
                <input className="ops-input" maxLength={1} value={prefs.shortcuts?.pasteKey || 'V'} onChange={(e) => setPrefs({ ...prefs, shortcuts: { ...(prefs.shortcuts || DEFAULT_PREFS.shortcuts), pasteKey: e.target.value.toUpperCase() } })} />
              </label>
            </div>
          </div>
        </div>
      )}
    </div>
  );
};
