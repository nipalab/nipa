# Engine and editor plugin internals

Agent-oriented implementation notes (moved from AGENTS.md). User-facing design docs live one level up in `docs/`.

- **Unity plugin** (`plugins/unity/com.nipalab.nipa`, Apache 2.0, design in
  `docs/UNITY_PLUGIN.md`): UPM package
  over the daemon JSON bridge. `Editor/Core` is engine-free C# (`DaemonClient`
  JSON/NDJSON over `HttpClient`, `Connector` attach-or-spawn, `StatusCache`,
  `ProjectPaths`, `NipaSession`, `LockPolicy` for covering-lock checks,
  strict mode and the push pre-check, `MergeTool` for UnityYAMLMerge conflict
  merges, `LockWatches` (notify-when-free paths, `EditorUserSettings`
  `Nipa.LockWatches`), `OpSummary`, `SetupChecker` (Force Text, visible meta, `.nipaignore` template;
  Setup tab), `make unity-pack` tarball + `.github/workflows/unity-plugin.yml`, branch/tag/history/conflict calls on `NipaSession` plus merge
  (`Merge{source_branch}`), `ProxyBranchCreate`/`ProxyBranchDelete`, shelves
  (`ShelveCreate`/`ShelveApply`/`ShelveList`/`ShelveDrop`, Shelves tab, pending
  `shelf` banner), `SyncPlan` behind `NipaHost.Sync` ("Shelve and continue"
  before Update/switch/tag checkout, open scenes saved first through
  `NipaHost.SaveOpenScenes`; `SyncGuard.Decide` picks run / confirm / stop and
  fails closed: a failed check asks Check again / Cancel / Continue anyway,
  a cancelled one or a replaced session stops) and `ProxyLockRequestRelease` (Ask to release,
  `lock_requested` prompt), maintenance (`RepoActivity.maintenance` banner,
  `MaintenanceNotes`, `NipaHost.Allowed` gate, `DaemonException.Maintenance`),
  `PushPlan` push checks (`PushChecks`), lock TTL (`LockTtlHours`, `LockExpiry`,
  Renew), paged history (`HistoryPageAsync`, next = last `parent_1_id`) and
  `Preview` image compare for conflicts and Compare with Last Pushed
  (`NipaImageCompare`, `snapshot` vs `working`, `ImageFiles`), Setup tab
  `.meta` row with Stage N files (`SetupChecker.StagePaths`, `meta-not-staged`)
  and daemon/plugin/CLI versions (`SetupChecker.VersionText`), sign-in
  (`SignInFlow` over `Login`/`LoginSSH`, window `NipaSignIn`: typed fields are
  `[NonSerialized]`; `NipaSession.SignInRequired` is set by any 401
  (`SignIn.IsRequired`, not the daemon's own "invalid daemon token") and
  cleared by a sign-in or a successful `LockStatus`, never derived from
  `AccountStatus`, which does not know expired sessions or service tokens;
  background 401s only show the banner, `NipaHost.Run`/`Sync` open the window
  and retry the operation), detached heads (`HeadNames`; `HeadCommitAsync`
  resolves a tag, takes a commit head's name as the id and throws on an
  unknown kind), **Mark as resolved** (`ResolveWorkingAsync`, marker lines as
  in VS Code) and the externals warning (`OpSummary.Externals`, shown by
  `NipaHost.Sync` for every Update/switch path); locks surface through
  `AssetModificationProcessor`, overlays, the Inspector header and a Locks
  tab, fed by `LockStatus`/`ProxyLockFile`/`ProxyUnlockFile`/`WatchEvents`) compiled as `netstandard2.1` by
  `plugins/unity/dotnet/Core` and tested there (`make unity-test`, NUnit +
  coverlet, fake daemon over `HttpListener`); `Editor/` holds the thin Unity
  glue (`[VersionControl("Nipa")]` provider with overlays/menus/settings,
  `NipaHost`, `NipaWindow`). Keep Core free of `UnityEngine`/`UnityEditor`
  and C# 9 compatible. Every file and folder Unity imports needs a committed
  `.meta` (git URL and tarball installs are read-only, Unity skips assets
  without one): run `make unity-meta` after adding files, never change an
  existing GUID, move a `.meta` with its asset. The `<asmdef name>.globalconfig`
  files turn off Unity's static cleanup analyzer (UAL0010/UAL0013): the plugin's
  statics must outlive Play mode. `tests/cmd/unitypkg` holds that
  helper, the check (`make unity-check`, also on the tarball in
  `make unity-pack`) and the version check of `make release-unity
  version=vX.Y.Z`, which tags `unity-vX.Y.Z`;
  `.github/workflows/unity-release.yml` tests, packs and attaches the `.tgz` and
  `.sha256` with `--latest=false`. `unity-v*` tags do not match the `v*`
  workflows or `git describe`.
