import Link from "next/link";
import { APP_NAME } from "@/lib/brand";
import { hasRole } from "@/lib/admin/guard";
import type { AdminSession } from "@/lib/admin/session";
import { messageFor } from "@/lib/admin/messages";

type Tab = "review" | "feeds" | "flags";

export function AdminShell({
  session,
  csrf,
  tab,
  status,
  children,
}: {
  session: AdminSession;
  csrf: string;
  tab: Tab;
  status?: string | string[];
  children: React.ReactNode;
}) {
  const msg = messageFor(status);
  const tabs: Array<{ id: Tab; href: string; label: string; show: boolean }> = [
    { id: "review", href: "/admin/review", label: "Review queue", show: hasRole(session.roles, "reviewer") },
    { id: "feeds", href: "/admin/feeds", label: "Feeds", show: hasRole(session.roles, "admin") },
    { id: "flags", href: "/admin/flags", label: "Flags", show: hasRole(session.roles, "admin") },
  ];
  return (
    <main className="page page--wide">
      <header className="topbar">
        <span className="wordmark">{APP_NAME} admin</span>
        <form action="/admin/auth/logout" method="post" className="row">
          <span className="meta muted-on-base">
            {session.name}
            {session.dev ? " · dev bypass" : ""}
          </span>
          <input type="hidden" name="csrf" value={csrf} />
          <button className="btn btn--small" type="submit">
            Sign out
          </button>
        </form>
      </header>
      <nav className="admin-nav" aria-label="Admin sections">
        {tabs
          .filter((t) => t.show)
          .map((t) => (
            <Link key={t.id} href={t.href} className="btn btn--small" aria-current={t.id === tab ? "page" : undefined}>
              {t.label}
            </Link>
          ))}
      </nav>
      {msg ? (
        <div className="caption-box notice" role={msg.tone === "error" ? "alert" : "status"}>
          <b>{msg.tone === "error" ? "Heads up…" : "Done."}</b>
          {msg.text}
        </div>
      ) : null}
      {children}
    </main>
  );
}
