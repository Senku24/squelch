import type { Env } from "../config";

export type AdminRole = "admin" | "reviewer";

export interface AdminConfig {
  production: boolean;
  issuer: string | null;
  clientId: string | null;
  clientSecret: string | null;
  scopes: string;
  roleClaim: string;
  sessionSecret: string | null;
  sessionTtlSeconds: number;
  /** Set only outside production. In production the dev bypass does not exist. */
  devToken: string | null;
  siteUrl: string;
}

const MIN_SECRET = 32;

export function adminConfig(env: Env = process.env): AdminConfig {
  const production = env.NODE_ENV === "production";
  const dev = env.ADMIN_DEV_TOKEN ?? "";
  const secret = env.ADMIN_SESSION_SECRET ?? "";
  const ttl = Number.parseInt(env.ADMIN_SESSION_TTL_SECONDS ?? "", 10);
  return {
    production,
    issuer: env.ADMIN_OIDC_ISSUER ? env.ADMIN_OIDC_ISSUER.replace(/\/+$/, "") : null,
    clientId: env.ADMIN_OIDC_CLIENT_ID || null,
    clientSecret: env.ADMIN_OIDC_CLIENT_SECRET || null,
    scopes: env.ADMIN_OIDC_SCOPES || "openid profile email",
    roleClaim: env.ADMIN_OIDC_ROLE_CLAIM || "roles",
    sessionSecret: secret.length >= MIN_SECRET ? secret : null,
    sessionTtlSeconds: Number.isFinite(ttl) && ttl > 60 ? Math.min(ttl, 12 * 3600) : 8 * 3600,
    devToken: !production && dev.length >= 16 ? dev : null,
    siteUrl: (env.SITE_URL || "http://localhost:3100").replace(/\/+$/, ""),
  };
}

export function oidcConfigured(c: AdminConfig): boolean {
  return Boolean(c.issuer && c.clientId && c.sessionSecret);
}
