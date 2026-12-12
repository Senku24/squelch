import { AdminShell } from "@/components/AdminShell";
import { ConfirmSubmit } from "@/components/ConfirmSubmit";
import { listFeeds } from "@/lib/admin/api";
import { feedActions, visibleFeeds } from "@/lib/admin/feeds";
import { csrfToken, requireRole } from "@/lib/admin/server";
import type { AdminFeed } from "@/lib/types";
import { feedStatusAction } from "./actions";

type Props = { searchParams: Promise<Record<string, string | string[] | undefined>> };

export const dynamic = "force-dynamic";

const STATUS_TAG: Record<AdminFeed["legal_status"], string> = { live: "tag--live", pending_legal: "tag--pending", disabled: "tag--disabled" };

function FeedRow({ f, csrf }: { f: AdminFeed; csrf: string }) {
  const actions = feedActions(f);
  return (
    <article className="panel" aria-labelledby={`feed-${f.id}`}>
      <div className="row">
        <span className="code" id={`feed-${f.id}`} style={{ fontSize: 24 }}>
          {f.label}
        </span>
        <span className="meta">
          {f.frequency_mhz ? `${f.frequency_mhz} MHz · ` : ""}
          {f.airport_icao ?? ""} · {f.market}
        </span>
        <span className="spacer" />
        <span className={`tag ${STATUS_TAG[f.legal_status]}`}>{f.legal_status.replace("_", " ")}</span>
        {f.status ? <span className="tag">{f.status}</span> : null}
      </div>
      {f.kill_reason ? <p className="meta" style={{ margin: "6px 0 0" }}>Kill reason: {f.kill_reason}</p> : null}
      {actions.map((a) => (
        <form key={a.id} action={feedStatusAction} style={{ marginTop: 12 }}>
          <input type="hidden" name="csrf" value={csrf} />
          <input type="hidden" name="feed_id" value={f.id} />
          <input type="hidden" name="action" value={a.id} />
          {a.needsReason ? (
            <div className="field">
              <label htmlFor={`reason-${f.id}-${a.id}`}>Reason (audit-logged)</label>
              <input id={`reason-${f.id}-${a.id}`} name="reason" type="text" required minLength={3} maxLength={500} />
            </div>
          ) : null}
          <label className="check">
            <input type="checkbox" name="confirmed" value="yes" required />
            <span>{a.confirm}</span>
          </label>
          <div className="btn-row">
            <ConfirmSubmit message={a.confirm} className={`btn btn--small ${a.id === "disable" ? "btn--danger" : "btn--primary"}`}>
              {a.label}
            </ConfirmSubmit>
          </div>
        </form>
      ))}
    </article>
  );
}

export default async function FeedsPage({ searchParams }: Props) {
  const session = await requireRole("admin", "/admin/feeds");
  const sp = await searchParams;
  const csrf = await csrfToken(session);
  let feeds: AdminFeed[] | null = null;
  try {
    feeds = visibleFeeds(await listFeeds(session));
  } catch {
    feeds = null;
  }
  return (
    <AdminShell session={session} csrf={csrf} tab="feeds" status={sp.status ?? sp.error}>
      <h1 className="section-title">Feeds</h1>
      <div className="caption-box notice">
        <b>Meanwhile…</b>
        Audio exists only for US and Canada. Canadian feeds go live only after counsel sign-off. UK and India never have audio
        feeds. Disabling a feed stops new stream URLs at once and ends playback within 60 s.
      </div>
      {feeds === null ? (
        <div className="caption-box" role="alert">
          <b>Heads up…</b>Couldn&apos;t load feeds from the API. Reload to retry.
        </div>
      ) : feeds.length === 0 ? (
        <div className="caption-box">
          <b>Meanwhile…</b>No feeds yet.
        </div>
      ) : (
        <div className="grid">
          {feeds.map((f) => (
            <FeedRow key={f.id} f={f} csrf={csrf} />
          ))}
        </div>
      )}
    </AdminShell>
  );
}
