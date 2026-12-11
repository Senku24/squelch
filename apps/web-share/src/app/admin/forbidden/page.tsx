import Link from "next/link";
import { StatePanel } from "@/components/StatePanel";

export default function Forbidden() {
  return (
    <>
      <StatePanel title="Not cleared for this" body="Your SSO account doesn't have the admin or reviewer role. Ask an admin to grant it, then sign in again." />
      <p className="page" style={{ paddingTop: 0 }}>
        <Link className="btn" href="/admin/signin">
          Sign in with another account
        </Link>
      </p>
    </>
  );
}
