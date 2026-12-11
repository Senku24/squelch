import { describe, expect, it } from "vitest";
import { adminConfig } from "../admin/config";
import { csrfTokenFor, sameOrigin, verifyCsrf } from "../admin/csrf";
import { feedActions, visibleFeeds } from "../admin/feeds";
import { parseFlagForm } from "../admin/flags";
import { authorize, hasRole, rolesFromClaims, safeNextPath } from "../admin/guard";
import { pkceChallenge } from "../admin/oidc";
import { openSession, sealSession, type AdminSession } from "../admin/session";

const SECRET = "test-secret-test-secret-test-secret-123";
const NOW = 1_800_000_000;

function session(over: Partial<AdminSession> = {}): AdminSession {
  return { sid: "sid-1", sub: "u1", name: "Ada", email: null, roles: ["admin"], accessToken: "at", dev: false, exp: NOW + 3600, ...over };
}

describe("authorize", () => {
  it("requires a session", () => {
    expect(authorize(null, "reviewer", { production: true, now: NOW })).toEqual({ ok: false, reason: "no_session" });
  });
  it("rejects expired sessions", () => {
    expect(authorize(session({ exp: NOW }), "reviewer", { production: false, now: NOW })).toMatchObject({ ok: false, reason: "expired" });
  });
  it("refuses dev-bypass sessions in production", () => {
    const s = session({ dev: true });
    expect(authorize(s, "admin", { production: true, now: NOW })).toMatchObject({ ok: false, reason: "dev_in_production" });
    expect(authorize(s, "admin", { production: false, now: NOW })).toMatchObject({ ok: true });
  });
  it("lets reviewers into the queue only; admin implies reviewer", () => {
    const reviewer = session({ roles: ["reviewer"] });
    expect(authorize(reviewer, "reviewer", { production: true, now: NOW }).ok).toBe(true);
    expect(authorize(reviewer, "admin", { production: true, now: NOW })).toMatchObject({ ok: false, reason: "forbidden" });
    expect(hasRole(["admin"], "reviewer")).toBe(true);
    expect(authorize(session({ roles: [] }), "reviewer", { production: true, now: NOW })).toMatchObject({ ok: false, reason: "forbidden" });
  });
});

describe("dev bypass config", () => {
  it("drops ADMIN_DEV_TOKEN when NODE_ENV=production", () => {
    expect(adminConfig({ NODE_ENV: "production", ADMIN_DEV_TOKEN: "dev-token-dev-token-1234" }).devToken).toBeNull();
    expect(adminConfig({ NODE_ENV: "development", ADMIN_DEV_TOKEN: "dev-token-dev-token-1234" }).devToken).toBe("dev-token-dev-token-1234");
  });
  it("ignores short dev tokens and short session secrets", () => {
    expect(adminConfig({ ADMIN_DEV_TOKEN: "short" }).devToken).toBeNull();
    expect(adminConfig({ ADMIN_SESSION_SECRET: "short" }).sessionSecret).toBeNull();
  });
});

describe("session cookie", () => {
  it("round-trips through encryption and rejects tampering or the wrong key", async () => {
    const s = session({ exp: Math.floor(Date.now() / 1000) + 600 });
    const sealed = await sealSession(s, SECRET);
    expect(sealed).not.toContain("at\"");
    expect(await openSession(sealed, SECRET)).toEqual(s);
    expect(await openSession(sealed, `${SECRET}x`)).toBeNull();
    expect(await openSession(`${sealed.slice(0, -4)}AAAA`, SECRET)).toBeNull();
    expect(await openSession(undefined, SECRET)).toBeNull();
  });
  it("rejects expired cookies", async () => {
    const sealed = await sealSession(session({ exp: Math.floor(Date.now() / 1000) - 60 }), SECRET);
    expect(await openSession(sealed, SECRET)).toBeNull();
  });
});