- **Godot plugin** (`plugins/godot`, Apache 2.0, design in `docs/GODOT_PLUGIN.md`):
  Godot 4.4+ add-on `addons/nipa` over
  the daemon JSON bridge. `core/` is engine-free C++17 (`daemon` client,
  connector and messages, `paths` project/clone mapping and sidecars, `status`
  VCS mapping and cache, `diff` model and Myers (`diff::File.approximate`
  mirrors the daemon's `counts_approximate`), `locks` (`LockPolicy` port of
  Unity's covering/scope/push-check rules with asset+sidecar lock units, and
  `lock_expiry` ttl range and time-left text, `ReadOnlyGuard` for strict read-only mode, state in `.godot/nipa/readonly.json`),
  `session` worker, stream loops, lock cache/lock/renew/unlock/blocking push check,
  merge/revert/conflicts/resolve/`MergeGodotResource`, merge-tool temp files,
  tags, paged history and assembled `Preview` PNGs (data ops finish with
  `Event.data`/`bytes`, surfaced by `NipaRequest.get_result()`), `conflicts`
  (conflict set, per-file actions, `merge_tool` command split/substitution),
  `history` (tags, pages, `nipa://` commit links), `preview` (stream
  assembler), `setup` (setup checker rows, `.nipaignore` Godot template merge
  and gitignore-subset matcher, `MetaWarnings` parsing; the session's
  `submit_setup_check` adds the `.godot/` probe via status + non-recursive
  `ProxyTreeManifest` and `submit_meta_warnings` feeds `warnings_changed`),
  `decor` (FileSystem dock color/tooltip per status and lock, folder
  summaries) and events; tested with doctest against `core/tests/fake_daemon`, gcovr gate
  80%, `make godot-test`). `extension/` is the godot-cpp GDExtension
  (`NipaVCSInterface` extends `EditorVCSInterface`, singleton `Nipa` =
  `NipaSession`, `NipaRequest`; editor-only, `make godot-build`). `addons/nipa/`
  holds the GDScript `EditorPlugin` (auto-lock on edit, save warnings, lock
  refresh on focus/timer/next lock expiry, Project › Tools › Nipa: Setup checker...),
  `settings.gd` (`nipa/locking/*`, `nipa/merge_tool`,
  `nipa/decorate_filesystem_dock`), `filesystem_decorator.gd` (opt-in,
  version/shape-guarded colors and tooltips on the FileSystem dock's own
  Tree/ItemList, restored on disable),
  `context_menu.gd` (FileSystem/scene-tab Lock/Unlock; FileSystem only: Stage,
  Unstage, Restore, Shelve from `select_changes` (core `status::select_changes`),
  History, Compare with last pushed, Open in Nipa Desktop),
  `ui/change_actions.gd` (confirms and runs restore, shelve and revert for the
  menu, Shelves and History tabs; `revert_blocked` holds the refusal reasons,
  because the daemon's revert overwrites local edits and needs a mainline for
  merge commits), `inspector_plugin.gd`, and the dock (branch/tag switcher,
  Merge branch..., detached-tag, pending merge/revert and sidecar banners),
  `Dock.sync_guard_step` after `request_sync_plan` (fails closed: a failed
  check opens the "Could not check local changes" dialog, a cancelled one or
  a closed session stops),
  `setup_checker`/`setup_row` scenes,
  `bottom_panel` (Locks, Conflicts, History, Image diff tab scenes) and
  `lock_badge` scenes; `_commit` runs the lock pre-check and refuses while
  detached at a tag. The client treats a removed write bit on a file tracked writable as
  no mode change (`trackedModeFromPerm`/`pushPerm`), so the guard never leaks
  into status or pushes.
  `tests/project` is the headless smoke project (`check_load.gd`) and the
  vendored gdUnit4 spec. Vendored code and versions: `plugins/godot/thirdparty/README.md`.
  `make godot-pack` (`plugins/godot/tools/pack.sh`) builds a reproducible
  `bin/nipa-godot-vX.Y.Z.zip` from `addons/nipa` with whatever libraries exist;
  `.github/workflows/godot-release.yml` (tag `godot-v*`) builds Windows MSVC,
  Linux x86_64/arm64 and macOS universal libraries (names must match
  `nipa.gdextension`; optional companion `nipa` CLI, macOS signing/notarization
  gated on secrets), smoke-loads the zip in Godot 4.4 and attaches it to the
  release with `--latest=false` (the desktop updater owns `releases/latest`).
  `make release-godot version=vX.Y.Z` checks the versions and makes the tag.
