import { NextResponse, type NextRequest } from "next/server";
import { adminConfig, oidcConfigured } from "@/lib/admin/config";
import { OIDC_COOKIE, OIDC_COOKIE_OPTS, setSessionCookie } from "@/lib/admin/cookies";
import { rolesFromClaims, safeNextPath, timingSafeEqual } from "@/lib/admin/guard";
import { discover, exchangeCode, verifyIdToken } from "@/lib/admin/oidc";
import { openJson, randomToken } from "@/lib/admin/session";

export const dynamic = "force-dynamic";

export async function GET(req: NextRequest) {
  const cfg = adminConfig();
  const fail = (code: string) => {
    const u = new URL("/admin/signin", cfg.siteUrl);
    u.searchParams.set("error", code);
    const res = NextResponse.redirect(u, 303);
    res.cookies.set(OIDC_COOKIE, "", { ...OIDC_COOKIE_OPTS(cfg), maxAge: 0 });
    return res;
  };
  if (!oidcConfigured(cfg) || !cfg.issuer || !cfg.sessionSecret) return fail("config");

  const sealed = req.cookies.get(OIDC_COOKIE)?.value;
  const pending = sealed ? await openJson(sealed, cfg.sessionSecret, "admin-oidc") : null;
  const state = req.nextUrl.searchParams.get("state") ?? "";
  const code = req.nextUrl.searchParams.get("code");
  if (!pending || typeof pending.state !== "string" || !timingSafeEqual(state, pending.state)) return fail("state");
  if (!code || typeof pending.verifier !== "string" || typeof pending.nonce !== "string") return fail("sso");

  try {
    const d = await discover(cfg.issuer);
    const tokens = await exchangeCode(d, cfg, code, pending.verifier);
    const claims = await verifyIdToken(d, cfg, tokens.id_token, pending.nonce);
    const roles = rolesFromClaims(claims as Record<string, unknown>, cfg.roleClaim);
    if (roles.length === 0) return fail("role");
    const now = Math.floor(Date.now() / 1000);
    // The session never outlives the access token it forwards to the API.
    const tokenExp = tokens.expires_in && tokens.expires_in > 0 ? now + tokens.expires_in : now + cfg.sessionTtlSeconds;
    const exp = Math.min(now + cfg.sessionTtlSeconds, tokenExp);
    const res = NextResponse.redirect(new URL(safeNextPath(typeof pending.next === "string" ? pending.next : null), cfg.siteUrl), 303);
    await setSessionCookie(res, cfg, {
      sid: randomToken(),
      sub: String(claims.sub),
      name: typeof claims.name === "string" ? claims.name : typeof claims.email === "string" ? claims.email : String(claims.sub),
      email: typeof claims.email === "string" ? claims.email : null,
      roles,
      accessToken: tokens.access_token,
      dev: false,
      exp,
    });
    res.cookies.set(OIDC_COOKIE, "", { ...OIDC_COOKIE_OPTS(cfg), maxAge: 0 });
    res.headers.set("Cache-Control", "no-store");
    return res;
  } catch {
    return fail("sso");
  }
}
