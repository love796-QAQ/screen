export const SCOPE_LABELS: Record<string, string> = {
  self_department: '本部门',
  subtree: '本部门及下级部门',
  organization: '整个组织',
};

export const SCOPE_CHOICES = ['self_department', 'subtree', 'organization'] as const;

export const STATE_LABELS: Record<string, string> = {
  active: '正常',
  disabled: '已禁用',
  suspended: '已暂停',
  trashed: '已删除',
};

export const ROLE_LABELS: Record<string, string> = {
  org_admin: '组织管理员',
  operator: '运维人员',
  readonly: '只读人员',
};

export interface PermissionGroup {
  id: string;
  label: string;
  actions: Array<{ key: string; label: string }>;
}

export const PERMISSION_GROUPS: PermissionGroup[] = [
  {
    id: 'org',
    label: '组织与部门',
    actions: [
      { key: 'organization.read', label: '查看组织' },
      { key: 'organization.manage', label: '管理组织与部门' },
      { key: 'department.read', label: '查看部门' },
    ],
  },
  {
    id: 'gateway',
    label: '网关与设备',
    actions: [
      { key: 'gateway.read', label: '查看网关' },
      { key: 'gateway.scan', label: '局域网扫描' },
      { key: 'gateway.diagnose', label: '网络诊断' },
      { key: 'gateway.ssh', label: '网关 SSH' },
      { key: 'gateway.headscale_tcp', label: '组网访问网关 TCP' },
      { key: 'gateway.settings.manage', label: '网关设置管理' },
      { key: 'device.read', label: '查看设备' },
      { key: 'device.headscale_tcp', label: '组网访问设备 TCP' },
      { key: 'device.settings.manage', label: '设备设置管理' },
    ],
  },
  {
    id: 'terminal',
    label: '大屏终端',
    actions: [
      { key: 'terminal.read', label: '查看大屏终端' },
      { key: 'terminal.manage', label: '管理大屏终端' },
      { key: 'terminal.input', label: '大屏终端输入' },
    ],
  },
  {
    id: 'remote',
    label: '远程访问',
    actions: [
      { key: 'web_request', label: '打开 Web 服务' },
      { key: 'ssh_terminal', label: 'SSH 终端连接' },
    ],
  },
  {
    id: 'sftp',
    label: '文件管理 (SFTP)',
    actions: [
      { key: 'sftp_list', label: '浏览目录' },
      { key: 'sftp_upload', label: '上传文件' },
      { key: 'sftp_download', label: '下载单文件' },
      { key: 'sftp_download_zip', label: '批量打包下载' },
      { key: 'sftp_mkdir', label: '新建目录' },
      { key: 'sftp_remove', label: '删除文件/目录' },
      { key: 'sftp_rename', label: '重命名' },
    ],
  },
  {
    id: 'ssh_audit',
    label: 'SSH 身份与审计',
    actions: [
      { key: 'ssh.identity.read', label: '查看 SSH 身份' },
      { key: 'ssh.identity.manage', label: '管理 SSH 身份' },
      { key: 'ssh.hosttrust.manage', label: '管理主机信任' },
      { key: 'audit.read', label: '查看操作审计' },
    ],
  },
];

export const ALL_PERMISSION_ACTIONS = PERMISSION_GROUPS.flatMap((g) => g.actions.map((a) => a.key));

export const PERMISSION_ACTION_LABELS: Record<string, string> = Object.fromEntries(
  PERMISSION_GROUPS.flatMap((g) => g.actions.map((a) => [a.key, a.label])),
);

export const ROLE_PRESETS: Record<'operator' | 'readonly', string[]> = {
  operator: [
    'organization.read',
    'department.read',
    'gateway.read',
    'gateway.scan',
    'gateway.diagnose',
    'gateway.ssh',
    'device.read',
    'web_request',
    'ssh_terminal',
    'sftp_list',
    'sftp_download',
    'sftp_download_zip',
    'sftp_upload',
    'audit.read',
  ],
  readonly: [
    'organization.read',
    'department.read',
    'gateway.read',
    'device.read',
    'audit.read',
  ],
};

