import { redirect } from "next/navigation";
import { hasRole } from "@/lib/admin/guard";
import { requireRole } from "@/lib/admin/server";

export default async function AdminHome() {
  const s = await requireRole("reviewer", "/admin");
  redirect(hasRole(s.roles, "reviewer") ? "/admin/review" : "/admin/forbidden");
}
