import { describe, expect, it } from "vitest";
import type { External } from "@/api/desktop";
import {
  browseAt,
  currentVersion,
  declaredIn,
  externalUrl,
  isHexHash,
  joinFolder,
  needsAttention,
  parseRepoUrl,
  pinFields,
  resolveExternalUrl,
  sameServer,
  splitList,
  suggestPath,
  toInput,
  trimSlashes,
  underRoot,
  versionReady,
  withVersion,
} from "./externals";

const parent = "https://nipa.test/studio/game";

describe("repository URLs", () => {
  it("parses clone URLs with or without a scheme", () => {
    expect(parseRepoUrl(" https://Nipa.test:8443/studio/game/art/ ")).toEqual({ server: "https://Nipa.test:8443", host: "nipa.test:8443", org: "studio", project: "game", path: "art" });
    expect(parseRepoUrl("nipa.test/studio/game")).toEqual({ server: "nipa.test", host: "nipa.test", org: "studio", project: "game", path: "" });
    expect(parseRepoUrl("https://nipa.test/studio")).toBeNull();
    expect(parseRepoUrl("git@nipa.test/studio/game")).toBeNull();
    expect(parseRepoUrl("")).toBeNull();
  });

  it("resolves relative, rooted and absolute external URLs against the parent", () => {
    expect(resolveExternalUrl("../lib/src", parent)).toMatchObject({ server: "https://nipa.test", org: "studio", project: "lib", path: "src" });
    expect(resolveExternalUrl("/tools/engine", parent)).toMatchObject({ org: "tools", project: "engine", path: "" });
    expect(resolveExternalUrl("other.test/o/p", parent)).toMatchObject({ server: "https://other.test", host: "other.test", org: "o", project: "p" });
    expect(resolveExternalUrl("http://other.test/o/p", parent)).toMatchObject({ server: "http://other.test" });
    expect(resolveExternalUrl("other.test/o/p", "nipa.test/studio/game")).toMatchObject({ server: "other.test" });
    expect(resolveExternalUrl("../", parent)).toBeNull();
    expect(resolveExternalUrl("/tools", parent)).toBeNull();
    expect(resolveExternalUrl("nonsense", parent)).toBeNull();
    expect(resolveExternalUrl("../lib", "bad")).toBeNull();
    expect(resolveExternalUrl(" ", parent)).toBeNull();
  });

  it("writes a picked project relative to the parent when it can", () => {
    const p = parseRepoUrl(parent);
    expect(externalUrl(p, { server: "https://nipa.test", org: "studio", project: "lib" })).toBe("../lib");
    expect(externalUrl(p, { server: "https://nipa.test", org: "tools", project: "engine" })).toBe("/tools/engine");
    expect(externalUrl(p, { server: "https://other.test", org: "o", project: "p" })).toBe("https://other.test/o/p");
    expect(externalUrl(null, { server: "https://other.test", org: "o", project: "p" })).toBe("https://other.test/o/p");
    expect(sameServer(p!, { host: "nipa.test" })).toBe(true);
    expect(sameServer(p!, { host: "other.test" })).toBe(false);
    expect(suggestPath("lib")).toBe("vendor/lib");
  });
});

