import * as React from 'react';
import { Shield } from 'lucide-react';
import { auth } from '@/lib/auth';
import { apiJSON, getErrorMessage } from '@/lib/api';
import { useToast } from '@/context/ToastContext';
import type { SecuritySettings } from '@/types/api';
import { Card } from '@/components/ui/Primitives';
import { Button } from '@/components/ui/Button';
import { Field, Select, Switch } from '@/components/ui/FormControls';

export function SecurityTab() {
  const toast = useToast();
  const [form, setForm] = React.useState<SecuritySettings>({
    idleMinutes: 60,
    maxHours: 12,
    warningMinutes: 5,
    graceMinutes: 5,
    autoReconnect: true,
  });
  const [loading, setLoading] = React.useState(false);
  const [saving, setSaving] = React.useState(false);

  React.useEffect(() => {
    setLoading(true);
    apiJSON<SecuritySettings>('/api/v1/admin/security-settings')
      .then((res) => {
        if (res) {
          setForm({
            idleMinutes: res.idleMinutes || 60,
            maxHours: res.maxHours || 12,
            warningMinutes: res.warningMinutes || 5,
            graceMinutes: res.graceMinutes || 5,
            autoReconnect: res.autoReconnect !== false,
          });
        }
      })
      .catch((err) => toast.error(getErrorMessage(err, '读取安全设置失败')))
      .finally(() => setLoading(false));
  }, [toast]);

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault();
    setSaving(true);
    try {
      await apiJSON('/api/v1/admin/security-settings', { method: 'PUT', json: form });
      await auth.activity(true);
      toast.success('安全设置已保存并立即生效');
    } catch (err) {
      toast.error(getErrorMessage(err, '保存安全设置失败'));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Card className="max-w-2xl p-5 sm:p-6">
      <div className="mb-5 flex items-center gap-2.5">
        <div className="flex h-9 w-9 items-center justify-center rounded-lg bg-blue-50 text-blue-600 dark:bg-blue-500/15 dark:text-blue-400">
          <Shield className="h-4.5 w-4.5" />
        </div>
        <div>
          <h3 className="text-sm font-semibold text-[var(--text-primary)]">会话安全与重连策略</h3>
          <p className="text-xs text-[var(--text-muted)]">全局控制登录会话超时、到期提醒及远程终端自动重连行为</p>
        </div>
      </div>

      <form onSubmit={handleSave} className="space-y-4">
        <div className="grid grid-cols-1 gap-4 sm:grid-cols-2">
          <Field label="空闲超时时长" hint="超过该时间无操作将自动注销。">
            <Select
              value={form.idleMinutes}
              disabled={loading}
              onChange={(e) => setForm((f) => ({ ...f, idleMinutes: Number(e.target.value) }))}
            >
              {[30, 60, 120, 240].map((m) => (
                <option key={m} value={m}>
                  {m} 分钟
                </option>
              ))}
            </Select>
          </Field>

          <Field label="最长会话时长" hint="无论是否操作，达到此时长强制重新登录。">
            <Select
              value={form.maxHours}
              disabled={loading}
              onChange={(e) => setForm((f) => ({ ...f, maxHours: Number(e.target.value) }))}
            >
              {[8, 12, 24].map((h) => (
                <option key={h} value={h}>
                  {h} 小时
                </option>
              ))}
            </Select>
          </Field>

          <Field label="到期前提醒时间">
            <Select
              value={form.warningMinutes}
              disabled={loading}
              onChange={(e) => setForm((f) => ({ ...f, warningMinutes: Number(e.target.value) }))}
            >
              {[1, 5, 10].map((m) => (
                <option key={m} value={m}>
                  提前 {m} 分钟
                </option>
              ))}
            </Select>
          </Field>

          <Field label="断线会话宽限期">
            <Select
              value={form.graceMinutes}
              disabled={loading}
              onChange={(e) => setForm((f) => ({ ...f, graceMinutes: Number(e.target.value) }))}
            >
              {[1, 5, 10, 15].map((m) => (
                <option key={m} value={m}>
                  {m} 分钟
                </option>
              ))}
            </Select>
          </Field>
        </div>

        <div className="flex items-center justify-between gap-4 rounded-xl border border-[var(--border-subtle)] bg-[var(--bg-surface-subtle)]/50 p-4">
          <div>
            <div className="text-sm font-medium text-[var(--text-primary)]">远程会话自动重连</div>
            <div className="mt-0.5 text-xs text-[var(--text-muted)]">
              网络短暂抖动后，SSH 终端与 SFTP 文件管理将自动指数退避重连
            </div>
          </div>
          <Switch
            checked={form.autoReconnect}
            disabled={loading}
            label="远程会话自动重连"
            onChange={(next) => setForm((f) => ({ ...f, autoReconnect: next }))}
          />
        </div>

        <div className="flex justify-end pt-2">
          <Button type="submit" variant="primary" loading={saving} disabled={loading}>
            保存安全设置
          </Button>
        </div>
      </form>
    </Card>
  );
}
