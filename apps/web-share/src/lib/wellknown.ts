import type { AppLinksConfig } from "./config";

// Web paths the apps claim. Keep in step with deepLinkForPath() and the apps' URL handlers.
export const APP_LINK_PATHS = ["/c/*", "/e/*", "/a/*"] as const;

export interface AppleAppSiteAssociation {
  applinks: {
    apps: [];
    details: Array<{
      appIDs: string[];
      components: Array<{ "/": string; comment: string }>;
      appID: string;
      paths: string[];
    }>;
  };
}

const COMMENTS: Record<(typeof APP_LINK_PATHS)[number], string> = {
  "/c/*": "Shared clip -> squelch://clip/{slug}",
  "/e/*": "Event -> squelch://event/{id}",
  "/a/*": "Airport or feed -> squelch://airport/{icao} or squelch://feed/{id}",
};

/**
 * apple-app-site-association. Emits the iOS 13+ `appIDs`/`components` form and, for each app id,
 * the legacy `appID`/`paths` form (older iOS ignores keys it does not know). `apps: []` is required
 * by the legacy format.
 */
export function buildAppleAppSiteAssociation(cfg: AppLinksConfig): AppleAppSiteAssociation {
  return {
    applinks: {
      apps: [],
      details: cfg.iosAppIds.map((appID) => ({
        appIDs: [appID],
        components: APP_LINK_PATHS.map((p) => ({ "/": p, comment: COMMENTS[p] })),
        appID,
        paths: [...APP_LINK_PATHS],
      })),
    },
  };
}

export interface AssetLinkStatement {
  relation: string[];
  target: { namespace: "android_app"; package_name: string; sha256_cert_fingerprints: string[] };
}

/** Digital Asset Links for Android App Links (autoVerify). Empty when not configured. */
export function buildAssetLinks(cfg: AppLinksConfig): AssetLinkStatement[] {
  if (!cfg.androidPackage || cfg.androidFingerprints.length === 0) return [];
  return [
    {
      relation: ["delegate_permission/common.handle_all_urls"],
      target: {
        namespace: "android_app",
        package_name: cfg.androidPackage,
        sha256_cert_fingerprints: cfg.androidFingerprints,
      },
    },
  ];
}

/** Headers for both association files: JSON, no redirect, cacheable for an hour. */
export const WELL_KNOWN_HEADERS = {
  "Content-Type": "application/json",
  "Cache-Control": "public, max-age=3600",
  "X-Content-Type-Options": "nosniff",
} as const;
