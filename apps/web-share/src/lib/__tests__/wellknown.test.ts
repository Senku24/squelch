import { describe, expect, it } from "vitest";
import { appLinksConfig } from "../config";
import { deepLinkForPath } from "../deeplinks";
import { buildAppleAppSiteAssociation, buildAssetLinks } from "../wellknown";

const FP = "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99";

describe("apple-app-site-association", () => {
  it("claims /c, /e and /a for every configured bundle", () => {
    const aasa = buildAppleAppSiteAssociation(appLinksConfig({ IOS_TEAM_ID: "abcde12345", IOS_BUNDLE_IDS: "com.example.squelch, com.example.squelch.beta" }));
    expect(aasa.applinks.apps).toEqual([]);
    expect(aasa.applinks.details.map((d) => d.appID)).toEqual(["ABCDE12345.com.example.squelch", "ABCDE12345.com.example.squelch.beta"]);
    const d = aasa.applinks.details[0]!;
    expect(d.appIDs).toEqual(["ABCDE12345.com.example.squelch"]);
    expect(d.components.map((c) => c["/"])).toEqual(["/c/*", "/e/*", "/a/*"]);
    expect(d.paths).toEqual(["/c/*", "/e/*", "/a/*"]);
  });

  it("serves no app ids when the team id is invalid or missing", () => {
    expect(buildAppleAppSiteAssociation(appLinksConfig({ IOS_TEAM_ID: "bad", IOS_BUNDLE_IDS: "com.example.app" })).applinks.details).toEqual([]);
    expect(buildAppleAppSiteAssociation(appLinksConfig({})).applinks.details).toEqual([]);
  });

  it("drops malformed bundle ids", () => {
    const aasa = buildAppleAppSiteAssociation(appLinksConfig({ IOS_TEAM_ID: "ABCDE12345", IOS_BUNDLE_IDS: "nodots,com.ok.app,bad id" }));
    expect(aasa.applinks.details.map((d) => d.appID)).toEqual(["ABCDE12345.com.ok.app"]);
  });
});

describe("assetlinks.json", () => {
  it("emits one handle_all_urls statement with normalised, de-duplicated fingerprints", () => {
    const links = buildAssetLinks(
      appLinksConfig({ ANDROID_PACKAGE_NAME: "com.example.squelch", ANDROID_SHA256_CERT_FINGERPRINTS: `${FP.toLowerCase()},${FP}, not-a-fingerprint` }),
    );
    expect(links).toEqual([
      {
        relation: ["delegate_permission/common.handle_all_urls"],
        target: { namespace: "android_app", package_name: "com.example.squelch", sha256_cert_fingerprints: [FP] },
      },
    ]);
  });

  it("is an empty array without a valid package or fingerprint", () => {
    expect(buildAssetLinks(appLinksConfig({ ANDROID_PACKAGE_NAME: "com.example.squelch" }))).toEqual([]);
    expect(buildAssetLinks(appLinksConfig({ ANDROID_PACKAGE_NAME: "nope", ANDROID_SHA256_CERT_FINGERPRINTS: FP }))).toEqual([]);
  });
});

describe("deep links", () => {
  it("maps share paths to the app scheme", () => {
    expect(deepLinkForPath("/c/Ab3_x-9")).toBe("squelch://clip/Ab3_x-9");
    expect(deepLinkForPath("/e/0193B0F2-7C1E-7A10-9A2B-3C4D5E6F7A8B")).toBe("squelch://event/0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b");
    expect(deepLinkForPath("/a/0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b")).toBe("squelch://feed/0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b");
    expect(deepLinkForPath("/a/ksfo", "other://")).toBe("other://airport/KSFO");
  });

  it("rejects anything else", () => {
    for (const p of ["/", "/c/", "/c/a", "/c/x/y", "/e/not-a-uuid", "/a/TOOLONG", "/x/abc", "/c/<script>"]) {
      expect(deepLinkForPath(p)).toBeNull();
    }
  });
});
