import { NextResponse, type NextRequest } from "next/server";
import { adminConfig } from "@/lib/admin/config";
import { clearSessionCookie } from "@/lib/admin/cookies";
import { sameOrigin, verifyCsrf } from "@/lib/admin/csrf";
import { openSession, sessionCookieName } from "@/lib/admin/session";

export const dynamic = "force-dynamic";

export async function POST(req: NextRequest) {
  const cfg = adminConfig();
  if (!sameOrigin(req.headers.get("origin"), cfg.siteUrl, req.url)) return new NextResponse("Forbidden", { status: 403 });
  const session = cfg.sessionSecret ? await openSession(req.cookies.get(sessionCookieName(cfg.production))?.value, cfg.sessionSecret) : null;
  const form = await req.formData();
  if (session && cfg.sessionSecret && !(await verifyCsrf(form.get("csrf"), session.sid, cfg.sessionSecret))) {
    return new NextResponse("Forbidden", { status: 403 });
  }
  const res = NextResponse.redirect(new URL("/admin/signin", cfg.siteUrl), 303);
  clearSessionCookie(res, cfg);
  return res;
}
