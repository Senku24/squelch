import { NextResponse, type NextRequest } from "next/server";
import { adminConfig } from "@/lib/admin/config";
import { setSessionCookie } from "@/lib/admin/cookies";
import { sameOrigin } from "@/lib/admin/csrf";
import { safeNextPath, timingSafeEqual } from "@/lib/admin/guard";
import { randomToken } from "@/lib/admin/session";

export const dynamic = "force-dynamic";

// Dev-only bypass. Does not exist in production: adminConfig() drops ADMIN_DEV_TOKEN when
// NODE_ENV=production, so this always answers 404 there.
export async function POST(req: NextRequest) {
  const cfg = adminConfig();
  if (cfg.production || !cfg.devToken || !cfg.sessionSecret) return new NextResponse("Not found", { status: 404 });
  if (!sameOrigin(req.headers.get("origin"), cfg.siteUrl, req.url)) return new NextResponse("Forbidden", { status: 403 });
  const form = await req.formData();
  const token = form.get("token");
  const next = safeNextPath(typeof form.get("next") === "string" ? (form.get("next") as string) : null);
  if (typeof token !== "string" || !timingSafeEqual(token, cfg.devToken)) {
    return NextResponse.redirect(new URL("/admin/signin?error=dev", cfg.siteUrl), 303);
  }
  const res = NextResponse.redirect(new URL(next, cfg.siteUrl), 303);
  await setSessionCookie(res, cfg, {
    sid: randomToken(),
    sub: "dev-admin",
    name: "Dev admin",
    email: null,
    roles: ["admin", "reviewer"],
    accessToken: cfg.devToken, // the API accepts ADMIN_DEV_TOKEN as an admin bearer outside production
    dev: true,
    exp: Math.floor(Date.now() / 1000) + cfg.sessionTtlSeconds,
  });
  return res;
}
