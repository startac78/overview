// Helpers for the "waiting for the model" indicator in the AI Workspace.

// internal/ai/ai.go gives up on a model after this long. Keep them in step.
export const AI_TIMEOUT_SECONDS = 120;

// Elapsed whole seconds between two timestamps (never negative).
export function elapsedSeconds(startedAtMs: number, nowMs: number): number {
  return Math.max(0, Math.floor((nowMs - startedAtMs) / 1000));
}

// formatElapsed renders seconds as "7s", "1m 05s" or "12m 00s".
export function formatElapsed(seconds: number): string {
  const s = Math.max(0, Math.floor(Number.isFinite(seconds) ? seconds : 0));
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  return `${m}m ${String(s % 60).padStart(2, "0")}s`;
}

// pendingHint explains a long wait. Short waits need no comment.
export function pendingHint(seconds: number): string {
  if (seconds >= AI_TIMEOUT_SECONDS - 15) {
    return "Almost at the time limit. You can Stop and retry with another model.";
  }
  if (seconds >= 30) {
    return "Still waiting for the model. Some models take a while; you can Stop at any time.";
  }
  return "";
}

// isAbort reports whether an error came from an AbortController cancelling fetch.
export function isAbort(e: unknown): boolean {
  return (
    typeof e === "object" && e !== null && (e as { name?: unknown }).name === "AbortError"
  );
}
