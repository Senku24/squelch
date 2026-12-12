// OIDC authorization code flow with PKCE (S256) against ADMIN_OIDC_ISSUER.
import { createRemoteJWKSet, jwtVerify, type JWTPayload } from "jose";
import type { AdminConfig } from "./config";

export interface Discovery {
  issuer: string;
  authorization_endpoint: string;
  token_endpoint: string;
  jwks_uri: string;
  end_session_endpoint?: string;
}

let cached: { issuer: string; at: number; doc: Discovery } | null = null;
const jwksByUri = new Map<string, ReturnType<typeof createRemoteJWKSet>>();

export async function discover(issuer: string): Promise<Discovery> {
  if (cached && cached.issuer === issuer && Date.now() - cached.at < 3600_000) return cached.doc;
  const res = await fetch(`${issuer}/.well-known/openid-configuration`, { cache: "no-store", signal: AbortSignal.timeout(5000) });
  if (!res.ok) throw new Error(`oidc discovery failed: ${res.status}`);
  const doc = (await res.json()) as Discovery;
  if (doc.issuer.replace(/\/+$/, "") !== issuer) throw new Error("oidc issuer mismatch");
  cached = { issuer, at: Date.now(), doc };
  return doc;
}

export async function pkceChallenge(verifier: string): Promise<string> {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(verifier));
  return Buffer.from(digest).toString("base64url");
}

export function redirectUri(cfg: AdminConfig): string {
  return `${cfg.siteUrl}/admin/auth/callback`;
}

export function authorizationUrl(
  d: Discovery,
  cfg: AdminConfig,
  p: { state: string; nonce: string; challenge: string },
): string {
  const u = new URL(d.authorization_endpoint);
  u.searchParams.set("response_type", "code");
  u.searchParams.set("client_id", cfg.clientId ?? "");
  u.searchParams.set("redirect_uri", redirectUri(cfg));
  u.searchParams.set("scope", cfg.scopes);
  u.searchParams.set("state", p.state);
  u.searchParams.set("nonce", p.nonce);
  u.searchParams.set("code_challenge", p.challenge);
  u.searchParams.set("code_challenge_method", "S256");
  return u.toString();
}

export interface TokenSet {
  access_token: string;
  id_token: string;
  expires_in?: number;
}

export async function exchangeCode(d: Discovery, cfg: AdminConfig, code: string, verifier: string): Promise<TokenSet> {
  const body = new URLSearchParams({
    grant_type: "authorization_code",
    code,
    redirect_uri: redirectUri(cfg),
    code_verifier: verifier,
    client_id: cfg.clientId ?? "",
  });
  const headers: Record<string, string> = { "Content-Type": "application/x-www-form-urlencoded", Accept: "application/json" };
  if (cfg.clientSecret) {
    headers.Authorization = `Basic ${Buffer.from(`${encodeURIComponent(cfg.clientId ?? "")}:${encodeURIComponent(cfg.clientSecret)}`).toString("base64")}`;
  }
  const res = await fetch(d.token_endpoint, { method: "POST", headers, body, cache: "no-store", signal: AbortSignal.timeout(5000) });
  if (!res.ok) throw new Error(`token exchange failed: ${res.status}`);
  const t = (await res.json()) as Partial<TokenSet>;
  if (!t.access_token || !t.id_token) throw new Error("token response missing tokens");
  return t as TokenSet;
}

export async function verifyIdToken(d: Discovery, cfg: AdminConfig, idToken: string, nonce: string): Promise<JWTPayload> {
  let jwks = jwksByUri.get(d.jwks_uri);
  if (!jwks) {
    jwks = createRemoteJWKSet(new URL(d.jwks_uri));
    jwksByUri.set(d.jwks_uri, jwks);
  }
  const { payload } = await jwtVerify(idToken, jwks, {
    issuer: d.issuer,
    audience: cfg.clientId ?? "",
    clockTolerance: 30,
  });
  if (payload.nonce !== nonce) throw new Error("nonce mismatch");
  return payload;
}
