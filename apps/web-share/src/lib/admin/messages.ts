// Status codes passed back to admin pages in the query string, mapped to fixed text (never echoed).
const MESSAGES: Record<string, { tone: "ok" | "error"; text: string }> = {
  confirmed: { tone: "ok", text: "Event confirmed. It will publish and notify subscribers." },
  rejected: { tone: "ok", text: "Event rejected." },
  conflict: { tone: "error", text: "Someone already decided this event, or it moved on. The queue is refreshed." },
  status_saved: { tone: "ok", text: "Feed status changed. The change is audit-logged." },
  not_allowed: { tone: "error", text: "That change isn't allowed for this feed." },
  reason_required: { tone: "error", text: "Give a reason for the kill switch (it is audit-logged)." },
  confirm_required: { tone: "error", text: "Tick the confirmation box first." },
  flag_saved: { tone: "ok", text: "Flag saved." },
  flag_invalid: { tone: "error", text: "Flag key or JSON value is invalid." },
  csrf: { tone: "error", text: "This form expired. Reload the page and try again." },
  api: { tone: "error", text: "The API refused or failed the request. Nothing was changed." },
  invalid: { tone: "error", text: "The form was incomplete." },
};

export function messageFor(code: string | string[] | undefined): { tone: "ok" | "error"; text: string } | null {
  const c = Array.isArray(code) ? code[0] : code;
  return c ? (MESSAGES[c] ?? null) : null;
}
