import { APP_NAME } from "@/lib/brand";
import { publicConfig } from "@/lib/config";
import { deepLinkForPath } from "@/lib/deeplinks";

/**
 * "Open in app" plus store buttons. When the app is installed, iOS/Android open the universal link
 * before this page loads; this block covers browsers where it did not (in-app browsers, desktop).
 */
export function OpenInApp({ path }: { path: string }) {
  const cfg = publicConfig();
  const deepLink = deepLinkForPath(path, cfg.appScheme);
  return (
    <section className="panel" aria-labelledby="open-in-app">
      <h2 id="open-in-app" className="code" style={{ fontSize: 24 }}>
        Hear it live in {APP_NAME}
      </h2>
      <p className="muted" style={{ margin: "4px 0 0", fontWeight: 600, fontSize: 14 }}>
        Live airband audio with captions on a night map. Free to use.
      </p>
      <div className="btn-row">
        {deepLink ? (
          <a className="btn btn--primary" href={deepLink}>
            Open in app
          </a>
        ) : null}
        {cfg.iosAppStoreUrl ? (
          <a className="btn" href={cfg.iosAppStoreUrl} rel="noopener">
            Download on the App Store
          </a>
        ) : null}
        {cfg.androidPlayStoreUrl ? (
          <a className="btn" href={cfg.androidPlayStoreUrl} rel="noopener">
            Get it on Google Play
          </a>
        ) : null}
      </div>
    </section>
  );
}
