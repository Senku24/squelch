// Encrypted admin session: a JWE (dir + A256GCM) in an httpOnly cookie. The key is derived from
// ADMIN_SESSION_SECRET; the browser can neither read nor forge the access token or roles inside.
import { EncryptJWT, jwtDecrypt } from "jose";
import type { AdminRole } from "./config";

export interface AdminSession {
  sid: string; // random; binds CSRF tokens to this session
  sub: string;
  name: string;
  email: string | null;
  roles: AdminRole[];
  accessToken: string; // forwarded to the API as the admin bearer token
  dev: boolean; // created by the dev bypass
  exp: number; // unix seconds
}

export const SESSION_COOKIE_DEV = "sq_admin";
export const SESSION_COOKIE_PROD = "__Host-sq_admin";
export const OIDC_COOKIE = "sq_admin_oidc";

export function sessionCookieName(production: boolean): string {
  return production ? SESSION_COOKIE_PROD : SESSION_COOKIE_DEV;
}

async function keyFrom(secret: string, purpose: string): Promise<Uint8Array> {
  const data = new TextEncoder().encode(`${purpose}\0${secret}`);
  return new Uint8Array(await crypto.subtle.digest("SHA-256", data));
}

export async function sealJson(payload: Record<string, unknown>, secret: string, purpose: string, expSeconds: number): Promise<string> {
  return new EncryptJWT(payload)
    .setProtectedHeader({ alg: "dir", enc: "A256GCM" })
    .setIssuedAt()
    .setExpirationTime(expSeconds)
    .encrypt(await keyFrom(secret, purpose));
}

export async function openJson(token: string, secret: string, purpose: string): Promise<Record<string, unknown> | null> {
  try {
    const { payload } = await jwtDecrypt(token, await keyFrom(secret, purpose), { clockTolerance: 5 });
    return payload as Record<string, unknown>;
  } catch {
    return null;
  }
}

export async function sealSession(s: AdminSession, secret: string): Promise<string> {
  return sealJson({ ...s }, secret, "admin-session", s.exp);
}

const ROLES: readonly AdminRole[] = ["admin", "reviewer"];

export async function openSession(token: string | undefined, secret: string): Promise<AdminSession | null> {
  if (!token) return null;
  const p = await openJson(token, secret, "admin-session");
  if (!p) return null;
  const roles = Array.isArray(p.roles) ? p.roles.filter((r): r is AdminRole => ROLES.includes(r as AdminRole)) : [];
  if (typeof p.sid !== "string" || typeof p.sub !== "string" || typeof p.accessToken !== "string" || typeof p.exp !== "number") {
    return null;
  }
  return {
    sid: p.sid,
    sub: p.sub,
    name: typeof p.name === "string" ? p.name : p.sub,
    email: typeof p.email === "string" ? p.email : null,
    roles,
    accessToken: p.accessToken,
    dev: p.dev === true,
    exp: p.exp,
  };
}

export function randomToken(bytes = 32): string {
  const b = crypto.getRandomValues(new Uint8Array(bytes));
  return Buffer.from(b).toString("base64url");
}
