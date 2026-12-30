import { screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { AgentsCard, CommandLineLine, describeCommandLine } from "./Agents";
import { renderWithProviders } from "@/test/render";
import type { SkillState } from "@/api/desktop";

const api = vi.hoisted(() => ({ skillStatus: vi.fn(), installSkill: vi.fn(), commandLine: vi.fn(), installCommandLine: vi.fn() }));
vi.mock("@/api/desktop", () => ({ desktop: api }));

const notify = vi.fn();
const skill = (patch: Partial<SkillState> = {}): SkillState => ({ status: "current", edited: [], agentsFile: true, ...patch });
const card = (busy = false) => renderWithProviders(<AgentsCard root="/work/game" busy={busy} notify={notify} />);
const button = (name: string) => screen.findByRole("button", { name });

beforeEach(() => {
  vi.resetAllMocks();
  api.commandLine.mockResolvedValue({ status: "ready", path: "/usr/local/bin/nipa" });
  api.installSkill.mockResolvedValue(skill());
});

describe("AgentsCard", () => {
  it("installs the skill, with AGENTS.md when ticked", async () => {
    api.skillStatus.mockResolvedValueOnce(skill({ status: "missing", agentsFile: false })).mockResolvedValue(skill());
    card();
    await userEvent.click(await screen.findByLabelText("Also add a short section to AGENTS.md"));
    await userEvent.click(await button("Install"));
    expect(api.installSkill).toHaveBeenCalledWith("/work/game", true, false);
    expect(await screen.findByText("Installed and up to date.")).toBeInTheDocument();
    expect(notify).toHaveBeenCalledWith("Skill installed. Push the changed files to share it with your team.", "success");
    expect(screen.queryByRole("button")).not.toBeInTheDocument();
    expect(screen.queryByText("nipa command")).not.toBeInTheDocument();
  });

  it("updates an old copy and reports a failure", async () => {
    api.skillStatus.mockResolvedValue(skill({ status: "outdated" }));
    api.installSkill.mockRejectedValue(new Error("disk full"));
    card();
    await userEvent.click(await button("Update"));
    expect(api.installSkill).toHaveBeenCalledWith("/work/game", false, false);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not install the skill: disk full"));
  });

  it("asks before it replaces edited files", async () => {
    api.skillStatus.mockResolvedValue(skill({ status: "edited", edited: [".claude/skills/nipa/SKILL.md"] }));
    card();
    expect(await screen.findByText("1 file was edited, so Nipa does not update it.")).toBeInTheDocument();
    await userEvent.click(await button("Replace…"));
    expect(screen.getByText(/Replace your edited version of .claude\/skills\/nipa\/SKILL.md\?/)).toBeInTheDocument();
    await userEvent.click(await button("Keep mine"));
    expect(api.installSkill).not.toHaveBeenCalled();
    await userEvent.click(await button("Replace…"));
    await userEvent.click(await button("Replace"));
    expect(api.installSkill).toHaveBeenCalledWith("/work/game", false, true);
  });

  it("adds the AGENTS.md section to an installed skill", async () => {
    api.skillStatus.mockResolvedValue(skill({ agentsFile: false }));
    card();
    await userEvent.click(await button("Add to AGENTS.md"));
    expect(api.installSkill).toHaveBeenCalledWith("/work/game", true, false);
  });

  it("waits while another operation runs", async () => {
    api.skillStatus.mockResolvedValue(skill({ status: "missing", agentsFile: false }));
    card(true);
    expect(await button("Install")).toBeDisabled();
  });

  it("shows a read failure", async () => {
    api.skillStatus.mockRejectedValue(new Error("gone"));
    card();
    expect(await screen.findByText("Could not check: gone")).toBeInTheDocument();
  });

  it("offers the command only when terminals do not find it", async () => {
    api.skillStatus.mockResolvedValue(skill());
    api.commandLine.mockResolvedValue({ status: "missing", path: "" });
    api.installCommandLine.mockResolvedValue({ status: "ready", path: "/usr/local/bin/nipa" });
    card();
    await userEvent.click(await button("Install command"));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("The nipa command is ready. Open a new terminal to use it.", "success"));
    await waitFor(() => expect(screen.queryByText("nipa command")).not.toBeInTheDocument());
  });
});

describe("CommandLineLine", () => {
  it("stays quiet when the permission dialog was dismissed, and reports errors", async () => {
    api.commandLine.mockResolvedValue({ status: "missing", path: "" });
    api.installCommandLine.mockResolvedValueOnce({ status: "missing", path: "" }).mockRejectedValueOnce(new Error("not a link"));
    renderWithProviders(<CommandLineLine notify={notify} />);
    await userEvent.click(await button("Install command"));
    await waitFor(() => expect(screen.getByRole("button")).toBeEnabled());
    expect(notify).not.toHaveBeenCalled();
    await userEvent.click(await button("Install command"));
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Could not install the nipa command: not a link"));
  });

  it("shows a failed check", async () => {
    api.commandLine.mockRejectedValue(new Error("no exe"));
    renderWithProviders(<CommandLineLine notify={notify} />);
    expect(await screen.findByText("Could not check: no exe")).toBeInTheDocument();
  });

  it("describes every state", () => {
    expect(describeCommandLine({ status: "relogin", path: "/h/.local/bin/nipa" })).toMatch(/Sign out and back in/);
    expect(describeCommandLine({ status: "unavailable", path: "" })).toMatch(/does not include it/);
  });
});
