// Pure authorization decisions for the admin area; the Next-specific wrappers live in server.ts.
import type { AdminRole } from "./config";
import type { AdminSession } from "./session";

export type AuthDecision =
  | { ok: true; session: AdminSession }
  | { ok: false; reason: "no_session" | "expired" | "dev_in_production" | "forbidden" };

/** admin implies reviewer; reviewer grants the review queue only. */
export function hasRole(roles: readonly AdminRole[], need: AdminRole): boolean {
  return roles.includes("admin") || roles.includes(need);
}

export function authorize(
  session: AdminSession | null,
  need: AdminRole,
  opts: { production: boolean; now?: number },
): AuthDecision {
  if (!session) return { ok: false, reason: "no_session" };
  const now = opts.now ?? Math.floor(Date.now() / 1000);
  if (session.exp <= now) return { ok: false, reason: "expired" };
  // Defence in depth: a dev-bypass cookie minted on a dev box is useless against production even if
  // the session secret were shared.
  if (session.dev && opts.production) return { ok: false, reason: "dev_in_production" };
  if (!hasRole(session.roles, need)) return { ok: false, reason: "forbidden" };
  return { ok: true, session };
}

/** Extracts admin roles from an ID token claim: an array, a space/comma string, or Keycloak-style realm_access. */
export function rolesFromClaims(claims: Record<string, unknown>, claim: string): AdminRole[] {
  let raw: unknown = claim.split(".").reduce<unknown>((acc, k) => (acc && typeof acc === "object" ? (acc as Record<string, unknown>)[k] : undefined), claims);
  if (raw === undefined && claims.realm_access && typeof claims.realm_access === "object") {
    raw = (claims.realm_access as Record<string, unknown>).roles;
  }
  const list = Array.isArray(raw) ? raw : typeof raw === "string" ? raw.split(/[\s,]+/) : [];
  const out = new Set<AdminRole>();
  for (const r of list) {
    if (r === "admin" || r === "reviewer") out.add(r);
  }
  return [...out];
}

/** Only same-site admin paths are accepted as post-login destinations (no open redirect). */
export function safeNextPath(next: string | null | undefined): string {
  if (!next || !next.startsWith("/admin") || next.startsWith("//") || next.includes("\\")) return "/admin";
  try {
    const u = new URL(next, "http://x");
    return u.host === "x" && u.pathname.startsWith("/admin") ? `${u.pathname}${u.search}` : "/admin";
  } catch {
    return "/admin";
  }
}

/** Constant-time string comparison. */
export function timingSafeEqual(a: string, b: string): boolean {
  const ea = new TextEncoder().encode(a);
  const eb = new TextEncoder().encode(b);
  let diff = ea.length ^ eb.length;
  const n = Math.max(ea.length, eb.length);
  for (let i = 0; i < n; i++) diff |= (ea[i] ?? 0) ^ (eb[i] ?? 0);
  return diff === 0;
}
