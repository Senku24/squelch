import type { Metadata, Viewport } from "next";
import { Bangers, Inter } from "next/font/google";
import { publicConfig } from "@/lib/config";
import { APP_NAME } from "@/lib/brand";
import "./globals.css";

// Every page reads runtime env (API_BASE_URL, SITE_URL, store links) or the admin cookie, so nothing is
// prerendered at build time; share data is still cached per fetch (SHARE_REVALIDATE_SECONDS).
export const dynamic = "force-dynamic";

const display = Bangers({ weight: "400", subsets: ["latin"], variable: "--font-display", display: "swap" });
const text = Inter({ subsets: ["latin"], variable: "--font-text", display: "swap" });

export function generateMetadata(): Metadata {
  return {
    metadataBase: new URL(publicConfig().siteUrl),
    title: { default: `${APP_NAME}: live air traffic radio`, template: `%s · ${APP_NAME}` },
    description: `Shared moments from live air traffic control radio, with transcripts. Listen in the ${APP_NAME} app.`,
    applicationName: APP_NAME,
  };
}

export const viewport: Viewport = { themeColor: "#1C2440", colorScheme: "dark" };

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en" className={`${display.variable} ${text.variable}`}>
      <body>{children}</body>
    </html>
  );
}
