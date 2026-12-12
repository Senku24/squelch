import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { Balloons } from "@/components/Balloons";
import { OpenInApp } from "@/components/OpenInApp";
import { SiteFooter, SiteHeader } from "@/components/SiteHeader";
import { StatePanel } from "@/components/StatePanel";
import { fetchShareEvent } from "@/lib/api";
import { APP_NAME } from "@/lib/brand";
import { formatUtc, placeLine, toEventView } from "@/lib/share";

type Props = { params: Promise<{ eventId: string }> };

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { eventId } = await params;
  const r = await fetchShareEvent(eventId);
  if (r.kind !== "ok") return { title: "Event", robots: { index: false } };
  const v = toEventView(r.data);
  const description = v.summary ?? (v.quote ? `“${v.quote}”` : `${v.typeLabel} on ${APP_NAME}`);
  const image = `/og/e/${v.id}`;
  return {
    title: v.title,
    description,
    alternates: { canonical: `/e/${v.id}` },
    openGraph: { type: "article", title: v.title, description, url: `/e/${v.id}`, siteName: APP_NAME, images: [{ url: image, width: 1200, height: 630 }] },
    twitter: { card: "summary_large_image", title: v.title, description, images: [image] },
  };
}

export default async function EventPage({ params }: Props) {
  const { eventId } = await params;
  const r = await fetchShareEvent(eventId);
  if (r.kind === "not_found") notFound();
  if (r.kind === "expired") {
    return <StatePanel title="This event is no longer available" body="It may have been removed after review." path="/" />;
  }
  if (r.kind === "unavailable") {
    return <StatePanel title="Radio check…" body="We couldn't load this event just now. Try again in a moment." path={`/e/${eventId}`} />;
  }
  const v = toEventView(r.data);
  const where = placeLine(v.place, v.feedLabel);
  return (
    <main className="page">
      <SiteHeader />
      <div className="row">
        <span className={`tag tag--${v.severity}`}>{v.severity} severity</span>
        <span className="tag">{v.typeLabel}</span>
        {v.viewCount !== null ? <span className="meta muted-on-base">{v.viewCount.toLocaleString("en-US")} views</span> : null}
      </div>
      <h1 className="display">{v.title}</h1>
      <p className="meta muted-on-base" style={{ marginTop: -6 }}>
        {where ? `${where} · ` : ""}
        <time dateTime={v.detectedIso}>{formatUtc(v.detectedIso)}</time>
      </p>
      <section className="panel">
        {v.emergency && v.quote ? (
          <div style={{ float: "right", marginLeft: 12 }}>
            <span className="burst" aria-hidden="true">
              {v.typeLabel.toUpperCase()}
            </span>
          </div>
        ) : null}
        {v.summary ? <p style={{ margin: 0, fontWeight: 600, fontSize: 15 }}>{v.summary}</p> : null}
        {v.quote ? (
          <blockquote style={{ margin: "10px 0 0", fontWeight: 800, fontSize: 17 }}>“{v.quote}”</blockquote>
        ) : null}
      </section>
      <h2 className="section-title">What was said</h2>
      <Balloons lines={v.lines} emergency={v.emergency} />
      <div style={{ height: 22 }} />
      <OpenInApp path={`/e/${v.id}`} />
      <SiteFooter />
    </main>
  );
}
