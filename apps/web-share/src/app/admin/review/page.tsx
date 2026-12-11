import { AdminShell } from "@/components/AdminShell";
import { listReviewQueue } from "@/lib/admin/api";
import { csrfToken, requireRole } from "@/lib/admin/server";
import { formatUtc, safeMediaUrl } from "@/lib/share";
import type { ReviewEvent } from "@/lib/types";
import { reviewAction } from "./actions";

type Props = { searchParams: Promise<Record<string, string | string[] | undefined>> };

export const dynamic = "force-dynamic";

function age(iso: string | undefined): string {
  const ms = Date.now() - Date.parse(iso ?? "");
  if (!Number.isFinite(ms)) return "";
  const m = Math.floor(ms / 60000);
  return m < 60 ? `${m} min ago` : `${Math.floor(m / 60)} h ${m % 60} min ago`;
}

function ReviewCard({ e, csrf }: { e: ReviewEvent; csrf: string }) {
  const txs = e.transmissions ?? [];
  return (
    <article className="panel" aria-labelledby={`ev-${e.id}`}>
      <div className="row">
        <span className={`tag tag--${e.severity ?? "low"}`}>{e.severity ?? "?"}</span>
        <span className="tag">{e.type}</span>
        <span className="tag">{e.status}</span>
        <span className="spacer" />
        <span className="meta">
          {e.airport_icao} · <time dateTime={e.detected_at}>{formatUtc(e.detected_at ?? "")}</time> · waiting {age(e.detected_at)}
        </span>
      </div>
      <h2 id={`ev-${e.id}`} style={{ margin: "10px 0 4px", fontSize: 18, fontWeight: 800 }}>
        {e.title || "(untitled candidate)"}
      </h2>
      {e.summary ? <p style={{ margin: 0, fontWeight: 600 }}>{e.summary}</p> : null}
      {e.quote ? <blockquote style={{ margin: "8px 0 0", fontWeight: 800 }}>“{e.quote}”</blockquote> : null}

      <h3 className="meta" style={{ marginTop: 14 }}>Evidence ({txs.length} transmissions)</h3>
      {txs.length === 0 ? <p className="meta">No transmissions attached. Do not confirm without evidence.</p> : null}
      <ol style={{ listStyle: "none", padding: 0, margin: 0, display: "grid", gap: 10 }}>
        {txs.map((t) => {
          const audio = safeMediaUrl(t.audio_url);
          return (
            <li key={t.id} className="audio-shell">
              <div className="meta">
                <time dateTime={t.start_ts}>{formatUtc(t.start_ts)}</time> · {t.transcript?.speaker_role ?? "unknown"}
                {t.transcript?.callsigns?.length ? ` · ${t.transcript.callsigns.join(", ")}` : ""}
              </div>
              <p style={{ margin: "4px 0", fontWeight: 700 }}>{t.transcript?.text ?? "(no transcript)"}</p>
              {audio ? <audio controls preload="none" src={audio} className="audio" aria-label="Play transmission" /> : <span className="meta">Audio unavailable</span>}
            </li>
          );
        })}
      </ol>

      <form action={reviewAction} style={{ marginTop: 14 }}>
        <input type="hidden" name="csrf" value={csrf} />
        <input type="hidden" name="event_id" value={e.id} />
        <div className="field">
          <label htmlFor={`title-${e.id}`}>Headline (max 70, used when confirming)</label>
          <input id={`title-${e.id}`} name="title" type="text" maxLength={70} defaultValue={e.title ?? ""} />
        </div>
        <div className="field">
          <label htmlFor={`note-${e.id}`}>Note (optional, kept with the decision)</label>
          <textarea id={`note-${e.id}`} name="note" maxLength={2000} />
        </div>
        <div className="btn-row">
          <button className="btn btn--primary" type="submit" name="decision" value="confirm">
            Approve and publish
          </button>
          <button className="btn btn--danger" type="submit" name="decision" value="reject">
            Reject
          </button>
        </div>
      </form>
    </article>
  );
}

export default async function ReviewPage({ searchParams }: Props) {
  const session = await requireRole("reviewer", "/admin/review");
  const sp = await searchParams;
  const csrf = await csrfToken(session);
  let events: ReviewEvent[] | null = null;
  try {
    events = await listReviewQueue(session);
  } catch {
    events = null;
  }
  return (
    <AdminShell session={session} csrf={csrf} tab="review" status={sp.status ?? sp.error}>
      <h1 className="section-title">Review queue {events ? `(${events.length})` : ""}</h1>
      <p className="muted-on-base" style={{ marginTop: 0 }}>
        High-severity events wait here, oldest first, until a reviewer approves or rejects them. Target: first look within 5 minutes.
      </p>
      {events === null ? (
        <div className="caption-box" role="alert">
          <b>Heads up…</b>Couldn&apos;t load the queue from the API. Reload to retry.
        </div>
      ) : events.length === 0 ? (
        <div className="caption-box">
          <b>Meanwhile…</b>Nothing waiting for review.
        </div>
      ) : (
        <div className="grid">
          {events.map((e) => (
            <ReviewCard key={e.id} e={e} csrf={csrf} />
          ))}
        </div>
      )}
    </AdminShell>
  );
}
