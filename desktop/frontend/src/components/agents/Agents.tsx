import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Download, RefreshCw, SquareTerminal } from "lucide-react";
import { desktop, type CommandLine, type SkillState } from "@/api/desktop";
import { Button } from "@/components/ui/button";
import { Group } from "@/components/settings/SettingsLayout";
import { errorMessage } from "@/lib/utils";
import { useTranslation } from "react-i18next";
import { translate } from "@/i18n";

type Notify = (message: string, tone?: "error" | "success") => void;

export const commandLineKey = ["command-line"] as const;
// An empty root is the skill in the home folder, used in every project.
export const skillKey = (root: string) => ["agent-skill", root] as const;

function Line({ label, description, children }: { label: string; description: ReactNode; children?: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-6">
      <div className="min-w-0">
        <p className="font-medium text-foreground">{label}</p>
        <p role="status" className="mt-0.5 break-words leading-relaxed text-muted-foreground">
          {description}
        </p>
      </div>
      {children && <div className="flex shrink-0 items-center gap-2">{children}</div>}
    </div>
  );
}

const useCommandLine = () => useQuery({ queryKey: commandLineKey, queryFn: () => desktop.commandLine() });

export function describeCommandLine(st: CommandLine): string {
  if (st.status === "ready") return translate("agents.commandReady", { path: st.path });
  if (st.status === "relogin") return translate("agents.commandRelogin", { path: st.path });
  if (st.status === "missing") return translate("agents.commandMissing");
  return translate("agents.commandUnavailable");
}

export function CommandLineLine({ notify }: { notify: Notify }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const state = useCommandLine();
  const install = useMutation({
    mutationFn: () => desktop.installCommandLine(),
    onSuccess: (next) => {
      queryClient.setQueryData(commandLineKey, next);
      if (next.status === "ready") notify(translate("agents.commandInstalled"), "success");
    },
    onError: (err) => notify(translate("agents.commandFailed", { error: errorMessage(err) })),
  });
  const description = state.isError ? t("agents.readFailed", { error: errorMessage(state.error) }) : state.data ? describeCommandLine(state.data) : t("agents.checking");
  return (
    <Line label={t("agents.command")} description={description}>
      {state.data?.status === "missing" && (
        <Button type="button" size="sm" onClick={() => install.mutate()} disabled={install.isPending}>
          <SquareTerminal />
          {t("agents.installCommand")}
        </Button>
      )}
    </Line>
  );
}

export function describeSkill(st: SkillState): string {
  if (st.status === "missing") return translate("agents.skillMissing");
  if (st.status === "outdated") return translate("agents.skillOutdated");
  if (st.status === "edited") return translate("agents.skillEdited", { count: st.edited.length });
  return translate("agents.skillCurrent");
}

export function SkillLine({ root, busy = false, notify }: { root: string; busy?: boolean; notify: Notify }) {
  const { t } = useTranslation();
  const queryClient = useQueryClient();
  const [withAgentsFile, setWithAgentsFile] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const state = useQuery({ queryKey: skillKey(root), queryFn: () => (root ? desktop.skillStatus(root) : desktop.globalSkillStatus()) });
  const install = useMutation({
    mutationFn: ({ agentsFile, force }: { agentsFile: boolean; force: boolean }) => (root ? desktop.installSkill(root, agentsFile, force) : desktop.installGlobalSkill(force)),
    onSuccess: (next) => {
      queryClient.setQueryData(skillKey(root), next);
      if (root) void queryClient.invalidateQueries({ queryKey: ["changes", root] });
      notify(root ? translate("agents.installedShare") : translate("agents.installed"), "success");
    },
    onError: (err) => notify(translate("agents.skillFailed", { error: errorMessage(err) })),
    onSettled: () => {
      setConfirming(false);
      void queryClient.invalidateQueries({ queryKey: skillKey(root) });
    },
  });

  const label = root ? t("agents.skill") : t("agents.skillGlobal");
  if (state.isError) return <Line label={label} description={t("agents.readFailed", { error: errorMessage(state.error) })} />;
  if (!state.data) return <Line label={label} description={t("agents.checking")} />;
  const st = state.data;
  const disabled = busy || install.isPending;
  const run = (force = false, agentsFile = withAgentsFile) => install.mutate({ agentsFile, force });
  return (
    <div className="space-y-2">
      <Line label={label} description={confirming ? t("agents.confirmReplace", { files: st.edited.join(", ") }) : describeSkill(st)}>
        {st.status === "missing" && (
          <Button type="button" size="sm" onClick={() => run()} disabled={disabled}>
            <Download />
            {t("agents.install")}
          </Button>
        )}
        {st.status === "outdated" && (
          <Button type="button" size="sm" onClick={() => run()} disabled={disabled}>
            <RefreshCw />
            {t("agents.update")}
          </Button>
        )}
        {st.status === "edited" && !confirming && (
          <Button type="button" size="sm" onClick={() => setConfirming(true)} disabled={disabled}>
            {t("agents.replaceAsk")}
          </Button>
        )}
        {st.status === "edited" && confirming && (
          <>
            <Button type="button" size="sm" onClick={() => setConfirming(false)} disabled={disabled}>
              {t("agents.keepMine")}
            </Button>
            <Button type="button" size="sm" variant="primary" className="bg-danger hover:bg-danger/90" onClick={() => run(true)} disabled={disabled}>
              {t("agents.replace")}
            </Button>
          </>
        )}
        {root && st.status === "current" && !st.agentsFile && (
          <Button type="button" size="sm" onClick={() => run(false, true)} disabled={disabled} title={t("agents.agentsFileHint")}>
            {t("agents.addToAgentsFile")}
          </Button>
        )}
      </Line>
      {root && st.status === "missing" && !st.agentsFile && (
        <label className="flex items-center gap-2 text-muted-foreground" title={t("agents.agentsFileHint")}>
          <input type="checkbox" className="accent-accent" checked={withAgentsFile} onChange={(e) => setWithAgentsFile(e.target.checked)} disabled={disabled} />
          {t("agents.alsoAgentsFile")}
        </label>
      )}
    </div>
  );
}

// AgentsCard is the Details-tab card of a clone. The command line only shows
// up while something is wrong with it.
export function AgentsCard({ root, busy, notify }: { root: string; busy: boolean; notify: Notify }) {
  const { t } = useTranslation();
  const command = useCommandLine();
  return (
    <div className="space-y-3">
      <div>
        <h2 className="font-medium">{t("agents.title")}</h2>
        <p className="mt-0.5 text-muted-foreground">{t("agents.intro")}</p>
      </div>
      <SkillLine root={root} busy={busy} notify={notify} />
      {command.data && command.data.status !== "ready" && <CommandLineLine notify={notify} />}
    </div>
  );
}

export function AgentsGroup({ notify }: { notify: Notify }) {
  const { t } = useTranslation();
  return (
    <Group title={t("agents.title")} footer={t("agents.introGlobal")}>
      <div className="px-4 py-3">
        <SkillLine root="" notify={notify} />
      </div>
      <div className="px-4 py-3">
        <CommandLineLine notify={notify} />
      </div>
    </Group>
  );
}
