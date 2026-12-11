import "server-only";
import { publicConfig } from "../config";
import type { AdminFeed, Flag, ReviewEvent } from "../types";
import type { AdminSession } from "./session";

export class AdminApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string | null,
    message: string,
  ) {
    super(message);
  }
}

async function call<T>(s: AdminSession, method: string, path: string, body?: unknown): Promise<T> {
  const { apiBaseUrl } = publicConfig();
  let res: Response;
  try {
    res = await fetch(`${apiBaseUrl}${path}`, {
      method,
      headers: {
        Accept: "application/json",
        Authorization: `Bearer ${s.accessToken}`,
        ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      body: body === undefined ? undefined : JSON.stringify(body),
      cache: "no-store",
      signal: AbortSignal.timeout(8000),
    });
  } catch {
    throw new AdminApiError(503, "unavailable", "The API is unreachable. Try again.");
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  if (!res.ok) {
    let code: string | null = null;
    let detail = `API error ${res.status}`;
    try {
      const p = JSON.parse(text) as { code?: string; title?: string; detail?: string };
      code = p.code ?? null;
      detail = p.detail || p.title || detail;
    } catch {
      // not problem+json
    }
    throw new AdminApiError(res.status, code, detail);
  }
  return (text ? JSON.parse(text) : undefined) as T;
}

export async function listReviewQueue(s: AdminSession): Promise<ReviewEvent[]> {
  const r = await call<{ events?: ReviewEvent[] }>(s, "GET", "/admin/review");
  // Oldest first, whatever order the API returns.
  return [...(r.events ?? [])].sort((a, b) => Date.parse(a.detected_at ?? "") - Date.parse(b.detected_at ?? ""));
}

export async function decideReview(
  s: AdminSession,
  eventId: string,
  body: { decision: "confirm" | "reject"; title?: string; note?: string },
): Promise<void> {
  await call<void>(s, "POST", `/admin/review/${encodeURIComponent(eventId)}`, body);
}

export async function listFeeds(s: AdminSession): Promise<AdminFeed[]> {
  return (await call<{ feeds?: AdminFeed[] }>(s, "GET", "/admin/feeds")).feeds ?? [];
}

export async function setLegalStatus(s: AdminSession, feedId: string, legal_status: AdminFeed["legal_status"], reason?: string): Promise<void> {
  await call<void>(s, "PUT", `/admin/feeds/${encodeURIComponent(feedId)}/legal-status`, { legal_status, ...(reason ? { reason } : {}) });
}

export async function listFlags(s: AdminSession): Promise<Flag[]> {
  const flags = (await call<{ flags?: Flag[] }>(s, "GET", "/admin/flags")).flags ?? [];
  return [...flags].sort((a, b) => a.key.localeCompare(b.key));
}

export async function setFlag(s: AdminSession, key: string, value: unknown): Promise<void> {
  await call<void>(s, "PUT", `/admin/flags/${encodeURIComponent(key)}`, { value });
}
