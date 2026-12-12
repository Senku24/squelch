import { ImageResponse } from "next/og";
import { APP_NAME } from "./brand";

export const OG_SIZE = { width: 1200, height: 630 };

const INK = "#11131B";
const PAPER = "#FBF8F1";
const BASE = "#1C2440";

/** Comic OpenGraph card: navy page, paper panel with ink outline and hard shadow, one quote balloon. */
export function ogCard(p: { kicker: string; title: string; quote: string | null; speaker: string | null; emergency?: boolean }) {
  return new ImageResponse(
    (
      <div style={{ width: "100%", height: "100%", display: "flex", flexDirection: "column", background: BASE, padding: 56, color: PAPER }}>
        <div style={{ display: "flex", alignItems: "center", justifyContent: "space-between" }}>
          <div style={{ fontSize: 44, fontWeight: 800, letterSpacing: 1, textShadow: `4px 4px 0 #070910` }}>{APP_NAME}</div>
          <div
            style={{
              display: "flex",
              fontSize: 26,
              fontWeight: 800,
              padding: "6px 16px",
              borderRadius: 10,
              border: `3px solid ${INK}`,
              background: p.emergency ? "#FF4A3D" : "#33DCCB",
              color: p.emergency ? "#FFFFFF" : INK,
            }}
          >
            {p.kicker}
          </div>
        </div>
        <div style={{ display: "flex", marginTop: 36, fontSize: 64, fontWeight: 800, lineHeight: 1.05, textShadow: `5px 5px 0 #070910` }}>{p.title}</div>
        {p.quote ? (
          <div
            style={{
              display: "flex",
              flexDirection: "column",
              marginTop: 40,
              maxWidth: 960,
              background: PAPER,
              color: INK,
              border: `5px solid ${INK}`,
              borderRadius: 32,
              boxShadow: `8px 8px 0 #070910`,
              padding: "22px 30px",
            }}
          >
            {p.speaker ? <div style={{ display: "flex", fontSize: 24, fontWeight: 800, color: "#5D6475" }}>{p.speaker.toUpperCase()}</div> : null}
            <div style={{ display: "flex", fontSize: 40, fontWeight: 700, lineHeight: 1.25 }}>{p.quote}</div>
          </div>
        ) : null}
      </div>
    ),
    OG_SIZE,
  );
}

export function truncate(s: string, n: number): string {
  return s.length > n ? `${s.slice(0, n - 1).trimEnd()}…` : s;
}
