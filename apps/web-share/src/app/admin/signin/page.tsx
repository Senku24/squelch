import { redirect } from "next/navigation";
import { APP_NAME } from "@/lib/brand";
import { adminConfig, oidcConfigured } from "@/lib/admin/config";
import { authorize, safeNextPath } from "@/lib/admin/guard";
import { currentSession } from "@/lib/admin/server";

type Props = { searchParams: Promise<Record<string, string | string[] | undefined>> };

const ERRORS: Record<string, string> = {
  state: "The sign-in attempt expired or was tampered with. Try again.",
  sso: "Single sign-on failed. Try again or contact the identity admin.",
  role: "Your account has no admin or reviewer role.",
  dev: "Dev token rejected.",
  config: "Admin sign-in isn't configured (ADMIN_OIDC_* and ADMIN_SESSION_SECRET).",
};

export default async function SignIn({ searchParams }: Props) {
  const sp = await searchParams;
  const next = safeNextPath(typeof sp.next === "string" ? sp.next : null);
  const cfg = adminConfig();
  if (authorize(await currentSession(), "reviewer", { production: cfg.production }).ok) redirect(next);
  const error = typeof sp.error === "string" ? ERRORS[sp.error] : undefined;
  const sso = oidcConfigured(cfg);
  const dev = Boolean(cfg.devToken && cfg.sessionSecret);
  return (
    <main className="page">
      <header className="topbar">
        <span className="wordmark">{APP_NAME} admin</span>
      </header>
      <h1 className="display">Sign in</h1>
      {sp.expired ? <div className="caption-box notice">Your session expired. Sign in again.</div> : null}
      {error ? (
        <div className="caption-box notice" role="alert">
          <b>Heads up…</b>
          {error}
        </div>
      ) : null}
      <section className="panel">
        {sso ? (
          <a className="btn btn--primary" href={`/admin/auth/login?next=${encodeURIComponent(next)}`}>
            Sign in with SSO
          </a>
        ) : (
          <p className="error" style={{ margin: 0 }}>{ERRORS.config}</p>
        )}
      </section>
      {dev ? (
        <section className="panel">
          <h2 className="code" style={{ fontSize: 22 }}>Dev bypass</h2>
          <p className="meta">Local development only. Refused when NODE_ENV=production.</p>
          <form action="/admin/auth/dev" method="post">
            <input type="hidden" name="next" value={next} />
            <div className="field">
              <label htmlFor="token">ADMIN_DEV_TOKEN</label>
              <input id="token" name="token" type="password" autoComplete="off" required />
            </div>
            <div className="btn-row">
              <button className="btn" type="submit">
                Sign in with dev token
              </button>
            </div>
          </form>
        </section>
      ) : null}
    </main>
  );
}
