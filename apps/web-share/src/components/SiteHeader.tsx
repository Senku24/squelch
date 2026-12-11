import Link from "next/link";
import { APP_NAME } from "@/lib/brand";

export function SiteHeader() {
  return (
    <header className="topbar">
      <Link href="/" className="wordmark">
        {APP_NAME}
      </Link>
    </header>
  );
}

export function SiteFooter() {
  return (
    <footer className="site">
      Audio from {APP_NAME}&apos;s own receivers. Transcripts are machine-generated and may contain errors.
    </footer>
  );
}
