import { NextResponse, type NextRequest } from "next/server";
import { adminConfig, oidcConfigured } from "@/lib/admin/config";
import { OIDC_COOKIE, OIDC_COOKIE_OPTS } from "@/lib/admin/cookies";
import { safeNextPath } from "@/lib/admin/guard";
import { authorizationUrl, discover, pkceChallenge } from "@/lib/admin/oidc";
import { randomToken, sealJson } from "@/lib/admin/session";

export const dynamic = "force-dynamic";

// Starts the authorization code + PKCE flow. state, nonce and verifier ride in a short-lived
// encrypted cookie scoped to /admin/auth.
export async function GET(req: NextRequest) {
  const cfg = adminConfig();
  const signin = new URL("/admin/signin", cfg.siteUrl);
  if (!oidcConfigured(cfg) || !cfg.issuer || !cfg.sessionSecret) {
    signin.searchParams.set("error", "config");
    return NextResponse.redirect(signin, 303);
  }
  const next = safeNextPath(req.nextUrl.searchParams.get("next"));
  let url: string;
  const state = randomToken();
  const nonce = randomToken();
  const verifier = randomToken(48);
  try {
    const d = await discover(cfg.issuer);
    url = authorizationUrl(d, cfg, { state, nonce, challenge: await pkceChallenge(verifier) });
  } catch {
    signin.searchParams.set("error", "sso");
    return NextResponse.redirect(signin, 303);
  }
  const res = NextResponse.redirect(url, 303);
  const sealed = await sealJson({ state, nonce, verifier, next }, cfg.sessionSecret, "admin-oidc", Math.floor(Date.now() / 1000) + 600);
  res.cookies.set(OIDC_COOKIE, sealed, OIDC_COOKIE_OPTS(cfg));
  res.headers.set("Cache-Control", "no-store");
  return res;
}
