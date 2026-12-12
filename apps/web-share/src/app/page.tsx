import { OpenInApp } from "@/components/OpenInApp";
import { SiteFooter, SiteHeader } from "@/components/SiteHeader";
import { APP_NAME } from "@/lib/brand";

export default function Home() {
  return (
    <main className="page">
      <SiteHeader />
      <h1 className="display">Live air traffic radio, with captions</h1>
      <p className="muted-on-base">
        Shared clips and events from {APP_NAME} open here. Get the app to listen live.
      </p>
      <OpenInApp path="/" />
      <SiteFooter />
    </main>
  );
}
