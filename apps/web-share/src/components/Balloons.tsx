import type { LineView } from "@/lib/share";

export function Balloon({ line, active = false, emergency = false }: { line: LineView; active?: boolean; emergency?: boolean }) {
  const cls = ["balloon", `balloon--${line.role}`, active ? "balloon--active" : "", emergency ? "balloon--emergency" : ""].filter(Boolean).join(" ");
  return (
    <li className={cls} aria-current={active ? "true" : undefined}>
      <div className="balloon__head">
        <span className="balloon__dot" aria-hidden="true" />
        <span>{line.speaker}</span>
        <span className="balloon__time">{line.offsetLabel}</span>
      </div>
      <p className="balloon__text">
        <span className="sr-only">{line.speaker}: </span>
        {line.text}
      </p>
    </li>
  );
}

export function Balloons({ lines, activeKey, emergency }: { lines: LineView[]; activeKey?: string | null; emergency?: boolean }) {
  if (lines.length === 0) {
    return <p className="muted-on-base">No transcript for this moment yet.</p>;
  }
  return (
    <ol className="balloons" aria-label="Transcript">
      {lines.map((l) => (
        <Balloon key={l.key} line={l} active={l.key === activeKey} emergency={emergency && l.role === "pilot"} />
      ))}
    </ol>
  );
}
