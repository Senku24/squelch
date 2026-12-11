import { AdminShell } from "@/components/AdminShell";
import { listFlags } from "@/lib/admin/api";
import { formatFlagValue } from "@/lib/admin/flags";
import { csrfToken, requireRole } from "@/lib/admin/server";
import { formatUtc } from "@/lib/share";
import type { Flag } from "@/lib/types";
import { flagAction } from "./actions";

type Props = { searchParams: Promise<Record<string, string | string[] | undefined>> };

export const dynamic = "force-dynamic";

function FlagForm({ csrf, flag }: { csrf: string; flag?: Flag }) {
  const id = flag ? `flag-${flag.key}` : "flag-new";
  return (
    <form action={flagAction} className="panel" aria-label={flag ? `Edit ${flag.key}` : "New flag"}>
      <input type="hidden" name="csrf" value={csrf} />
      {flag ? (
        <>
          <input type="hidden" name="key" value={flag.key} />
          <div className="row">
            <span className="code" style={{ fontSize: 22 }}>{flag.key}</span>
            <span className="spacer" />
            {flag.updated_at ? <span className="meta">updated {formatUtc(flag.updated_at)}</span> : null}
          </div>
        </>
      ) : (
        <div className="field">
          <label htmlFor={`${id}-key`}>New flag key</label>
          <input id={`${id}-key`} name="key" type="text" required pattern="[a-z0-9][a-z0-9_.\-]{0,63}" placeholder="e.g. free_delay_seconds" />
        </div>
      )}
      <div className="field">
        <label htmlFor={`${id}-value`}>Value (JSON)</label>
        <textarea id={`${id}-value`} name="value" required defaultValue={flag ? formatFlagValue(flag.value) : ""} spellCheck={false} />
      </div>
      <div className="btn-row">
        <button className="btn btn--primary btn--small" type="submit">
          {flag ? "Save flag" : "Add flag"}
        </button>
      </div>
    </form>
  );
}

export default async function FlagsPage({ searchParams }: Props) {
  const session = await requireRole("admin", "/admin/flags");
  const sp = await searchParams;
  const csrf = await csrfToken(session);
  let flags: Flag[] | null = null;
  try {
    flags = await listFlags(session);
  } catch {
    flags = null;
  }
  return (
    <AdminShell session={session} csrf={csrf} tab="flags" status={sp.status ?? sp.error}>
      <h1 className="section-title">Flags</h1>
      <p className="muted-on-base" style={{ marginTop: 0 }}>Every change is audit-logged. Values are JSON.</p>
      {flags === null ? (
        <div className="caption-box notice" role="alert">
          <b>Heads up…</b>Couldn&apos;t load flags from the API. Reload to retry.
        </div>
      ) : (
        <div className="grid">
          {flags.map((f) => (
            <FlagForm key={f.key} csrf={csrf} flag={f} />
          ))}
        </div>
      )}
      <h2 className="section-title">Add a flag</h2>
      <FlagForm csrf={csrf} />
    </AdminShell>
  );
}
