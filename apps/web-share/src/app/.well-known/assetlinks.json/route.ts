import { appLinksConfig } from "@/lib/config";
import { buildAssetLinks, WELL_KNOWN_HEADERS } from "@/lib/wellknown";

export const dynamic = "force-dynamic";

export function GET() {
  return new Response(JSON.stringify(buildAssetLinks(appLinksConfig())), { headers: WELL_KNOWN_HEADERS });
}
