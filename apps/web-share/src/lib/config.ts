// Runtime configuration, read from the environment at request time (never baked into the build).
// Pure parsing lives here so tests can pass a plain object instead of process.env.

export type Env = Record<string, string | undefined>;

export interface PublicConfig {
  apiBaseUrl: string;
  siteUrl: string;
  appScheme: string;
  iosAppStoreUrl: string | null;
  androidPlayStoreUrl: string | null;
}

export interface AppLinksConfig {
  iosAppIds: string[]; // "TEAMID.bundle.id"
  androidPackage: string | null;
  androidFingerprints: string[];
}

const TEAM_ID = /^[A-Z0-9]{10}$/;
const BUNDLE_ID = /^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$/;
const ANDROID_PACKAGE = /^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z][a-zA-Z0-9_]*)+$/;
const SHA256_FINGERPRINT = /^([0-9A-F]{2}:){31}[0-9A-F]{2}$/;

function list(v: string | undefined): string[] {
  return (v ?? "")
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
}

function stripSlash(u: string): string {
  return u.replace(/\/+$/, "");
}

function httpUrlOrNull(v: string | undefined): string | null {
  if (!v) return null;
  try {
    const u = new URL(v);
    return u.protocol === "https:" || u.protocol === "http:" ? u.toString() : null;
  } catch {
    return null;
  }
}

export function publicConfig(env: Env = process.env): PublicConfig {
  return {
    apiBaseUrl: stripSlash(env.API_BASE_URL || "http://localhost:8080/v1"),
    siteUrl: stripSlash(env.SITE_URL || "http://localhost:3100"),
    appScheme: (env.APP_SCHEME || "squelch").replace(/:\/*$/, ""),
    iosAppStoreUrl: httpUrlOrNull(env.IOS_APP_STORE_URL),
    androidPlayStoreUrl: httpUrlOrNull(env.ANDROID_PLAY_STORE_URL),
  };
}

/**
 * Universal / app link identities. Invalid entries are dropped rather than served: a malformed
 * association file silently breaks links for every user, so a bad value must not reach it.
 */
export function appLinksConfig(env: Env = process.env): AppLinksConfig {
  const teamId = (env.IOS_TEAM_ID ?? "").trim().toUpperCase();
  const bundles = list(env.IOS_BUNDLE_IDS).filter((b) => BUNDLE_ID.test(b));
  const iosAppIds = TEAM_ID.test(teamId) ? bundles.map((b) => `${teamId}.${b}`) : [];

  const pkg = (env.ANDROID_PACKAGE_NAME ?? "").trim();
  const fingerprints = list(env.ANDROID_SHA256_CERT_FINGERPRINTS)
    .map((f) => f.toUpperCase())
    .filter((f) => SHA256_FINGERPRINT.test(f));

  return {
    iosAppIds,
    androidPackage: ANDROID_PACKAGE.test(pkg) ? pkg : null,
    androidFingerprints: [...new Set(fingerprints)],
  };
}
