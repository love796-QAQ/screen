export type AppearanceMode = 'auto' | 'light' | 'dark';

const STORAGE_KEY = 'ops-appearance';

export function getAppearance(): AppearanceMode {
  try {
    const val = localStorage.getItem(STORAGE_KEY);
    if (val === 'light' || val === 'dark' || val === 'auto') return val;
  } catch {
    // ignore
  }
  return 'auto';
}

export function applyAppearance(mode: AppearanceMode): void {
  const safe: AppearanceMode = mode === 'light' || mode === 'dark' ? mode : 'auto';
  document.documentElement.dataset.appearance = safe;
  const prefersDark =
    typeof window !== 'undefined' &&
    window.matchMedia &&
    window.matchMedia('(prefers-color-scheme: dark)').matches;
  document.documentElement.classList.toggle('dark', safe === 'dark' || (safe === 'auto' && prefersDark));
}

export function setAppearance(mode: AppearanceMode): void {
  try {
    localStorage.setItem(STORAGE_KEY, mode);
  } catch {
    // ignore
  }
  applyAppearance(mode);
}

export function subscribeAppearance(cb: (mode: AppearanceMode) => void): () => void {
  const mq = window.matchMedia?.('(prefers-color-scheme: dark)');
  const onMq = () => {
    if (getAppearance() === 'auto') {
      applyAppearance('auto');
      cb('auto');
    }
  };
  const onStorage = (e: StorageEvent) => {
    if (e.key === STORAGE_KEY) {
      const next = getAppearance();
      applyAppearance(next);
      cb(next);
    }
  };
  mq?.addEventListener?.('change', onMq);
  window.addEventListener('storage', onStorage);
  return () => {
    mq?.removeEventListener?.('change', onMq);
    window.removeEventListener('storage', onStorage);
  };
}
