// Share-page view models. The API already returns a privacy-safe projection (contracts ShareClip /
// ShareEvent); this layer is the second line of defence: it copies only whitelisted fields, so any
// field the API might add later (icao24, registration, owner, position, blocked flags) can never be
// rendered by a share page or its OpenGraph image.
import type { ShareAirport, ShareClip, ShareEvent, ShareFeed, ShareTransmission } from "./types";

export interface LineView {
  key: string;
  role: "atc" | "pilot" | "unknown";
  speaker: string;
  text: string;
  offsetMs: number;
  offsetLabel: string;
}

export interface PlaceView {
  code: string; // IATA when present, else ICAO
  icao: string;
  name: string;
  city: string;
  market: "US" | "CA" | "UK" | "IN" | null;
}

export interface ClipView {
  slug: string;
  ready: boolean;
  audioUrl: string | null;
  feedLabel: string | null;
  frequency: string | null;
  place: PlaceView | null;
  fromIso: string;
  toIso: string;
  durationLabel: string;
  expiresIso: string;
  lines: LineView[];
}

export interface EventView {
  id: string;
  typeLabel: string;
  severity: "low" | "medium" | "high";
  emergency: boolean;
  title: string;
  summary: string | null;
  quote: string | null;
  feedLabel: string | null;
  place: PlaceView | null;
  detectedIso: string;
  viewCount: number | null;
  lines: LineView[];
}

const MAX_TEXT = 500;
const MAX_LINES = 60;
const EXCERPT_LINES = 6;

const EVENT_TYPE_LABELS: Record<ShareEvent["type"], string> = {
  emergency: "Emergency",
  hijack: "Security alert",
  radio_failure: "Radio failure",
  go_around: "Go-around",
  bird_strike: "Bird strike",
  runway_incursion: "Runway incursion",
  medical: "Medical",
  diversion: "Diversion",
  tfr: "Airspace restriction",
  laser: "Laser strike",
  banter: "Banter",
};
const EMERGENCY_TYPES = new Set<ShareEvent["type"]>(["emergency", "hijack", "radio_failure", "medical"]);

function str(v: unknown, max = MAX_TEXT): string | null {
  if (typeof v !== "string") return null;
  const t = v.replace(/\s+/g, " ").trim();
  return t ? t.slice(0, max) : null;
}

/** Signed audio/video URLs must be https (http allowed only for the local dev stack). */
export function safeMediaUrl(v: unknown, allowHttp = process.env.NODE_ENV !== "production"): string | null {
  if (typeof v !== "string") return null;
  try {
    const u = new URL(v);
    if (u.protocol === "https:" || (allowHttp && u.protocol === "http:")) return u.toString();
  } catch {
    // fall through
  }
  return null;
}

export function formatOffset(ms: number): string {
  const total = Math.max(0, Math.floor(ms / 1000));
  const m = Math.floor(total / 60);
  const s = total % 60;
  return `${m}:${String(s).padStart(2, "0")}`;
}

function durationLabel(fromIso: string, toIso: string): string {
  const ms = Date.parse(toIso) - Date.parse(fromIso);
  return Number.isFinite(ms) && ms > 0 ? formatOffset(ms) : "0:00";
}

export function toPlace(a: ShareAirport | undefined | null): PlaceView | null {
  if (!a) return null;
  const icao = str(a.icao, 4);
  const name = str(a.name, 120);
  if (!icao || !name) return null;
  const market = a.market === "US" || a.market === "CA" || a.market === "UK" || a.market === "IN" ? a.market : null;
  return { code: str(a.iata, 3) ?? icao, icao, name, city: str(a.city, 80) ?? "", market };
}

function feedLabel(f: ShareFeed | undefined | null): string | null {
  return f ? str(f.label, 60) : null;
}

export function toLines(txs: ShareTransmission[] | undefined | null, max = MAX_LINES): LineView[] {
  if (!Array.isArray(txs)) return [];
  const out: LineView[] = [];
  for (const t of txs) {
    const text = str(t?.text);
    if (!text) continue;
    const role = t.speaker_role === "atc" || t.speaker_role === "pilot" ? t.speaker_role : "unknown";
    // speaker_label is the only identity a share page shows: a facility name or the spoken callsign.
    // The API nulls it for blocked aircraft; we never fall back to any other identifier.
    const label = str(t.speaker_label, 24);
    const speaker = label ?? (role === "atc" ? "ATC" : role === "pilot" ? "Pilot" : "Radio");
    const offset = typeof t.offset_ms === "number" && Number.isFinite(t.offset_ms) ? t.offset_ms : 0;
    out.push({ key: `${offset}-${out.length}`, role, speaker, text, offsetMs: offset, offsetLabel: formatOffset(offset) });
    if (out.length >= max) break;
  }
  return out;
}

export function toClipView(c: ShareClip): ClipView {
  return {
    slug: c.slug,
    ready: c.status === "ready",
    audioUrl: c.status === "ready" ? safeMediaUrl(c.audio_url) : null,
    feedLabel: feedLabel(c.feed),
    frequency: c.feed ? str(c.feed.frequency_mhz, 10) : null,
    place: toPlace(c.airport),
    fromIso: c.from,
    toIso: c.to,
    durationLabel: durationLabel(c.from, c.to),
    expiresIso: c.expires_at,
    lines: toLines(c.transmissions),
  };
}

export function toEventView(e: ShareEvent): EventView {
  return {
    id: e.id,
    typeLabel: EVENT_TYPE_LABELS[e.type] ?? "Event",
    severity: e.severity === "high" || e.severity === "medium" ? e.severity : "low",
    emergency: EMERGENCY_TYPES.has(e.type) || e.severity === "high",
    title: str(e.title, 70) ?? EVENT_TYPE_LABELS[e.type] ?? "Event",
    summary: str(e.summary, 140),
    quote: str(e.quote, 140),
    feedLabel: feedLabel(e.feed),
    place: toPlace(e.airport),
    detectedIso: e.published_at ?? e.detected_at,
    viewCount: typeof e.view_count === "number" && e.view_count >= 0 ? e.view_count : null,
    lines: toLines(e.transcript, EXCERPT_LINES),
  };
}

export function placeLine(p: PlaceView | null, feed: string | null): string {
  return [p ? `${p.code} · ${p.name}` : null, feed].filter(Boolean).join(" · ");
}

export function formatUtc(iso: string): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return "";
  return new Intl.DateTimeFormat("en-US", {
    dateStyle: "medium",
    timeStyle: "short",
    timeZone: "UTC",
  }).format(d) + " UTC";
}