export const ACTION_LABELS: Record<string, string> = {
  device_web_settings_save: '保存设备 Web 设置',
  session_close: '关闭会话',
  session_expire: '会话过期',
  session_create: '创建会话',
  session_created: '创建会话',
  gateway_self_ssh_create: '连接网关 SSH',
  temporary_session_create: '创建临时访问',
  web_request: '访问 Web 服务',
  ssh_terminal: 'SSH 终端',
  sftp_list: '浏览目录',
  sftp_download: '下载文件',
  sftp_upload: '上传文件',
  sftp_download_zip: '批量下载 ZIP',
  sftp_mkdir: '新建目录',
  sftp_remove: '删除文件',
  sftp_rename: '重命名文件',
  network_diagnostic: '网络诊断',
  gateway_bind: '绑定网关',
  device_metadata_update: '更新设备信息',
  device_fixed_add: '添加固定设备',
  device_ssh_settings_save: '保存设备 SSH 设置',
  gateway_ssh_settings_save: '保存网关 SSH 设置',
  ssh_identity_create: '新建 SSH 身份',
  ssh_identity_update: '更新 SSH 身份',
  ssh_identity_delete: '删除 SSH 身份',
  user_create: '新建账号',
  user_update: '更新账号',
  permissions_update: '更新权限',
  scan: '局域网扫描',
  discovered: '发现设备',
  ip_changed: 'IP 变更',
  online: '设备上线',
  offline: '设备离线',
};

const RESULT_TOKEN_LABELS: Record<string, string> = {
  success: '成功',
  completed: '已完成',
  failed: '失败',
  denied: '已拒绝',
  device_fixed: '已固定设备',
  device_unfixed: '已移出固定',
  fixed_device_created: '已新建固定设备',
  session_closed: '会话已关闭',
  session_created: '会话已创建',
  sftp_list: '已浏览目录',
  sftp_upload: '已上传',
  sftp_download: '已下载',
  sftp_download_zip: '已打包下载',
  sftp_remove: '已删除',
  sftp_mkdir: '已新建目录',
  sftp_rename: '已重命名',
  scan: '已扫描',
  bound: '已绑定',
};

export function actionLabel(action?: string): string {
  if (!action) return '—';
  return ACTION_LABELS[action] || action;
}

export function auditResultLabel(value?: string): string {
  if (!value) return '—';
  return value
    .split(':')
    .map((part) => RESULT_TOKEN_LABELS[part] || part)
    .join(' · ');
}

export const DISCOVERY_EVENT_LABELS: Record<string, string> = {
  discovered: '首次发现',
  ip_changed: 'IP 变更',
  online: '上线',
  offline: '离线',
  web_service_online: 'Web 服务上线',
  ssh_service_online: 'SSH 服务上线',
  web_service_offline: 'Web 服务离线',
  ssh_service_offline: 'SSH 服务离线',
};

export const CLIENT_STATE_LABELS: Record<string, string> = {
  pending: '待审批',
  issued: '待登记',
  registered: '已入网',
  revoked: '已撤销',
  cleanup_required: '待清理',
  rejected: '已驳回',
  cancelled: '已取消',
};

export const CLIENT_ACTION_LABELS: Record<string, string> = {
  approve: '批准入网',
  reject: '驳回',
  revoke: '撤销入网',
  cancel: '取消申请',
};

export const NODE_CONNECTION_LABELS: Record<string, { label: string; tone: 'good' | 'via' | 'waiting' | 'muted' }> = {
  self: { label: '本机', tone: 'muted' },
  direct: { label: '直连', tone: 'good' },
  derp: { label: 'DERP 中继', tone: 'via' },
  peer: { label: '节点中继', tone: 'via' },
  idle: { label: '空闲', tone: 'muted' },
  unrelated: { label: '无访问关系', tone: 'muted' },
  unavailable: { label: '获取失败', tone: 'waiting' },
};

export const SERVICE_KIND_LABELS: Record<string, string> = {
  web: 'Web',
  ssh: 'SSH',
  tcp: '其他 TCP',
  udp: '其他 UDP',
};
