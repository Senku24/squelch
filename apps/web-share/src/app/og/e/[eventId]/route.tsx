import { fetchShareEvent } from "@/lib/api";
import { ogCard, truncate } from "@/lib/og";
import { toEventView } from "@/lib/share";

export async function GET(_req: Request, { params }: { params: Promise<{ eventId: string }> }) {
  const { eventId } = await params;
  const r = await fetchShareEvent(eventId);
  if (r.kind !== "ok") return ogCard({ kicker: "ATC EVENT", title: "Live air traffic radio", quote: null, speaker: null });
  const v = toEventView(r.data);
  const kicker = [v.place?.code, v.typeLabel.toUpperCase()].filter(Boolean).join(" · ");
  return ogCard({ kicker, title: truncate(v.title, 70), quote: v.quote ? truncate(v.quote, 140) : null, speaker: null, emergency: v.emergency });
}
