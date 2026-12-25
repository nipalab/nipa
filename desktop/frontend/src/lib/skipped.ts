import { translate } from "@/i18n";

const MAX_SHOWN = 3;

// withSkipped adds to an operation's message what it left out of the working
// copy because Windows cannot store the names; text itself when nothing was.
export function withSkipped(text: string, skipped?: string[] | null): string {
  if (!skipped?.length) return text;
  const more = skipped.length - MAX_SHOWN;
  const paths = skipped.slice(0, MAX_SHOWN).join(", ") + (more > 0 ? ` (+${more})` : "");
  return translate("skipped.message", { text, count: skipped.length, paths });
}
