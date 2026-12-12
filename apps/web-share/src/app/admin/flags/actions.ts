"use server";

import { revalidatePath } from "next/cache";
import { redirect } from "next/navigation";
import { setFlag } from "@/lib/admin/api";
import { parseFlagForm } from "@/lib/admin/flags";
import { requireMutation } from "@/lib/admin/server";

const BACK = "/admin/flags";

export async function flagAction(form: FormData): Promise<void> {
  const session = await requireMutation("admin", form, BACK);
  const parsed = parseFlagForm(form.get("key"), form.get("value"));
  if (!parsed.ok) redirect(`${BACK}?status=flag_invalid`);
  let status = "flag_saved";
  try {
    await setFlag(session, parsed.key, parsed.value);
  } catch {
    status = "api";
  }
  revalidatePath(BACK);
  redirect(`${BACK}?status=${status}`);
}
