import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { OpenInApp } from "@/components/OpenInApp";
import { SiteFooter, SiteHeader } from "@/components/SiteHeader";
import { APP_NAME } from "@/lib/brand";
import { deepLinkForPath, isUuid } from "@/lib/deeplinks";

type Props = { params: Promise<{ id: string }> };

export const metadata: Metadata = { title: "Listen live", robots: { index: false } };

/** Landing for airport / feed universal links when the app is not installed. */
export default async function AirportLink({ params }: Props) {
  const { id } = await params;
  const path = `/a/${id}`;
  if (!deepLinkForPath(path)) notFound();
  const label = isUuid(id) ? "this channel" : id.toUpperCase();
  return (
    <main className="page">
      <SiteHeader />
      <h1 className="display">Listen to {label} in {APP_NAME}</h1>
      <p className="muted-on-base">Live tower and approach audio with captions opens in the app.</p>
      <OpenInApp path={path} />
      <SiteFooter />
    </main>
  );
}
