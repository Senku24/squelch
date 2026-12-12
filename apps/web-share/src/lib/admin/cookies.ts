import type { NextResponse } from "next/server";
import type { AdminConfig } from "./config";
import { OIDC_COOKIE, sealSession, sessionCookieName, type AdminSession } from "./session";

export async function setSessionCookie(res: NextResponse, cfg: AdminConfig, s: AdminSession): Promise<void> {
  if (!cfg.sessionSecret) throw new Error("ADMIN_SESSION_SECRET is not set");
  res.cookies.set(sessionCookieName(cfg.production), await sealSession(s, cfg.sessionSecret), {
    httpOnly: true,
    secure: cfg.production,
    sameSite: "lax",
    path: "/",
    maxAge: Math.max(0, s.exp - Math.floor(Date.now() / 1000)),
  });
}

export function clearSessionCookie(res: NextResponse, cfg: AdminConfig): void {
  res.cookies.set(sessionCookieName(cfg.production), "", { httpOnly: true, secure: cfg.production, sameSite: "lax", path: "/", maxAge: 0 });
}

export const OIDC_COOKIE_OPTS = (cfg: AdminConfig) =>
  ({ httpOnly: true, secure: cfg.production, sameSite: "lax", path: "/admin/auth", maxAge: 600 }) as const;

export { OIDC_COOKIE };
