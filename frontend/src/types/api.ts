export interface SecuritySettings {
  idleMinutes: number;
  maxHours: number;
  warningMinutes: number;
  graceMinutes: number;
  autoReconnect: boolean;
}

export interface AuthIdentity {
  id?: string;
  userId?: string;
  username: string;
  displayName?: string;
  role: 'admin' | 'operator';
  platformAdmin?: boolean;
  expiresAt?: string;
  absoluteExpiresAt?: string;
  securitySettings?: Partial<SecuritySettings>;
}

export interface Organization {
  id: string;
  name: string;
  state?: 'active' | 'disabled' | 'suspended' | 'trashed' | string;
  active?: boolean;
  departmentCount?: number;
  memberCount?: number;
  gatewayCount?: number;
  deletedAt?: string;
}

export interface Department {
  id: string;
  effectiveActive?: boolean;
  schoolId?: string;
  organizationId?: string;
  name: string;
  parentId?: string | null;
  state?: 'active' | 'suspended' | 'disabled' | 'trashed' | string;
  deletedAt?: string;
}

export interface Gateway {
  gatewayId: string;
  name?: string;
  hostname?: string;
  organizationId?: string;
  schoolId?: string;
  schoolName?: string;
  canteenId?: string;
  departmentId?: string;
  canteenName?: string;
  status?: 'online' | 'offline' | string;
  connected?: boolean;
  meshPending?: boolean;
  canScan?: boolean;
  lanIp?: string;
  reportedLanCidr?: string;
  allowedNetworks?: string[];
  uptimeSeconds?: number;
  cpuPercent?: number;
  memoryTotalBytes?: number;
  memoryUsedBytes?: number;
  agentVersion?: string;
  appVersion?: string;
  terminalVersion?: string;
  version?: string;
}

export interface DeviceService {
  kind?: string;
  protocol?: string;
  port?: number;
  status?: string;
  httpTitle?: string;
  httpServer?: string;
  redirectLocation?: string;
  sshBanner?: string;
  httpsCertSubject?: string;
}

export interface DeviceDiscoveryEvent {
  type: string;
  oldValue?: string;
  newValue?: string;
  occurredAt?: string;
}

export interface Device {
  id: string;
  gatewayId: string;
  name?: string;
  type?: string;
  status?: 'online' | 'offline' | string;
  isFixed?: boolean;
  currentIp?: string;
  mac?: string;
  webEnabled?: boolean;
  webProtocol?: 'http' | 'https' | string;
  webPort?: number;
  webDiscoveredOnline?: boolean;
  sshEnabled?: boolean;
  sshPort?: number;
  sshDiscoveredOnline?: boolean;
  httpTitle?: string;
  httpServer?: string;
  redirectLocation?: string;
  sshBanner?: string;
  httpsCertSubject?: string;
  lastSeenAt?: string;
  discoveredServices?: DeviceService[];
  discoveryEvents?: DeviceDiscoveryEvent[];
}

export interface SSHIdentity {
  id: string;
  name: string;
  username: string;
  authType: 'password' | 'private_key';
  state?: string;
}

export interface SSHSettings {
  configured?: boolean;
  port?: number;
  mode?: 'direct' | 'identity';
  identity?: { id: string; name?: string } | null;
  username?: string;
}

export interface HostTrustInfo {
  state?: 'trusted' | 'untrusted' | 'changed' | string;
  target?: string;
  algorithm?: string;
  fingerprint?: string;
  oldFingerprint?: string;
  publicKey?: string;
  canConfirm?: boolean;
}

export interface ScanTask {
  id: string;
  gatewayId?: string;
  status: 'queued' | 'running' | 'completed' | 'failed' | string;
  ports?: number[];
  hostsFound?: number;
  servicesFound?: number;
  createdAt?: string;
  startedAt?: string;
  submittedAt?: string;
  finishedAt?: string;
}

export interface ScanResultHost {
  ip: string;
  mac?: string;
  reachable?: boolean;
  services?: DeviceService[];
}

export interface ScanResults {
  gatewayId?: string;
  status?: string;
  hostsFound?: number;
  servicesFound?: number;
  startedAt?: string;
  finishedAt?: string;
  hosts?: ScanResultHost[];
}

export interface AuditRecord {
  username?: string;
  userId?: string;
  canteenName?: string;
  gatewayId?: string;
  sessionId?: string;
  targetHost?: string;
  targetPort?: number;
  action?: string;
  type?: string;
  outcome?: string;
  result?: string;
  startedAt?: string;
  createdAt?: string;
  endedAt?: string;
}

export interface RolePermission {
  action: string;
  scope: string;
}

export interface OrgRole {
  id: string;
  name: string;
  systemKey?: 'org_admin' | 'operator' | 'readonly' | string;
  state?: string;
  defaultScope?: string;
  scopeOverrides?: string[];
  permissions?: RolePermission[];
}

export interface OrgMember {
  userId: string;
  username?: string;
  displayName?: string;
  user?: { id?: string; username?: string; displayName?: string };
  departmentId?: string | null;
  departmentName?: string;
  accessDepartmentIds?: string[] | null;
  roles?: Array<OrgRole | string>;
  roleIds?: string[];
  state?: string;
}

export interface PlatformAdmin {
  id?: string;
  userId?: string;
  username: string;
  displayName?: string;
  state?: string;
  disabled?: boolean;
  isProtected?: boolean;
}

