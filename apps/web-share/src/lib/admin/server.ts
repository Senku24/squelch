import "server-only";
import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { adminConfig, type AdminRole } from "./config";
import { csrfTokenFor, verifyCsrf } from "./csrf";
import { authorize } from "./guard";
import { openSession, sessionCookieName, type AdminSession } from "./session";

export async function currentSession(): Promise<AdminSession | null> {
  const cfg = adminConfig();
  if (!cfg.sessionSecret) return null;
  const jar = await cookies();
  return openSession(jar.get(sessionCookieName(cfg.production))?.value, cfg.sessionSecret);
}

/** Use at the top of every admin page and server action. Redirects to sign-in, or to the 403 page when the role is missing. */
export async function requireRole(need: AdminRole, nextPath = "/admin"): Promise<AdminSession> {
  const cfg = adminConfig();
  const d = authorize(await currentSession(), need, { production: cfg.production });
  if (d.ok) return d.session;
  if (d.reason === "forbidden") redirect("/admin/forbidden");
  redirect(`/admin/signin?next=${encodeURIComponent(nextPath)}${d.reason === "expired" ? "&expired=1" : ""}`);
}

export async function csrfToken(s: AdminSession): Promise<string> {
  const secret = adminConfig().sessionSecret;
  if (!secret) throw new Error("ADMIN_SESSION_SECRET is not set");
  return csrfTokenFor(s.sid, secret);
}

/**
 * For server actions: role check plus CSRF token check. Never trusts the page that rendered the form:
 * a missing session goes to sign-in, a missing role to 403, a bad token back to `backPath?error=csrf`.
 */
export async function requireMutation(need: AdminRole, form: FormData, backPath: string): Promise<AdminSession> {
  const cfg = adminConfig();
  const d = authorize(await currentSession(), need, { production: cfg.production });
  if (!d.ok) {
    if (d.reason === "forbidden") redirect("/admin/forbidden");
    redirect(`/admin/signin?next=${encodeURIComponent(backPath)}`);
  }
  if (!cfg.sessionSecret || !(await verifyCsrf(form.get("csrf"), d.session.sid, cfg.sessionSecret))) {
    redirect(`${backPath}?error=csrf`);
  }
  return d.session;
}