describe("versions", () => {
  const entry: External = { path: "vendor/lib", url: "../lib", pin: "tag v1", tag: "v1", commit: "c1", branch: "main", sparse: ["a"], sourceRoot: "src", optional: true, state: "ok" };

  it("maps each kind to the pin fields, dropping empty ones", () => {
    expect(pinFields({ kind: "default" })).toEqual({});
    expect(pinFields({ kind: "branch", branch: "main" })).toEqual({ branch: "main" });
    expect(pinFields({ kind: "branch", branch: "main", float: true })).toEqual({ branch: "main", float: true });
    expect(pinFields({ kind: "tag", tag: "v1", at: "c1" })).toEqual({ tag: "v1" });
    expect(pinFields({ kind: "commit", commit: "c1", branch: "dev" })).toEqual({ commit: "c1", branch: "dev" });
    expect(pinFields(currentVersion(entry))).toEqual({ commit: "c1", tag: "v1", branch: "main" });
  });

  it("keeps the current pin and browses at its commit", () => {
    expect(currentVersion(entry).at).toBe("c1");
    expect(currentVersion({ ...entry, commit: undefined, checkedOut: "c2" }).at).toBe("c2");
    expect(currentVersion({ ...entry, commit: undefined, branch: "dev" }).at).toBe("dev");
    expect(currentVersion({ ...entry, commit: undefined, branch: undefined }).at).toBe("");
    // A hex hash pin is browsed at the copy's commit, its branch or the default.
    expect(currentVersion({ ...entry, commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", checkedOut: "c2" }).at).toBe("c2");
    expect(currentVersion({ ...entry, commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" }).at).toBe("main");
    expect(currentVersion({ ...entry, commit: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", branch: undefined }).at).toBe("");
  });

  it("never browses at a hex hash", () => {
    expect(isHexHash("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")).toBe(true);
    expect(isHexHash("abc123")).toBe(false);
    expect(browseAt("c1", "main")).toBe("c1");
    expect(browseAt("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "main")).toBe("main");
    expect(browseAt("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")).toBe("");
  });

  it("is ready once the kind has its value", () => {
    expect(versionReady({ kind: "default" })).toBe(true);
    expect(versionReady({ kind: "current" })).toBe(true);
    expect(versionReady({ kind: "branch" })).toBe(false);
    expect(versionReady({ kind: "branch", branch: "x" })).toBe(true);
    expect(versionReady({ kind: "tag" })).toBe(false);
    expect(versionReady({ kind: "tag", tag: "v" })).toBe(true);
    expect(versionReady({ kind: "commit" })).toBe(false);
    expect(versionReady({ kind: "commit", commit: "c" })).toBe(true);
  });

  it("builds inputs and changes only the version", () => {
    expect(toInput({ path: " vendor/lib/ ", url: " ../lib ", version: { kind: "tag", tag: "v2" }, root: "/src/", sparse: ["a"], optional: true })).toEqual({
      path: "vendor/lib",
      url: "../lib",
      tag: "v2",
      root: "src",
      sparse: ["a"],
      optional: true,
    });
    expect(toInput({ path: "x", url: "u", version: { kind: "default" }, root: "", sparse: [], optional: false })).toEqual({ path: "x", url: "u" });
    expect(withVersion(entry, { kind: "branch", branch: "dev", float: true })).toEqual({ path: "vendor/lib", url: "../lib", branch: "dev", float: true, root: "src", sparse: ["a"], optional: true });
    expect(withVersion({ ...entry, sparse: [], sourceRoot: undefined, optional: undefined }, { kind: "default" })).toEqual({ path: "vendor/lib", url: "../lib" });
  });
});

describe("helpers", () => {
  it("joins and relativizes folders", () => {
    expect(joinFolder("", "a")).toBe("a");
    expect(joinFolder("src", "")).toBe("src");
    expect(joinFolder("src", "a")).toBe("src/a");
    expect(underRoot("src", "src/a")).toBe("a");
    expect(underRoot("src", "src")).toBe("");
    expect(underRoot("", "a")).toBe("a");
    expect(underRoot("src", "other")).toBe("other");
  });

  it("trims slashes without a regular expression", () => {
    expect(trimSlashes(" /a/b// ", false)).toBe("/a/b");
    expect(trimSlashes(" //a/b// ", true)).toBe("a/b");
    expect(trimSlashes("///", true)).toBe("");
    expect(trimSlashes(`${"/".repeat(5000)}x`, false)).toBe(`${"/".repeat(5000)}x`);
  });

  it("names the external that declares a nested one", () => {
    const all = [{ path: "vendor/a" }, { path: "vendor/a/sub" }, { path: "vendor/a/sub/deep" }, { path: "vendor/ab" }];
    expect(declaredIn(all[0], all)).toBe("");
    expect(declaredIn(all[1], all)).toBe("vendor/a");
    expect(declaredIn(all[2], all)).toBe("vendor/a/sub");
    expect(declaredIn(all[3], all)).toBe("");
  });

  it("flags the states worth a look and splits lists", () => {
    expect(needsAttention({ state: "ok" })).toBe(false);
    expect(needsAttention({ state: "optional" })).toBe(false);
    expect(needsAttention({ state: "outside sparse" })).toBe(false);
    expect(needsAttention({ state: "moved" })).toBe(true);
    expect(splitList(" a, b,,c ")).toEqual(["a", "b", "c"]);
  });
});
