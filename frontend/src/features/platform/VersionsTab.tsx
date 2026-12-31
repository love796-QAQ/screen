import * as React from 'react';
import { Eye, Package, Search, Trash2, Upload } from 'lucide-react';
import { useToast } from '@/context/ToastContext';
import { useConfirm } from '@/context/ConfirmContext';
import { apiJSON, apiRequest, getErrorMessage, unwrapList } from '@/lib/api';
import { formatBytes, formatDateTime } from '@/lib/time';
import type { TerminalUpdateRelease } from '@/types/api';
import { Badge, Card, EmptyState } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Dialog } from '@/components/ui/Dialog';
import { Input, Select } from '@/components/ui/FormControls';

const MAX_UPLOAD_BYTES = 256 * 1024 * 1024;

export function VersionsTab() {
  const toast = useToast();
  const confirm = useConfirm();

  const [releases, setReleases] = React.useState<TerminalUpdateRelease[]>([]);
  const [loading, setLoading] = React.useState(false);
  const [search, setSearch] = React.useState('');
  const [archFilter, setArchFilter] = React.useState('');
  const [statusFilter, setStatusFilter] = React.useState('');
  const [detail, setDetail] = React.useState<TerminalUpdateRelease | null>(null);
  const [uploadOpen, setUploadOpen] = React.useState(false);
  const [uploadFile, setUploadFile] = React.useState<File | null>(null);
  const [uploading, setUploading] = React.useState(false);

  const load = React.useCallback(async () => {
    setLoading(true);
    try {
      const res = await apiJSON<TerminalUpdateRelease[] | { items?: TerminalUpdateRelease[] }>(
        '/api/v1/admin/terminal-updates',
      );
      setReleases(unwrapList(res));
    } catch (err) {
      toast.error(getErrorMessage(err, '加载版本列表失败'));
    } finally {
      setLoading(false);
    }
  }, [toast]);

  React.useEffect(() => {
    void load();
  }, [load]);

  const arches = React.useMemo(
    () => [...new Set(releases.map((r) => r.manifest?.arch).filter((x): x is string => Boolean(x)))],
    [releases],
  );

  const filtered = React.useMemo(() => {
    const q = search.trim().toLowerCase();
    return releases.filter((r) => {
      if (archFilter && r.manifest?.arch !== archFilter) return false;
      if (statusFilter === 'published' && !r.published) return false;
      if (statusFilter === 'draft' && r.published) return false;
      if (q) {
        const hay = `${r.manifest?.version || ''} ${r.manifest?.notes || ''}`.toLowerCase();
        if (!hay.includes(q)) return false;
      }
      return true;
    });
  }, [releases, search, archFilter, statusFilter]);

  const publishedCount = releases.filter((r) => r.published).length;

  const handleAction = async (r: TerminalUpdateRelease, action: 'publish' | 'withdraw' | 'delete') => {
    const label = action === 'publish' ? '发布' : action === 'withdraw' ? '撤回' : '删除';
    const ok = await confirm({
      title: `${label}版本`,
      message: `确定${label}版本 v${r.manifest?.version || r.id}？`,
      confirmLabel: `确认${label}`,
      danger: action === 'delete',
    });
    if (!ok) return;
    try {
      if (action === 'delete') {
        await apiJSON(`/api/v1/admin/terminal-updates/${encodeURIComponent(r.id)}`, { method: 'DELETE' });
      } else {
        await apiJSON(`/api/v1/admin/terminal-updates/${encodeURIComponent(r.id)}/${action}`, {
          method: 'POST',
          json: {},
        });
      }
      toast.success(`版本已${label}`);
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, `${label}失败`));
    }
  };

  const closeUpload = () => {
    setUploadFile(null);
    setUploadOpen(false);
  };

  const handleUpload = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!uploadFile || uploading) return;
    if (uploadFile.size > MAX_UPLOAD_BYTES) {
      toast.error('升级包大小不能超过 256 MB');
      return;
    }
    setUploading(true);
    try {
      await apiRequest('/api/v1/admin/terminal-updates', {
        method: 'POST',
        headers: { 'Content-Type': 'application/gzip' },
        body: uploadFile,
      });
      toast.success('升级包上传成功');
      closeUpload();
      await load();
    } catch (err) {
      toast.error(getErrorMessage(err, '上传升级包失败'));
    } finally {
      setUploading(false);
    }
  };

  return (
    <div className="space-y-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
        <div className="flex items-center gap-2 text-xs">
          <Badge tone="success">已发布 {publishedCount}</Badge>
          <Badge tone="neutral">未发布 {releases.length - publishedCount}</Badge>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <div className="relative flex-1 sm:w-52">
            <Search className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-[var(--text-muted)]" />
            <Input
              value={search}
              onChange={(e) => setSearch(e.target.value)}
              placeholder="搜索版本或说明…"
              className="h-8 pl-8 text-xs"
            />
          </div>
          <Select value={archFilter} onChange={(e) => setArchFilter(e.target.value)} wrapperClassName="w-28" className="h-8 rounded-lg px-2.5 text-xs">
            <option value="">全部架构</option>
            {arches.map((a) => (
              <option key={a} value={a}>
                {a}
              </option>
            ))}
          </Select>
          <Select value={statusFilter} onChange={(e) => setStatusFilter(e.target.value)} wrapperClassName="w-28" className="h-8 rounded-lg px-2.5 text-xs">
            <option value="">全部状态</option>
            <option value="published">已发布</option>
            <option value="draft">未发布</option>
          </Select>
          <Button size="sm" variant="primary" onClick={() => setUploadOpen(true)}>
            <Upload className="h-3.5 w-3.5" />
            上传升级包
          </Button>
        </div>
      </div>

      {filtered.length === 0 ? (
        <Card>
          <EmptyState icon={<Package className="h-5 w-5" />} title={loading ? '正在加载版本…' : '暂无升级包'} />
        </Card>
      ) : (
        <div className="grid grid-cols-1 gap-3 md:grid-cols-2 xl:grid-cols-3">
          {filtered.map((r) => (
            <Card key={r.id} className="flex flex-col justify-between p-4 gap-3">
              <div className="space-y-2">
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="tabular-mono text-sm font-semibold text-[var(--text-primary)]">
                        v{r.manifest?.version}
                      </span>
                      <Badge tone={r.manifest?.profile === 'agent' ? 'purple' : 'info'}>
                        {r.manifest?.profile === 'agent' ? '网关 Agent' : '大屏应用'}
                      </Badge>
                    </div>
                    <div className="mt-1 flex flex-wrap gap-2 text-[11px] text-[var(--text-muted)] tabular-mono">
                      <span>{r.manifest?.arch || '—'}</span>
                      <span>{formatBytes(r.packageSize)}</span>
                      {r.signatureVerified && <span className="text-emerald-600 dark:text-emerald-400">签名已校验</span>}
                    </div>
                  </div>
                  <Badge tone={r.published ? 'success' : 'neutral'}>{r.published ? '已发布' : '未发布'}</Badge>
                </div>
                {r.manifest?.notes && <p className="text-xs text-[var(--text-secondary)] line-clamp-2">{r.manifest.notes}</p>}
                <div className="text-[11px] text-[var(--text-muted)] tabular-mono">{formatDateTime(r.uploadedAt)}</div>
              </div>
              <div className="flex items-center justify-end gap-1.5 border-t border-[var(--border-subtle)] pt-3">
                <Button size="xs" variant="ghost" onClick={() => setDetail(r)}>
                  <Eye className="h-3 w-3" />
                  详情
                </Button>
                {r.published ? (
                  <Button size="xs" variant="secondary" onClick={() => void handleAction(r, 'withdraw')}>
                    撤回
                  </Button>
                ) : (
                  <>
                    <Button size="xs" variant="primary" onClick={() => void handleAction(r, 'publish')}>
                      发布
                    </Button>
                    <Button size="xs" variant="danger-ghost" onClick={() => void handleAction(r, 'delete')}>
                      <Trash2 className="h-3 w-3" />
                      删除
                    </Button>
                  </>
                )}
              </div>
            </Card>
          ))}
        </div>
      )}

      {/* Detail Dialog */}
      <Dialog
        open={Boolean(detail)}
        onClose={() => setDetail(null)}
        size="lg"
        title={detail ? `版本详情 · v${detail.manifest?.version}` : ''}
      >
        {detail && (
          <div className="space-y-4 text-xs">
            <div className="divide-y divide-[var(--border-subtle)] rounded-xl border border-[var(--border-subtle)]">
              {[
                ['类型', detail.manifest?.profile === 'agent' ? '网关 Agent' : '大屏应用'],
                ['架构', detail.manifest?.arch || '—'],
                ['最低兼容版本', detail.manifest?.minVersion || '—'],
                ['需要重启', detail.manifest?.requiresReboot ? '是' : '否'],
                ['包大小', formatBytes(detail.packageSize)],
                ['SHA256', detail.packageSha256 || '—'],
                ['上传时间', formatDateTime(detail.uploadedAt)],
              ].map(([k, v]) => (
                <div key={k} className="flex items-start justify-between gap-4 px-3.5 py-2.5">
                  <span className="shrink-0 text-[var(--text-muted)]">{k}</span>
                  <span className="tabular-mono text-right break-all text-[var(--text-primary)]">{v}</span>
                </div>
              ))}
            </div>
            {detail.manifest?.files && detail.manifest.files.length > 0 && (
              <div className="space-y-1.5">
                <div className="font-semibold text-[var(--text-secondary)]">文件清单 ({detail.manifest.files.length})</div>
                <div className="max-h-60 overflow-auto rounded-xl border border-[var(--border-subtle)] divide-y divide-[var(--border-subtle)]">
                  {detail.manifest.files.map((f) => (
                    <div key={f.path} className="px-3 py-2 space-y-0.5 tabular-mono text-[11px]">
                      <div className="flex items-center justify-between gap-2">
                        <span className="font-medium break-all">{f.path}</span>
                        {f.mode !== undefined && <span className="text-[var(--text-muted)]">{f.mode.toString(8)}</span>}
                      </div>
                      <div className="text-[10px] text-[var(--text-muted)] break-all">{f.sha256}</div>
                    </div>
                  ))}
                </div>
              </div>
            )}
          </div>
        )}
      </Dialog>

      {/* Upload Dialog */}
      <Dialog
        open={uploadOpen}
        onClose={closeUpload}
        dismissible={!uploading}
        size="sm"
        title="上传升级包"
        description="支持 .tar.gz / .tgz 格式，单包最大 256 MB。"
        footer={
          <>
            <Button variant="secondary" disabled={uploading} onClick={closeUpload}>
              取消
            </Button>
            <Button variant="primary" loading={uploading} disabled={!uploadFile} type="submit" form="uploadReleaseForm">
              {uploading ? '正在上传…' : '开始上传'}
            </Button>
          </>
        }
      >
        <form id="uploadReleaseForm" onSubmit={handleUpload} className="space-y-3">
          <label
            className={`group relative flex flex-col items-center justify-center gap-2.5 rounded-2xl border border-dashed border-[var(--border-strong)] bg-[var(--bg-surface-subtle)]/40 px-4 py-7 text-center transition-colors has-[:focus-visible]:border-[var(--accent-brand)] has-[:focus-visible]:ring-2 has-[:focus-visible]:ring-[var(--accent-brand)]/25 ${
              uploading ? 'cursor-not-allowed opacity-55' : 'cursor-pointer hover:border-[var(--text-muted)] hover:bg-[var(--bg-hover)]'
            }`}
          >
            <input
              type="file"
              aria-label="选择升级包文件"
              accept=".tar.gz,.tgz,application/gzip"
              disabled={uploading}
              onChange={(e) => setUploadFile(e.target.files?.[0] || null)}
              className="absolute inset-0 h-full w-full cursor-pointer opacity-0 disabled:cursor-not-allowed"
            />
            <span className="flex h-10 w-10 items-center justify-center rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface)] text-[var(--text-secondary)] shadow-[0_1px_2px_rgba(0,0,0,0.03)]">
              <Upload className="h-4.5 w-4.5" />
            </span>
            <span className="inline-flex h-8 items-center rounded-lg bg-[#111113] px-3.5 text-xs font-medium text-white transition-colors group-hover:bg-[#27272a] dark:bg-[#f5f5f7] dark:text-[#09090b] dark:group-hover:bg-white">
              选择升级包文件
            </span>
            <span className="text-[11px] text-[var(--text-muted)]">
              可拖入 .tar.gz / .tgz，单包最大 256 MB
            </span>
          </label>
          {uploadFile && (
            <div className="flex items-center gap-2 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 px-3 py-2 text-xs text-[var(--text-primary)]">
              <Package className="h-3.5 w-3.5 shrink-0 text-[var(--text-muted)]" />
              <span className="min-w-0 truncate tabular-mono">{uploadFile.name}</span>
              <span className="shrink-0 tabular-mono text-[11px] text-[var(--text-muted)]">
                ({formatBytes(uploadFile.size)})
              </span>
            </div>
          )}
        </form>
      </Dialog>
    </div>
  );
}
