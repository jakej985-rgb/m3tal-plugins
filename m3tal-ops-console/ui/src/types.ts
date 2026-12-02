export type NavSection = 'terminal' | 'workspaces' | 'ssh' | 'docker' | 'diagnostics';

export interface TerminalPreferences {
  fontSize: number;
  fontFamily: string;
  cursorStyle: 'block' | 'underline' | 'bar';
  cursorBlink: boolean;
  scrollback: number;
  showMobileToolbar: 'auto' | 'always' | 'off';
  shortcuts: {
    searchKey: string;
    copyKey: string;
    pasteKey: string;
  };
}

export const DEFAULT_PREFS: TerminalPreferences = {
  fontSize: 14,
  fontFamily: '"JetBrains Mono", "Fira Code", ui-monospace, SFMono-Regular, Menlo, monospace',
  cursorStyle: 'block',
  cursorBlink: true,
  scrollback: 5000,
  showMobileToolbar: 'auto',
  shortcuts: {
    searchKey: 'F',
    copyKey: 'C',
    pasteKey: 'V',
  },
};

export interface Principal {
  subject: string;
  role: 'viewer' | 'operator' | 'admin';
  capabilities: string[];
  session_id: string;
}

export interface AuthContextInfo {
  principal: Principal;
  default_backend: 'native' | 'docker';
  ssh_enabled: boolean;
  docker_enabled: boolean;
  docker_terminal_enabled: boolean;
  docker_lifecycle_enabled: boolean;
  docker_exec_enabled: boolean;
  workspaces_count: number;
}

export interface SessionSummary {
  id: string;
  title: string;
  backend: string;
  target?: string;
  owner_subject: string;
  state: 'created' | 'running' | 'detached' | 'closed' | 'expired' | 'revoked';
  cols: number;
  rows: number;
  created_at: string;
  last_active_at: string;
  expires_at: string;
  exit_code?: number;
}

export interface WorkspaceProfile {
  id: string;
  name: string;
  root_path: string;
  mode: 'ro' | 'rw';
  enabled: boolean;
}

export interface FileEntry {
  name: string;
  path: string;
  is_dir: boolean;
  size: number;
  mode: string;
  mod_time: string;
}

export interface WorkspaceListResult {
  profile_id: string;
  mode: 'ro' | 'rw';
  current_path: string;
  breadcrumbs: string[] | null;
  total: number;
  entries: FileEntry[];
}

export interface SSHProfile {
  id: string;
  name: string;
  host: string;
  port: number;
  username: string;
  auth_mode: 'key' | 'agent';
  key_id?: string;
  enabled: boolean;
}

export interface SSHKeyMeta {
  id: string;
  name: string;
  algorithm: string;
  fingerprint: string;
  public_key: string;
  created_at: string;
  rotated_at?: string;
  revoked: boolean;
}

export interface KnownHostEntry {
  host_port: string;
  algorithm: string;
  fingerprint: string;
  approved_by: string;
  approved_at: string;
}

export interface DockerContainer {
  id: string;
  short_id: string;
  name: string;
  image: string;
  state: string;
  status: string;
  compose_project?: string;
  compose_service?: string;
}

export interface BackendStatus {
  name: string;
  available: boolean;
  enabled: boolean;
  details?: string;
  warnings?: string[];
  errors?: string[];
}

export interface HealthReport {
  status: string;
  version: string;
  listen_addr: string;
  default_backend: string;
  active_sessions: number;
  workspaces_count: number;
  ssh_enabled: boolean;
  docker_enabled: boolean;
  capabilities: {
    bubblewrap_available: boolean;
    bubblewrap_version?: string;
    user_namespaces: boolean;
    cgroups_v2: boolean;
    systemd_run_available: boolean;
    seccomp_supported: boolean;
    docker_available: boolean;
    backends: BackendStatus[];
  };
}

export interface AuditEvent {
  timestamp: string;
  event_id: string;
  category: string;
  action: string;
  actor: string;
  source_ip?: string;
  target?: string;
  outcome: string;
  reason?: string;
}
