"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { listFeeds, setLegalStatus } from "@/lib/admin/api";
import { findAction } from "@/lib/admin/feeds";
import { requireMutation } from "@/lib/admin/server";
import { isUuid } from "@/lib/deeplinks";

const BACK = "/admin/feeds";

export async function feedStatusAction(form: FormData): Promise<void> {
  const session = await requireMutation("admin", form, BACK);
  const feedId = String(form.get("feed_id") ?? "");
  const actionId = String(form.get("action") ?? "");
  if (!isUuid(feedId)) redirect(`${BACK}?status=invalid`);
  if (form.get("confirmed") !== "yes") redirect(`${BACK}?status=confirm_required`);
  const reason = String(form.get("reason") ?? "").trim().slice(0, 500);

  let status = "status_saved";
  try {
    // Re-derive the allowed transition from fresh API data; never trust the rendered form.
    const feed = (await listFeeds(session)).find((f) => f.id === feedId);
    const action = feed ? findAction(feed, actionId) : null;
    if (!action) {
      status = "not_allowed";
    } else if (action.needsReason && reason.length < 3) {
      status = "reason_required";
    } else {
      await setLegalStatus(session, feedId, action.target, reason || undefined);
    }
  } catch {
    status = "api";
  }
  revalidatePath(BACK);
  redirect(`${BACK}?status=${status}`);
}
