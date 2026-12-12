import "server-only";
import { publicConfig } from "./config";
import { isSlug, isUuid } from "./deeplinks";
import type { ShareClip, ShareEvent } from "./types";

export type ShareResult<T> =
  | { kind: "ok"; data: T }
  | { kind: "not_found" }
  | { kind: "expired" }
  | { kind: "unavailable" };

// Signed media URLs are short-lived, so share data is cached briefly.
export const SHARE_REVALIDATE_SECONDS = 30;
const TIMEOUT_MS = 4000;

async function getShare<T>(path: string): Promise<ShareResult<T>> {
  const { apiBaseUrl } = publicConfig();
  let res: Response;
  try {
    res = await fetch(`${apiBaseUrl}${path}`, {
      headers: { Accept: "application/json" },
      next: { revalidate: SHARE_REVALIDATE_SECONDS },
      signal: AbortSignal.timeout(TIMEOUT_MS),
    });
  } catch {
    return { kind: "unavailable" };
  }
  if (res.status === 404) return { kind: "not_found" };
  if (res.status === 410) return { kind: "expired" };
  if (!res.ok) return { kind: "unavailable" };
  try {
    return { kind: "ok", data: (await res.json()) as T };
  } catch {
    return { kind: "unavailable" };
  }
}

export async function fetchShareClip(slug: string): Promise<ShareResult<ShareClip>> {
  if (!isSlug(slug)) return { kind: "not_found" };
  const r = await getShare<ShareClip>(`/share/clips/${encodeURIComponent(slug)}`);
  if (r.kind === "ok" && Date.parse(r.data.expires_at) <= Date.now()) return { kind: "expired" };
  return r;
}

export async function fetchShareEvent(id: string): Promise<ShareResult<ShareEvent>> {
  if (!isUuid(id)) return { kind: "not_found" };
  const r = await getShare<ShareEvent>(`/share/events/${encodeURIComponent(id.toLowerCase())}`);
  // Only published events may be shared; the API enforces this and so do we.
  if (r.kind === "ok" && !r.data.published_at) return { kind: "not_found" };
  return r;
}