describe("csrf", () => {
  it("binds tokens to the session id", async () => {
    const t = await csrfTokenFor("sid-1", SECRET);
    expect(await verifyCsrf(t, "sid-1", SECRET)).toBe(true);
    expect(await verifyCsrf(t, "sid-2", SECRET)).toBe(false);
    expect(await verifyCsrf(undefined, "sid-1", SECRET)).toBe(false);
  });
  it("checks the Origin header", () => {
    expect(sameOrigin("https://share.example", "https://share.example", "http://internal:3100/admin/auth/logout")).toBe(true);
    expect(sameOrigin("https://evil.example", "https://share.example", "http://internal:3100/x")).toBe(false);
    expect(sameOrigin(null, "https://share.example", "https://share.example/x")).toBe(false);
  });
});

describe("roles and redirects", () => {
  it("reads roles from arrays, strings, nested claims and realm_access", () => {
    expect(rolesFromClaims({ roles: ["admin", "viewer"] }, "roles")).toEqual(["admin"]);
    expect(rolesFromClaims({ groups: "reviewer other" }, "groups")).toEqual(["reviewer"]);
    expect(rolesFromClaims({ app: { roles: ["reviewer"] } }, "app.roles")).toEqual(["reviewer"]);
    expect(rolesFromClaims({ realm_access: { roles: ["admin"] } }, "roles")).toEqual(["admin"]);
    expect(rolesFromClaims({}, "roles")).toEqual([]);
  });
  it("only allows same-site /admin destinations", () => {
    expect(safeNextPath("/admin/feeds?x=1")).toBe("/admin/feeds?x=1");
    for (const bad of ["https://evil.example/admin", "//evil.example/admin", "/\\evil", "/c/abc", null, ""]) {
      expect(safeNextPath(bad)).toBe("/admin");
    }
  });
  it("computes the RFC 7636 S256 challenge", async () => {
    expect(await pkceChallenge("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")).toBe("E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM");
  });
});

describe("feed actions", () => {
  it("offers the legal flip for Canada only", () => {
    expect(feedActions({ market: "CA", legal_status: "pending_legal", label: "YYZ Tower" }).map((a) => a.id)).toEqual(["go_live", "disable"]);
    expect(feedActions({ market: "US", legal_status: "pending_legal", label: "SFO Tower" }).map((a) => a.id)).toEqual(["disable"]);
  });
  it("never offers anything for UK or India and hides them", () => {
    expect(feedActions({ market: "UK", legal_status: "pending_legal", label: "EGLL" })).toEqual([]);
    expect(feedActions({ market: "IN", legal_status: "disabled", label: "VABB" })).toEqual([]);
    expect(visibleFeeds([{ market: "US" }, { market: "UK" }, { market: "IN" }, { market: "CA" }]).map((f) => f.market)).toEqual(["US", "CA"]);
  });
  it("kill switch needs a reason; re-enabling Canada goes back to pending legal", () => {
    const [kill] = feedActions({ market: "US", legal_status: "live", label: "SFO Tower" });
    expect(kill).toMatchObject({ id: "disable", target: "disabled", needsReason: true });
    expect(feedActions({ market: "US", legal_status: "disabled", label: "SFO Tower" })[0]).toMatchObject({ id: "enable", target: "live" });
    expect(feedActions({ market: "CA", legal_status: "disabled", label: "YYZ Tower" })[0]).toMatchObject({ id: "enable", target: "pending_legal" });
  });
});

describe("flag form", () => {
  it("parses JSON values and validates keys", () => {
    expect(parseFlagForm("free_delay_seconds", "60")).toEqual({ ok: true, key: "free_delay_seconds", value: 60 });
    expect(parseFlagForm("x", '{"a":true}')).toEqual({ ok: true, key: "x", value: { a: true } });
    expect(parseFlagForm("Bad Key", "1").ok).toBe(false);
    expect(parseFlagForm("ok", "not json").ok).toBe(false);
    expect(parseFlagForm("ok", "").ok).toBe(false);
  });
});