export interface TrashItem {
  id?: string;
  gatewayId?: string;
  kind?: 'department' | 'gateway' | 'organization' | string;
  name?: string;
  deletedAt?: string;
}

export interface TerminalUpdateFile {
  path: string;
  sha256: string;
  mode?: number;
}

export interface TerminalUpdateManifest {
  profile?: 'agent' | string;
  version: string;
  arch?: string;
  minVersion?: string;
  notes?: string;
  requiresReboot?: boolean;
  files?: TerminalUpdateFile[];
}

export interface TerminalUpdateRelease {
  id: string;
  published?: boolean;
  packageSize?: number;
  packageSha256?: string;
  signatureVerified?: boolean;
  uploadedAt?: string;
  manifest: TerminalUpdateManifest;
}

export interface GatewayTerminalInfo {
  terminalVersion?: string;
  version?: string;
  agentVersion?: string;
  browserProcessRunning?: boolean;
}

export interface GatewayTerminalUpdateStatus {
  status?: string;
  available?: boolean;
  availableVersion?: string;
  message?: string;
  currentVersion?: string;
  browserRunning?: boolean;
}

export interface AgentUpdateStatus {
  id?: string;
  version?: string;
  latest?: string;
  available?: boolean;
  supported?: boolean;
  result?: 'installed' | 'rolled-back' | 'failed' | 'running' | string;
  message?: string;
}

export interface HeadscaleStatus {
  configured: boolean;
  connected: boolean;
  version?: string;
  compatibility?: 'below_minimum' | string;
  managementVersion?: string;
  storage?: { available: number; total: number };
}

export interface HeadscaleNode {
  id: number | string;
  orphanToken?: string;
  name?: string;
  givenName?: string;
  gatewayName?: string;
  ipAddresses?: string[];
  preferredRelay?: string;
  online: boolean;
  connection?: 'self' | 'direct' | 'derp' | 'peer' | 'idle' | 'unrelated' | 'unavailable' | string;
  lastSeen?: string;
}

export interface MeshConnection {
  gatewayId: string;
  address?: string;
  site?: number;
  network?: string;
  port?: number;
  udp?: boolean;
  expiresAt?: string;
}

export interface HeadscaleClientSubnet {
  prefix: string;
  approved: boolean;
  serving: boolean;
  reason?: string;
}

export interface HeadscaleClient {
  id: string;
  nodeId?: number | string;
  name?: string;
  username: string;
  system?: boolean;
  state: 'pending' | 'issued' | 'registered' | 'revoked' | 'rejected' | 'cancelled' | string;
  ownerActive?: boolean;
  createdAt?: string;
  connectionsAvailable?: boolean;
  connections?: MeshConnection[];
  subnets?: HeadscaleClientSubnet[];
}

export interface EffectiveScope {
  clientId: string;
  scope: 'mesh' | 'provider' | 'subnet' | 'all' | string;
  providerId?: string;
  prefix?: string;
  expiresAt?: string;
}

export interface HeadscaleClientsResponse {
  clients: HeadscaleClient[];
  headscaleUrl?: string;
  routeError?: unknown;
  effectiveScopes?: EffectiveScope[];
}

export interface ClientGrant {
  clientId: string;
  scope?: 'all' | 'mesh' | 'subnet' | string;
  providerId?: string;
  prefix?: string;
  gatewayId?: string;
  port?: number;
  expiresAt?: string;
}

export interface PolicyStatus {
  lastError?: string;
  pendingSha256?: string;
}

export interface LanGrant {
  clientId: string;
  deviceId: string;
  serviceKind: 'web' | 'ssh' | 'tcp' | 'udp' | string;
  scope?: string;
  gatewayId?: string;
  viaAddress?: string;
  webProtocol?: 'http' | 'https' | string;
  targetIp: string;
  targetPort: number;
  routeReady?: boolean;
  expiresAt?: string;
}

export interface DerpRegion {
  id: number;
  name: string;
  host: string;
  derpPort: number;
  stunPort: number;
}

export interface DerpState {
  enabled: boolean;
  revision: unknown;
  builtin?: DerpRegion;
  active?: DerpRegion[];
  inactive?: DerpRegion[];
  checkedId?: number;
}

export interface MyRoleSummary {
  platformAdmin?: boolean;
  roles?: Array<{ id?: string; name?: string; systemKey?: string }>;
  permissionGrants?: RolePermission[];
  departmentId?: string;
  accessDepartmentIds?: string[] | null;
}

export interface DeviceShareItem {
  id: string;
  name?: string;
  client?: string;
  subnet?: string;
  gateway?: string;
  target?: string;
  webPort?: number;
  webTls?: boolean;
  sshPort?: number;
  creator?: string;
  note?: string;
  created?: string;
  lastUsed?: string;
  activeConnections?: number;
  expires?: string;
}

export interface DeviceShareEvent {
  id?: string;
  name?: string;
  action?: string;
  at?: string;
}

export interface DeviceShareCreateResponse {
  id: string;
  expires?: string;
  url?: string;
  jump?: string;
  target?: string;
  password?: string;
  fingerprint?: string;
}

export interface SftpEntry {
  name: string;
  isDir: boolean;
  size: number;
  mode: string;
  modTime: string;
}