- **VS Code extension** (`plugins/vscode`, Apache 2.0, design in
  `docs/VSCODE_EXTENSION.md`): TypeScript client of the daemon JSON bridge
  (`src/daemon`: endpoint, connector (attach or start `nipa serve`), NDJSON
  client, shared `DaemonSession`) and a native `vscode.scm` provider per clone
  (`src/scm`: staged/changes/conflicts groups, push with `PushPlan` +
  `LockStatus` checks, update, `nipa-blob:` quick diff over `ReadBlob`,
  file decorations with lock states, `WatchChanges` refresh; phase 2:
  `BlameController` editor decorations over `Blame`, Lock/Unlock/Ask to
  Release with covering-lock lookup from `LockStatus.locks` and one-time
  `needed`/`theirs` warnings, conflict rows with Take Mine/Theirs, Mark as
  Resolved (refused with markers) and Compare Sides per `ConflictSides`, a
  branch/tag picker, `SyncPlan` + `ShelveCreate` "Shelve and Continue" before
  Update/Switch (`guardSync` fails closed: a failed `SyncPlan` asks in a
  modal with "Continue Anyway", a disposed repository stops), `WatchEvents` incoming count and maintenance item, `nipa://`
  links). Never calls
  `UnwatchRepo` (not ref-counted, it would unwatch the desktop's clone).
  vitest against `test/fakes/vscode.ts` + a fake bridge, 80% gate,
  `NIPA_VSCODE_DAEMON_BIN` runs the real-daemon test; `make vscode-test` /
  `vscode-pack`, `.github/workflows/vscode-extension.yml`. Add to ignore calls
  the daemon's `IgnorePaths` RPC (`internal/client/ignore` via
  `daemon/ignore.go`). Releases: `make release-vscode version=vX.Y.Z` tags
  `code-vX.Y.Z` (must match `package.json` and `CHANGELOG.md`), and
  `.github/workflows/vscode-release.yml` runs the tests against a real daemon,
  packs `nipa-X.Y.Z.vsix` + `.sha256`, attaches them to the GitHub release
  (`--latest=false`) and publishes to the VS Code Marketplace only when the
  `VSCE_PAT` secret exists and the tag is stable. `code-v*` tags do not match
  `v*`, so they never trigger the product release workflows or `git describe`.
