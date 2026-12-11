// CSRF tokens for admin mutations: HMAC(session secret, session id). Server actions also get Next's
// built-in Origin/Host check; this token additionally binds every form to the signed-in session.
import { timingSafeEqual } from "./guard";

async function hmac(secret: string, msg: string): Promise<string> {
  const key = await crypto.subtle.importKey("raw", new TextEncoder().encode(`csrf\0${secret}`), { name: "HMAC", hash: "SHA-256" }, false, ["sign"]);
  const sig = await crypto.subtle.sign("HMAC", key, new TextEncoder().encode(msg));
  return Buffer.from(sig).toString("base64url");
}

export async function csrfTokenFor(sid: string, secret: string): Promise<string> {
  return hmac(secret, sid);
}

export async function verifyCsrf(token: unknown, sid: string, secret: string): Promise<boolean> {
  if (typeof token !== "string" || token.length < 16) return false;
  return timingSafeEqual(token, await hmac(secret, sid));
}

/** Same-origin check for route handlers (logout, dev sign-in). */
export function sameOrigin(origin: string | null, siteUrl: string, requestUrl: string): boolean {
  if (!origin) return false;
  try {
    const o = new URL(origin).origin;
    return o === new URL(siteUrl).origin || o === new URL(requestUrl).origin;
  } catch {
    return false;
  }
}
