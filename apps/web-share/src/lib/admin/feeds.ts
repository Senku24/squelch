// Which legal-status changes the admin UI offers for a feed. Market rules (docs/MARKETS_AND_LEGAL.md):
// - UK and India never have audio feeds; if one ever appears it gets no actions at all.
// - Going live from pending_legal is a Canada-only flip (counsel sign-off). US feeds are not flipped here.
// - Any US/CA feed can be killed (disabled, reason required) and re-enabled. Re-enabling a Canadian
//   feed returns it to pending_legal so it needs a fresh, explicit legal flip.
import type { AdminFeed } from "../types";

export type LegalStatus = AdminFeed["legal_status"];

export interface FeedAction {
  id: "go_live" | "disable" | "enable";
  label: string;
  target: LegalStatus;
  needsReason: boolean;
  confirm: string;
}

export function feedActions(f: Pick<AdminFeed, "market" | "legal_status" | "label">): FeedAction[] {
  if (f.market !== "US" && f.market !== "CA") return [];
  const out: FeedAction[] = [];
  if (f.legal_status === "pending_legal" && f.market === "CA") {
    out.push({
      id: "go_live",
      label: "Approve legal and go live",
      target: "live",
      needsReason: false,
      confirm: `Counsel has signed off and ${f.label} may stream publicly.`,
    });
  }
  if (f.legal_status !== "disabled") {
    out.push({
      id: "disable",
      label: "Kill switch: disable",
      target: "disabled",
      needsReason: true,
      confirm: `Stop ${f.label} now. New stream URLs stop immediately and playback ends within 60 s.`,
    });
  } else {
    out.push({
      id: "enable",
      label: f.market === "CA" ? "Re-enable (back to pending legal)" : "Re-enable",
      target: f.market === "CA" ? "pending_legal" : "live",
      needsReason: false,
      confirm: `Turn ${f.label} back on.`,
    });
  }
  return out;
}

export function findAction(f: Pick<AdminFeed, "market" | "legal_status" | "label">, id: string): FeedAction | null {
  return feedActions(f).find((a) => a.id === id) ?? null;
}

export function visibleFeeds<T extends Pick<AdminFeed, "market">>(feeds: T[]): T[] {
  // Never list UK/IN rows as manageable feeds (they must not exist; the schema forbids them).
  return feeds.filter((f) => f.market === "US" || f.market === "CA");
}
