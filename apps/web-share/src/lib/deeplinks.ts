// Maps web share paths to the apps' custom-scheme deep links (IMPLEMENTATION.md WP13/14):
//   /c/{slug}  -> squelch://clip/{slug}
//   /e/{id}    -> squelch://event/{id}
//   /a/{uuid}  -> squelch://feed/{id}
//   /a/{icao}  -> squelch://airport/{icao}

const UUID = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
const SLUG = /^[A-Za-z0-9_-]{4,64}$/;
const ICAO = /^[A-Z0-9]{3,4}$/;

export function isUuid(v: string): boolean {
  return UUID.test(v);
}
export function isSlug(v: string): boolean {
  return SLUG.test(v);
}
export function isIcao(v: string): boolean {
  return ICAO.test(v);
}

export function deepLinkForPath(pathname: string, scheme = "squelch"): string | null {
  const [, kind, id, ...rest] = pathname.split("/");
  if (!kind || !id || rest.length > 0) return null;
  const s = scheme.replace(/:\/*$/, "");
  switch (kind) {
    case "c":
      return isSlug(id) ? `${s}://clip/${id}` : null;
    case "e":
      return isUuid(id) ? `${s}://event/${id.toLowerCase()}` : null;
    case "a": {
      if (isUuid(id)) return `${s}://feed/${id.toLowerCase()}`;
      const icao = id.toUpperCase();
      return isIcao(icao) ? `${s}://airport/${icao}` : null;
    }
    default:
      return null;
  }
}
