import { appLinksConfig } from "@/lib/config";
import { buildAppleAppSiteAssociation, WELL_KNOWN_HEADERS } from "@/lib/wellknown";

// Served at the exact path, no extension, no redirect, application/json (Apple's CDN fetches it).
export const dynamic = "force-dynamic";

export function GET() {
  return new Response(JSON.stringify(buildAppleAppSiteAssociation(appLinksConfig())), { headers: WELL_KNOWN_HEADERS });
}
