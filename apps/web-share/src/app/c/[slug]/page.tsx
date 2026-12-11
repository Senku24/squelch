import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { ClipPlayer } from "@/components/ClipPlayer";
import { OpenInApp } from "@/components/OpenInApp";
import { SiteFooter, SiteHeader } from "@/components/SiteHeader";
import { StatePanel } from "@/components/StatePanel";
import { fetchShareClip } from "@/lib/api";
import { APP_NAME } from "@/lib/brand";
import { formatUtc, placeLine, toClipView } from "@/lib/share";

type Props = { params: Promise<{ slug: string }> };

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const { slug } = await params;
  const r = await fetchShareClip(slug);
  if (r.kind !== "ok") return { title: "Clip", robots: { index: false } };
  const v = toClipView(r.data);
  const where = placeLine(v.place, v.feedLabel) || "Air traffic control";
  const first = v.lines[0];
  const description = first ? `“${first.text}” · ${where}` : `${where} · ${v.durationLabel} on ${APP_NAME}`;
  const image = `/og/c/${encodeURIComponent(v.slug)}`;
  return {
    title: `${where} clip`,
    description,
    alternates: { canonical: `/c/${v.slug}` },
    openGraph: { type: "website", title: `${where} clip`, description, url: `/c/${v.slug}`, siteName: APP_NAME, images: [{ url: image, width: 1200, height: 630 }] },
    twitter: { card: "summary_large_image", title: `${where} clip`, description, images: [image] },
    robots: { index: false },
  };
}

export default async function ClipPage({ params }: Props) {
  const { slug } = await params;
  const r = await fetchShareClip(slug);
  if (r.kind === "not_found") notFound();
  if (r.kind === "expired") {
    return <StatePanel title="This clip has expired" body="Shared clips are kept for a limited time. Open the app to hear what's on the radio right now." path={`/c/${slug}`} />;
  }
  if (r.kind === "unavailable") {
    return <StatePanel title="Radio check…" body="We couldn't load this clip just now. Try again in a moment." path={`/c/${slug}`} />;
  }
  const v = toClipView(r.data);
  const where = placeLine(v.place, v.feedLabel);
  return (
    <main className="page">
      <SiteHeader />
      <p className="meta muted-on-base" style={{ margin: 0 }}>
        {v.frequency ? `${v.frequency} MHz · ` : ""}
        <time dateTime={v.fromIso}>{formatUtc(v.fromIso)}</time> · {v.durationLabel}
      </p>
      <h1 className="display">{v.place?.code ?? "ATC"} clip</h1>
      {where ? <p className="muted-on-base" style={{ marginTop: -6, fontWeight: 700 }}>{where}</p> : null}
      <ClipPlayer audioUrl={v.audioUrl} lines={v.lines} label={where || "clip"} />
      <div style={{ height: 22 }} />
      <OpenInApp path={`/c/${v.slug}`} />
      <SiteFooter />
    </main>
  );
}
