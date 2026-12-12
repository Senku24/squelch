import { OpenInApp } from "./OpenInApp";
import { SiteFooter, SiteHeader } from "./SiteHeader";

/** Not found / expired / unavailable states for share pages. */
export function StatePanel({ title, body, path }: { title: string; body: string; path?: string }) {
  return (
    <main className="page">
      <SiteHeader />
      <h1 className="display">{title}</h1>
      <div className="caption-box notice">
        <b>Heads up…</b>
        {body}
      </div>
      {path ? <OpenInApp path={path} /> : null}
      <SiteFooter />
    </main>
  );
}
