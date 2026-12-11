"use client";

import { useRef, useState } from "react";
import type { LineView } from "@/lib/share";
import { Balloons } from "./Balloons";

/** Native audio player; the balloon being spoken is highlighted as the clip plays. */
export function ClipPlayer({ audioUrl, lines, label }: { audioUrl: string | null; lines: LineView[]; label: string }) {
  const ref = useRef<HTMLAudioElement>(null);
  const [activeKey, setActiveKey] = useState<string | null>(null);
  function onTime() {
    const ms = (ref.current?.currentTime ?? 0) * 1000;
    let key: string | null = null;
    for (const l of lines) if (l.offsetMs <= ms) key = l.key;
    if (key !== activeKey) setActiveKey(key);
  }

  return (
    <>
      <div className="panel">
        {audioUrl ? (
          <div className="audio-shell">
            <audio ref={ref} className="audio" controls preload="none" src={audioUrl} onTimeUpdate={onTime} aria-label={`Play ${label}`}>
              Your browser cannot play this audio.
            </audio>
          </div>
        ) : (
          <p className="meta" style={{ margin: 0 }}>
            Audio is still being prepared. Check back in a minute, or open the app.
          </p>
        )}
      </div>
      <h2 className="section-title">Transcript</h2>
      <Balloons lines={lines} activeKey={activeKey} />
    </>
  );
}
