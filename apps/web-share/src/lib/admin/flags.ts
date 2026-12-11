export const FLAG_KEY = /^[a-z0-9][a-z0-9_.-]{0,63}$/;

export type ParsedFlag = { ok: true; key: string; value: unknown } | { ok: false; error: string };

export function parseFlagForm(keyRaw: unknown, valueRaw: unknown): ParsedFlag {
  const key = typeof keyRaw === "string" ? keyRaw.trim() : "";
  if (!FLAG_KEY.test(key)) return { ok: false, error: "Key must be 1-64 chars: a-z, 0-9, dot, dash, underscore." };
  const text = typeof valueRaw === "string" ? valueRaw.trim() : "";
  if (!text) return { ok: false, error: "Value is required (JSON: true, 5, \"text\", {…})." };
  if (text.length > 10_000) return { ok: false, error: "Value is too large." };
  try {
    return { ok: true, key, value: JSON.parse(text) };
  } catch {
    return { ok: false, error: "Value must be valid JSON. Wrap text in double quotes." };
  }
}

export function formatFlagValue(v: unknown): string {
  return JSON.stringify(v, null, 2) ?? "null";
}
