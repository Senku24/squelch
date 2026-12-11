"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { AdminApiError, decideReview } from "@/lib/admin/api";
import { requireMutation } from "@/lib/admin/server";
import { isUuid } from "@/lib/deeplinks";

const BACK = "/admin/review";

export async function reviewAction(form: FormData): Promise<void> {
  const session = await requireMutation("reviewer", form, BACK);
  const eventId = String(form.get("event_id") ?? "");
  const decision = form.get("decision");
  if (!isUuid(eventId) || (decision !== "confirm" && decision !== "reject")) redirect(`${BACK}?status=invalid`);
  const title = String(form.get("title") ?? "").trim().slice(0, 70);
  const note = String(form.get("note") ?? "").trim().slice(0, 2000);
  let status: string = decision === "confirm" ? "confirmed" : "rejected";
  try {
    await decideReview(session, eventId, { decision, ...(title && decision === "confirm" ? { title } : {}), ...(note ? { note } : {}) });
  } catch (e) {
    status = e instanceof AdminApiError && e.status === 409 ? "conflict" : "api";
  }
  revalidatePath(BACK);
  redirect(`${BACK}?status=${status}`);
}
