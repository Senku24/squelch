import { fetchShareClip } from "@/lib/api";
import { ogCard, truncate } from "@/lib/og";
import { placeLine, toClipView } from "@/lib/share";

export async function GET(_req: Request, { params }: { params: Promise<{ slug: string }> }) {
  const { slug } = await params;
  const r = await fetchShareClip(slug);
  if (r.kind !== "ok") return ogCard({ kicker: "ATC CLIP", title: "Live air traffic radio", quote: null, speaker: null });
  const v = toClipView(r.data);
  const first = v.lines[0];
  return ogCard({
    kicker: v.place?.code ? `${v.place.code} · CLIP` : "ATC CLIP",
    title: truncate(placeLine(v.place, v.feedLabel) || "Air traffic control", 60),
    quote: first ? truncate(first.text, 140) : null,
    speaker: first?.speaker ?? null,
  });
}
