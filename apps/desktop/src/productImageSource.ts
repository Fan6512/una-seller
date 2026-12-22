// Display-only URL selection. Never rewrite or persist the source URL.
export function imageCandidates(primary?: string | null, fallback?: string | null): string[] {
  const candidates: string[] = [];
  for (const value of [primary, fallback]) {
    if (!value || !/^https:\/\//i.test(value) || /[\u0000-\u0020\u007f\\]/.test(value)) continue;
    try {
      const parsed = new URL(value);
      if (parsed.protocol !== "https:" || !parsed.hostname || parsed.username || parsed.password) continue;
      if (!candidates.includes(value)) candidates.push(value);
    } catch {
      // Invalid URLs are represented by a placeholder, not a network request.
    }
  }
  return candidates;
}

// A delayed/repeated error must not advance a newer attempt.
export function nextImageAttempt(current: number, failed: number, count: number): number {
  return current === failed && current < count ? current + 1 : current;
}
