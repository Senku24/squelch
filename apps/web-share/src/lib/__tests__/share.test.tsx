import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import { Balloons } from "@/components/Balloons";
import { toClipView, toEventView } from "../share";
import type { ShareClip, ShareEvent } from "../types";

// Fields a share page must never render, even if the API sent them by mistake.
const LEAKS = {
  icao24: "a1b2c3",
  registration: "N999PV",
  owner_name: "Jane Private Owner",
  operator_icao: "PVT",
  lat: 37.6188,
  lon: -122.375,
  blocked: true,
};

function clip(over: Partial<ShareClip> = {}): ShareClip {
  return {
    slug: "abc123",
    status: "ready",
    from: "2026-12-10T18:00:00Z",
    to: "2026-12-10T18:01:30Z",
    expires_at: "2099-01-01T00:00:00Z",
    audio_url: "https://cdn.example/clip.m4a?sig=x",
    feed: { label: "SFO Tower", kind: "tower", frequency_mhz: "120.500", ...LEAKS } as ShareClip["feed"],
    airport: { icao: "KSFO", iata: "SFO", name: "San Francisco Intl", city: "San Francisco", market: "US", ...LEAKS } as ShareClip["airport"],
    transmissions: [
      { offset_ms: 0, speaker_role: "atc", speaker_label: "SFO Tower", text: "United 574, runway 28L, cleared to land.", ...LEAKS },
      { offset_ms: 4200, speaker_role: "pilot", speaker_label: "UAL574", text: "Cleared to land 28L, United 574." },
      { offset_ms: 9000, speaker_role: "pilot", speaker_label: null, text: "Tower, request taxi to the north ramp.", ...LEAKS },
      { offset_ms: 12000, speaker_role: "pilot", speaker_label: "X", text: "   " },
    ] as ShareClip["transmissions"],
    ...LEAKS,
    ...over,
  } as ShareClip;
}

function event(over: Partial<ShareEvent> = {}): ShareEvent {
  return {
    id: "0193b0f2-7c1e-7a10-9a2b-3c4d5e6f7a8b",
    type: "bird_strike",
    severity: "high",
    title: "Bird strike on departure at SFO",
    summary: "Departing A320 reports a bird strike and returns.",
    quote: "We hit a couple of birds, request return.",
    detected_at: "2026-12-10T18:00:00Z",
    published_at: "2026-12-10T18:06:00Z",
    view_count: 1234,
    airport: { icao: "KSFO", iata: "SFO", name: "San Francisco Intl", city: "San Francisco", market: "US" },
    transcript: Array.from({ length: 10 }, (_, i) => ({ offset_ms: i * 1000, speaker_role: "atc" as const, speaker_label: "SFO Tower", text: `line ${i}` })),
    ...LEAKS,
    ...over,
  } as ShareEvent;
}

function assertNoLeaks(value: unknown) {
  const s = typeof value === "string" ? value : JSON.stringify(value);
  for (const v of ["a1b2c3", "N999PV", "Jane Private Owner", "PVT", "37.6188", "-122.375", "blocked"]) {
    expect(s).not.toContain(v);
  }
}

describe("toClipView", () => {
  it("keeps only whitelisted fields", () => {
    const v = toClipView(clip());
    assertNoLeaks(v);
    expect(Object.keys(v).sort()).toEqual(
      ["audioUrl", "durationLabel", "expiresIso", "feedLabel", "fromIso", "frequency", "lines", "place", "ready", "slug", "toIso"].sort(),
    );
    expect(v.place).toEqual({ code: "SFO", icao: "KSFO", name: "San Francisco Intl", city: "San Francisco", market: "US" });
    expect(v.durationLabel).toBe("1:30");
  });

  it("labels lines from speaker_label only and drops empty text", () => {
    const v = toClipView(clip());
    expect(v.lines.map((l) => [l.speaker, l.offsetLabel])).toEqual([
      ["SFO Tower", "0:00"],
      ["UAL574", "0:04"],
      ["Pilot", "0:09"], // blocked aircraft: label nulled by the API, never replaced by another identifier
    ]);
  });

  it("hides audio until ready and refuses non-http(s) media URLs", () => {
    expect(toClipView(clip({ status: "rendering" })).audioUrl).toBeNull();
    expect(toClipView(clip({ audio_url: "javascript:alert(1)" })).audioUrl).toBeNull();
  });

  it("renders transcript balloons without any private field", () => {
    const html = renderToStaticMarkup(<Balloons lines={toClipView(clip()).lines} />);
    assertNoLeaks(html);
    expect(html).toContain("cleared to land");
    expect(html).toContain("SFO Tower");
  });
});

describe("toEventView", () => {
  it("whitelists fields, caps the excerpt and flags emergencies", () => {
    const v = toEventView(event());
    assertNoLeaks(v);
    expect(v.lines).toHaveLength(6);
    expect(v.emergency).toBe(true);
    expect(v.typeLabel).toBe("Bird strike");
    expect(v.detectedIso).toBe("2026-12-10T18:06:00Z");
    expect(v.viewCount).toBe(1234);
  });

  it("truncates titles to 70 characters and falls back to the type label", () => {
    expect(toEventView(event({ title: "x".repeat(100) })).title).toHaveLength(70);
    expect(toEventView(event({ title: "  " })).title).toBe("Bird strike");
  });
});