- **Jenkins plugin** (`plugins/jenkins`, Apache 2.0, user docs in
  `docs/JENKINS.md`): Java 21 / Maven (wrapper `plugins/jenkins/mvnw`), parent
  POM `org.jenkins-ci.plugins:plugin` 6.2250.va_d01d559a_209, `jenkins.version`
  2.580.3 with `bom-2.580.x` 7583.vcc321db_c34c1; package
  `io.nipalab.jenkins.nipa`, artifact `io.nipalab.jenkins:nipa`, shipped as a
  private `.hpi` (`make jenkins-build` -> `bin/nipa-jenkins.hpi`, version
  `0.1.0-SNAPSHOT` from the pom's `${revision}${changelist}`; releases come
  from `jenkins-v*` tags). Unlike the
  editor plugins it never talks to the daemon: it uses the REST API with a
  project service token, receives webhooks and runs the `nipa` CLI on agents
  for checkouts (Multibranch `SCMSource` + `SCM` since phase 3; automatic MR
  checks, changelogs and web UI links since phase 4; no polling):
  `NipaGlobalConfiguration` (list of `NipaServer`: id, URL, skip-TLS, and a
  nested repeatable list of `NipaProject`: org,
  project, service-token and webhook-secret Secret-text credential ids, because
  Nipa tokens and webhook secrets are per project; `configure` rejects bad or
  duplicate server ids, blank org/project and a duplicate org/project within a
  server; `bindings(serverId, org, project)` returns `NipaBinding`s
  (server + project, `client()` with the project token); credential
  fill/check and Test connection (`GET /version` + `GET` the project with the
  token) are POST + ADMINISTER; an old config with server-level
  `credentialsId`/`webhookSecretCredentialsId` or the phase-1
  `cliDownloadUrl` still loads, the fields become XStream old data and vanish
  on the next save; `resolveBinding(who, server, org, project)` is the shared
  "configured and unambiguous" lookup of both steps);
  `NipaApiClient` (`java.net.http`, Jackson records in `NipaModels` mirroring
  `internal/http/model`; branch head = `GET .../commits?branch=&limit=1`
  because there is no branch-by-name route; MR head = source branch head;
  non-2xx -> `NipaApiException` with status, never the token);
  `NipaWebhookAction` (`UnprotectedRootAction` `nipa-webhook`, crumb-exempt
  through `NipaWebhookCrumbExclusion` for that path only; POST only, 10 MiB
  cap; `WebhookPayload.peekTarget` streams only `organization.slug` /
  `project.slug` from the unverified body to pick candidate bindings (all
  servers or the `?server=` one), `X-Nipa-Signature` is verified against each
  candidate's secret and the first match is the binding; no slugs, no
  candidate or no match is the same 401 (one dummy HMAC when nothing was
  tried); the full payload is parsed only after a match and must name the same
  project (else 400); `DeliveryCache` LRU on binding id (server/org/project) +
  `X-Nipa-Delivery` and on binding id + SHA-256 of the body (the delivery
  header is unsigned, so a replayed body under a new id is a duplicate;
  `addAll` records both keys or none, so rejected duplicates never flush the
  LRU), `NipaApiClient` shares one `HttpClient` per TLS mode, `ping` ->
  `pong`, 202 then async dispatch on `jenkins.util.Timer`); `NipaWebhookDispatcher` (jobs whose `NipaTrigger`
  (`@Symbol("nipa")`) matches server/org/project/event, `branchRegex` for push/MR and `tagRegex` for tag events,
  org/project are `f:select`s filled from the configured projects
  (`doFillOrgItems` by server, `doFillProjectItems` by server + org,
  `fillDependsOn`; the job's saved value is kept as "(not configured)") and the
  project field warns when no binding exists or none of the bindings has both
  a resolvable webhook secret and token (`checkBinding`); head
  re-resolved over REST with the matched binding's token, a 404 ref schedules nothing, other errors forget the
  delivery so a redelivery retries; `NipaWebhookCause` +
  `NipaEnvironmentAction` (`NIPA_*`, also a `QueueAction` folding identical
  event/ref/head)); `NipaReportCheckStep` (`nipaReportCheck`, defaults from
  `NIPA_*`/`BUILD_URL`, token from the binding for server/org/project, which
  must be unique when no server is given; 409 head-moved is a warning);
  `NipaInstallation` (`ToolInstallation`, `@Symbol("nipa")` in the tool
  context, no clash with the trigger's symbol because symbols are per
  extension point; home = directory holding `nipa`/`nipa.exe`, `PATH+NIPA`)
  with `NipaCliInstaller` (`@Symbol("nipaCli")`; version must not be
  `server-v*`; URL template default = GitHub release asset
  `nipa-{version}-{os}-{arch}.{ext}`, checksums template default
  `SHA256SUMS-cli.txt`, `skipChecksum` to opt out; `DetectPlatform` callable
  maps the agent's `os.name`/`os.arch`, `Install` file callable downloads with
  `java.net.http` on the agent, hashes while streaming, checks the
  `sha256sum` listing, untars/unzips with `FilePath`, finds the binary at the
  top or one level down, `setExecutable`; `.nipa-cli-installed` marker =
  version + expanded URLs, reused while it matches); `NipaCheckout` (shared
  core of `NipaCheckoutStep` `nipaCheckout` — a `SynchronousNonBlockingStepExecution`
  returning `[dir, branch, tag, commit]` — and the Freestyle
  `NipaCheckoutBuilder` `SimpleBuildStep`): binding as in `nipaReportCheck`,
  ref = explicit branch|tag|commit (one) else `NIPA_TAG`, else `NIPA_BRANCH`
  pinned with `switch --commit NIPA_HEAD_COMMIT`, else default branch; `dir`
  under the workspace (default the workspace); reads `.nipa/config` JSON
  (`url`, `branch`, `sparse`, `head`) to reuse a copy of the same
  scheme/host/port + `/org/project` with `switch --force`/`update --force`,
  refuses a foreign copy or a non-empty non-copy unless `clean`; CLI =
  `tool:`, else the only installation, else `FindOnPath` over the build's
  `PATH` on the agent; each call is an `ArgumentListBuilder` launched with
  `NIPA_SERVICE_TOKEN` (and `NO_COLOR`) in the process env only, output
  through `MaskingOutputStream` (replaces the token, keeps a tail for the
  error message and the contents:read / revoked-token hints);
  `NipaCheckoutAction` exposes `NIPA_CHECKOUT_DIR/BRANCH/TAG/COMMIT`.
  Multibranch (phase 3, dependency `scm-api`; `branch-api`/`workflow-multibranch`
  test scope): `NipaSCMSource` (`@Symbol("nipa")` among SCMSourceDescriptors,
  one project per job, server optional, org/project dropdowns reuse
  `NipaTrigger.DescriptorImpl.orgItems`/`projectItems`; `retrieve` lists
  `GET .../branches`, open MRs `GET .../merge-requests?status=open` (all pages,
  `NipaApiClient.getOpenMergeRequests`) and `GET .../tags` through
  `NipaSCMSourceContext`/`NipaSCMSourceRequest` (standard scm-api trait
  pattern, so `headRegexFilter`/wildcard traits work); heads
  `NipaBranchSCMHead`, `NipaMergeRequestSCMHead` (`MR-<n>`,
  `ChangeRequestSCMHead2`, origin DEFAULT, target branch, checkout HEAD),
  `NipaTagSCMHead` (`TagSCMHead`, timestamp = tag `created_at`); revision
  `NipaSCMRevision` = commit id, MR = source branch head from the branch list;
  single-head `retrieve` and by-name `retrieve` (`MR-n`, branch, tag);
  categories Branches / Merge Requests / Tags enabled by the traits);
  traits `NipaBranchDiscoveryTrait` (`strategyId` 1 exclude MR source branches
  (default) / 2 only / 3 all, via `SCMHeadFilter`s over the request's open MR
  source branches), `NipaMergeRequestDiscoveryTrait`, `NipaTagDiscoveryTrait`
  (defaults: branches(1) + MRs); `NipaSCMFileSystem` (+ `BuilderImpl`) reads
  `GET .../tree?rev=<commit>&path=` (cached per dir) and `GET .../blob`
  (contents:read), used for the criteria probe (`createProbe`) and the
  lightweight Jenkinsfile; `NipaSCM` (`build(head, rev)`): `checkout` runs
  `NipaCheckout` with `fixedRef` (branch/MR source pinned to the commit, or the
  tag), env = build env + the agent computer's `PATH`, adds
  `NipaCheckoutAction` (now with the web project URL), then writes the
  changelog; no polling; descriptor not applicable to jobs; `NipaBranchEnvironmentContributor` gives Multibranch
  builds `NIPA_SERVER/ORG/PROJECT/BRANCH/TAG/MR_*/HEAD_COMMIT` (head from
  `SCMHead.HeadByItem`, commit from `SCMRevisionAction`) so
  `nipaReportCheck`/`nipaCheckout()` work unchanged; `NipaSCMHeadEvent`
  (fired by `NipaWebhookAction` after verification and dedupe, only when some
  `SCMSourceOwner` has a matching source; push/branch.*/tag.*/mr.* mapped to
  CREATED/UPDATED/REMOVED, MR events also name the source branch head; heads
  without revisions, the source re-reads REST; `WebhookPayload` reads
  `changes[0].created` and `branch.name` of `branch.*`). Phase 4:
  `NipaReportChecksTrait` (`@Symbol("nipaReportChecks")`, `checkName` setter,
  default `jenkins`, no context effect) is in `defaultTraits()`;
  `NipaSCMSource.traitsVersion` (1 for new sources, absent = 0 in phase-3
  XML) makes `readResolve` append the trait once to old sources, so removal
  persists afterwards; `reportChecksTrait()` looks it up. `NipaAutoChecks`
  (`RunListener`): for runs whose job's `SourceByItem` is a `NipaSCMSource`
  with the trait and whose `HeadByItem` is a `NipaMergeRequestSCMHead`,
  `onStarted` posts `pending` and `onCompleted` posts `success` (SUCCESS) /
  `failed` (anything else) through `NipaApiClient.reportCheck(..., 10s
  timeout)`, `head_commit_id` = `SCMRevisionAction` revision (manual builds at
  start: `source.fetch(head)`), `details_url` = root URL + `run.getUrl()` or
  omitted; every outcome is one build-log line, nothing throws (409 =
  "skipped, MR head moved"); the final report is skipped when
  `NipaReportedChecksAction` (InvisibleAction, names recorded by
  `NipaReportCheckStep` after its POST succeeded or got 409; a failed POST is
  not recorded so the automatic `failed` still lands) has the same name. Changelog:
  `NipaChangeLog.previousCommit` = first `NipaSCMRevision` in the
  `SCMRevisionAction`s of up to 20 earlier builds; `compute` reads
  `NipaApiClient.getCommitLog` (`GET .../commits?branch=&start=&limit=101`,
  no `branch` for tags) until the previous id, caps at 100 (log line), empty
  + log line when the previous id is not in the history, API errors = empty +
  log; JSON file read by `NipaChangeLogParser` into `NipaChangeLogSet`
  (`Entry`: id, msg, author name/email, `created_at` ms, no paths;
  `getAuthor` = `User.getById(name, false)` else unknown, never created;
  `index.jelly`/`digest.jelly`); `NipaSCM.getBrowser()` =
  `NipaRepositoryBrowser` (project web URL, `getChangeSetLink` =
  `/commits/<id>`). Links: `NipaWebLinks` (web routes of `web/src/App.tsx`:
  `/{org}/{project}`, `/tree/{branch}`, `/tags`, `/merges/{n}`,
  `/commits/{id}`, `encode` like `encodeURIComponent`); `NipaSCMSource`
  `retrieveActions(event)` (project) and `retrieveActions(head)` (branch,
  MR with title, tag list) return `ObjectMetadataAction` + `NipaLinkAction`
  (sidebar link with absolute `urlName`, icon `webapp/images/nipa.svg`);
  `NipaRunLinks` (`TransientActionFactory<Run>`, nothing stored): Multibranch
  revision → commit link, else `NipaEnvironmentAction` MR + head commit, else
  `NipaCheckoutAction` commit / tag list / branch. `nipaCheckout` writes no
  changelog (not an SCM). Tests: JUnit 5 +
  `@WithJenkins` + an in-process `FakeNipa` (`com.sun.net.httpserver`), a
  `FakeCli` shell script standing in for `nipa` (logs argv and whether the
  token env is set), an in-process release server for the installer, and
  `NipaSCMSourceTest` (discovery/traits/probe/file system/events),
  `NipaMultibranchTest` (`WorkflowMultiBranchProject` indexing, lightweight
  Jenkinsfile, `checkout scm` with `FakeCli`, `nipaReportCheck` in `MR-3`,
  webhook → event → build, `mr.closed` → dead job, `configRoundtrip`),
  `NipaAutoChecksTest` (pending/success/failed, rename, opt-out, phase-3 XML
  migration, manual same-name / other-name, 409/500, no root URL),
  `NipaChangeLogTest` (two builds, cap, reset, API error, rendering, browser),
  `NipaLinksTest` (routes, metadata, job/build links),
  `NipaCheckoutRealCliTest` (skipped unless `NIPA_IT_CLI`, `NIPA_IT_SERVER`,
  `NIPA_IT_ORG`, `NIPA_IT_PROJECT`, `NIPA_IT_TOKEN` are set);
  `make jenkins-test` = `./mvnw -B verify` (tests, SpotBugs, JaCoCo >= 80%
  line gate). Phase 5 (release polish): JCasC needs no plugin code
  (`configuration-as-code` + its `test-harness` are test scope only): the
  root symbols are `unclassified: nipa` (servers → projects, credential ids
  only) and `tool: nipa` (installer `nipaCli`); `NipaServer`/`NipaProject` have
  no symbols (plain nested lists). JCasC binds through
  `NipaGlobalConfiguration.setServers`, so that setter runs `validate` and
  throws `IllegalArgumentException` (JCasC reports a `ConfiguratorException`,
  the old list stays); `configure` still validates first for the form's
  `FormException`, and XML load bypasses both (`NipaCascTest`, YAML in
  `src/test/resources/io/nipalab/jenkins/nipa/casc*.yaml`). `DeliveryCache`
  is file-backed for `NipaWebhookAction`: `$JENKINS_HOME/nipa-webhook-deliveries.txt`
  (header `# nipa-webhook-deliveries v1`, one key per line, oldest first,
  keys > 512 chars or with CR/LF stay in memory only), loaded in the
  constructor (missing = empty; non-UTF-8, unknown header or I/O error = empty
  + warning), written behind 1 s after a change on `jenkins.util.Timer` (one
  pending save per burst; `AtomicFileWriter`; save errors logged), flushed by
  the `@Terminator` `NipaWebhookAction.flushDeliveries`; a crash loses at most
  that last second (`DeliveryCacheTest`, `NipaWebhookRestartTest` with
  `JenkinsSessionExtension`). Platforms: `NipaCliInstaller.detectPlatform`
  is the seam tests override to simulate darwin/windows × amd64/arm64 asset
  downloads; `FindOnPath.find(path, binary, separator)` drops quotes around
  Windows `PATH` entries. Release: `.github/workflows/jenkins-release.yml` on
  `jenkins-v*` builds with `-Dchangelist= -Drevision=<X.Y.Z>`, checks the
  manifest's `Plugin-Version`, uploads `nipa-jenkins-X.Y.Z.hpi` +
  `SHA256SUMS-jenkins.txt` (`--latest=false`, prerelease for suffixed tags);
  `make release-jenkins version=vX.Y.Z` tags; `v*` globs and
  `git describe --match 'v*'` never see `jenkins-v*`. Keep `plugins/jenkins`
  free of Go files.
