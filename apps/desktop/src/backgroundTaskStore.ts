export type BackgroundTaskStatus = "running" | "waiting" | "attention";
export type BackgroundTaskSnapshot = {
  id: string;
  title: string;
  description: string;
  progress: number | null;
  status: BackgroundTaskStatus;
};

let snapshot: readonly BackgroundTaskSnapshot[] = [];
const listeners = new Set<() => void>();

export function subscribeBackgroundTasks(listener: () => void) {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

export function getBackgroundTasks() {
  return snapshot;
}

export function publishBackgroundTasks(next: readonly BackgroundTaskSnapshot[]) {
  const normalized = next.map(item => ({ ...item }));
  if (JSON.stringify(snapshot) === JSON.stringify(normalized)) return;
  snapshot = normalized;
  listeners.forEach(listener => listener());
}
