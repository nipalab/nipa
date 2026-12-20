package io.nipalab.jenkins.nipa;

import com.fasterxml.jackson.annotation.JsonIgnoreProperties;
import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.EnvVars;
import hudson.FilePath;
import hudson.Launcher;
import hudson.Util;
import hudson.model.Computer;
import hudson.model.Node;
import hudson.model.Run;
import hudson.model.TaskListener;
import hudson.remoting.VirtualChannel;
import hudson.util.ArgumentListBuilder;
import hudson.util.Secret;
import java.io.File;
import java.io.IOException;
import java.io.Serial;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Objects;
import java.util.regex.Pattern;
import jenkins.security.MasterToSlaveCallable;

/**
 * Checks a Nipa project out on the agent with the {@code nipa} CLI. Shared by
 * the {@code nipaCheckout} Pipeline step and the Freestyle builder.
 *
 * <p>The project's service token (scope {@code contents:read}) reaches the CLI
 * only through the {@code NIPA_SERVICE_TOKEN} environment variable of each
 * launched process: never on the command line, never on disk, and masked in
 * whatever the CLI prints.
 */
final class NipaCheckout {
    static final String WHO = "nipaCheckout";
    static final String TOKEN_ENV = "NIPA_SERVICE_TOKEN";
    static final String ENV_DIR = "NIPA_CHECKOUT_DIR";
    static final String ENV_BRANCH = "NIPA_CHECKOUT_BRANCH";
    static final String ENV_TAG = "NIPA_CHECKOUT_TAG";
    static final String ENV_COMMIT = "NIPA_CHECKOUT_COMMIT";

    String server;
    String org;
    String project;
    String branch;
    String tag;
    String commit;
    String dir;
    String sparse;
    String tool;
    boolean clean;
    /** Set by {@link NipaSCM}: the exact ref of a Multibranch head, bypassing the {@code NIPA_*} defaults. */
    @CheckForNull
    Ref fixedRef;
    /** Set by {@link #perform}: the project's page in the Nipa web UI. */
    @CheckForNull
    String projectUrl;

    /** What to check out: a branch (maybe pinned to a commit), a tag, a commit, or the default branch. */
    record Ref(@CheckForNull String cloneBranch, @CheckForNull String tag, @CheckForNull String pin) {
        boolean isDefault() {
            return cloneBranch == null && tag == null && pin == null;
        }
    }

    /** The parts of {@code .nipa/config} the step needs. */
    @JsonIgnoreProperties(ignoreUnknown = true)
    record WorkingCopy(String url, String branch, List<String> sparse, Map<String, Object> head) {
        boolean detached() {
            return head != null && !head.isEmpty();
        }
    }

    /**
     * Runs the checkout and returns the {@code NIPA_CHECKOUT_*} values. The
     * caller exposes them to later build steps.
     */
    @NonNull
    Map<String, String> perform(Run<?, ?> run, FilePath workspace, EnvVars env, Launcher launcher, TaskListener listener)
            throws IOException, InterruptedException {
        NipaGlobalConfiguration config = NipaGlobalConfiguration.get();
        String serverId = pick(server, env.get("NIPA_SERVER"));
        if (serverId != null && config.findServer(serverId) == null) {
            throw new AbortException(WHO + ": no Nipa server with id '" + serverId + "'");
        }
        String o = required("org", pick(org, env.get("NIPA_ORG")));
        String p = required("project", pick(project, env.get("NIPA_PROJECT")));
        NipaBinding binding = config.resolveBinding(WHO, serverId, o, p);
        Secret token = binding.project().token();
        if (token == null) {
            throw new AbortException(WHO + ": Nipa project " + binding.project().getSlug() + " on server '"
                    + binding.serverId() + "' has no service token credential (Secret text) configured or the credential '"
                    + binding.project().getCredentialsId() + "' was not found");
        }
        Ref ref = ref(env);
        FilePath target = target(workspace);
        String exe = executable(workspace, env, launcher, listener);
        String serverPath = serverPath(binding.server().getUrl());
        if (!serverPath.isEmpty()) {
            throw new AbortException(WHO + ": the Nipa server URL " + binding.server().getUrl() + " has a path ("
                    + serverPath + "); the nipa CLI reads the first two path segments of a clone URL as"
                    + " org/project, so checkouts need a server URL without a path");
        }
        String url = binding.server().getUrl() + "/" + o + "/" + p;
        projectUrl = NipaWebLinks.project(binding.server().getUrl(), o, p);
        if (binding.server().isSkipTlsVerify()) {
            listener.getLogger().println("WARNING: 'Skip TLS verification' applies to the plugin's REST calls only;"
                    + " the nipa CLI still verifies the server certificate");
        }
        Cli cli = new Cli(exe, launcher, env, token, listener, binding, target);

        if (clean && target.exists()) {
            listener.getLogger().println("Nipa: clean checkout, deleting " + target.getRemote());
            if (target.equals(workspace)) {
                target.deleteContents();
            } else {
                target.deleteRecursive();
            }
        }
        WorkingCopy wc = readWorkingCopy(target);
        if (wc != null) {
            if (!sameProject(wc.url(), binding.server().getUrl(), o, p)) {
                throw new AbortException(WHO + ": " + target.getRemote() + " is a working copy of " + wc.url()
                        + ", not " + url + "; use clean: true or another dir");
            }
            List<String> wanted = sparsePrefixes(sparse);
            List<String> have = wc.sparse() == null ? List.of() : wc.sparse();
            if (!wanted.isEmpty() && !wanted.equals(have)) {
                listener.getLogger().println("WARNING: sparse is applied at clone time only; " + target.getRemote()
                        + " keeps " + (have.isEmpty() ? "a full checkout" : String.join(",", have))
                        + " (use clean: true to re-clone with " + String.join(",", wanted) + ")");
            }
            listener.getLogger().println("Nipa: updating the working copy of " + url + " in " + target.getRemote());
            reuse(cli, ref, wc);
        } else {
            if (target.exists() && !target.list().isEmpty()) {
                throw new AbortException(WHO + ": " + target.getRemote()
                        + " is not empty and not a nipa working copy; use clean: true or another dir");
            }
            target.mkdirs();
            listener.getLogger().println("Nipa: cloning " + url + " into " + target.getRemote());
            ArgumentListBuilder args = new ArgumentListBuilder("clone");
            if (ref.cloneBranch() != null) {
                args.add("-b", ref.cloneBranch());
            }
            List<String> prefixes = sparsePrefixes(sparse);
            if (!prefixes.isEmpty()) {
                args.add("--sparse", String.join(",", prefixes));
            }
            args.add(url, ".");
            cli.run(args);
            if (ref.tag() != null) {
                cli.run(new ArgumentListBuilder("switch", "--force", "--tag", ref.tag()));
            } else if (ref.pin() != null) {
                cli.run(new ArgumentListBuilder("switch", "--force", "--commit", ref.pin()));
            }
        }

        WorkingCopy after = readWorkingCopy(target);
        Map<String, String> result = new LinkedHashMap<>();
        result.put(ENV_DIR, target.getRemote());
        result.put(ENV_BRANCH, ref.tag() == null && after != null ? Util.fixNull(after.branch()) : "");
        result.put(ENV_TAG, Util.fixNull(ref.tag()));
        result.put(ENV_COMMIT, Util.fixNull(ref.pin()));
        listener.getLogger().println("Nipa: checked out " + describe(ref, result.get(ENV_BRANCH)) + " in "
                + target.getRemote());
        return result;
    }

    /** Reuses an existing working copy of the same project: switch (and update) instead of cloning. */
    private static void reuse(Cli cli, Ref ref, WorkingCopy wc) throws IOException, InterruptedException {
        if (ref.tag() != null) {
            cli.run(new ArgumentListBuilder("switch", "--force", "--tag", ref.tag()));
        } else if (ref.pin() != null) {
            // like the clone path: be on the event's branch first, so .nipa/config records it
            // (NIPA_CHECKOUT_BRANCH, later default-branch builds) and a hex commit is looked up on it
            String eventBranch = ref.cloneBranch();
            if (eventBranch != null && !eventBranch.equals(wc.branch())) {
                cli.run(new ArgumentListBuilder("switch", "--force", eventBranch));
            }
            cli.run(new ArgumentListBuilder("switch", "--force", "--commit", ref.pin()));
        } else if (ref.cloneBranch() != null) {
            cli.run(new ArgumentListBuilder("switch", "--force", ref.cloneBranch()));
            cli.run(new ArgumentListBuilder("update", "--force"));
        } else {
            // no ref: back to the branch the copy is on (a detached copy returns to the branch it was cloned on)
            if (wc.detached() && Util.fixEmptyAndTrim(wc.branch()) != null) {
                cli.run(new ArgumentListBuilder("switch", "--force", wc.branch()));
            }
            cli.run(new ArgumentListBuilder("update", "--force"));
        }
    }

    private static String describe(Ref ref, String branch) {
        if (ref.tag() != null) {
            return "tag " + ref.tag();
        }
        String b = branch == null || branch.isEmpty() ? "the default branch" : "branch " + branch;
        return ref.pin() != null ? b + " at commit " + ref.pin() : b;
    }

    /**
     * The ref to check out. An explicit {@code branch}/{@code tag}/{@code commit}
     * (at most one) wins; otherwise a tag event builds {@code NIPA_TAG}, any other
     * event {@code NIPA_BRANCH} pinned to {@code NIPA_HEAD_COMMIT}, and a build
     * without {@code NIPA_*} values the project's default branch.
     */
    Ref ref(EnvVars env) throws AbortException {
        if (fixedRef != null) {
            return fixedRef;
        }
        int explicit = (branch != null ? 1 : 0) + (tag != null ? 1 : 0) + (commit != null ? 1 : 0);
        if (explicit > 1) {
            throw new AbortException(WHO + ": set at most one of branch, tag and commit");
        }
        String envTag = Util.fixEmptyAndTrim(env.get("NIPA_TAG"));
        String envBranch = Util.fixEmptyAndTrim(env.get("NIPA_BRANCH"));
        String envHead = Util.fixEmptyAndTrim(env.get("NIPA_HEAD_COMMIT"));
        if (tag != null) {
            return new Ref(null, tag, null);
        }
        if (commit != null) {
            return new Ref(envBranch, null, commit);
        }
        if (branch != null) {
            boolean sameAsEvent = envTag == null && branch.equals(envBranch);
            return new Ref(branch, null, sameAsEvent ? envHead : null);
        }
        if (envTag != null) {
            return new Ref(null, envTag, null);
        }
        if (envBranch != null) {
            return new Ref(envBranch, null, envHead);
        }
        return new Ref(null, null, null);
    }

    /** {@code dir} below the workspace; absolute paths and {@code ..} are refused. */
    FilePath target(FilePath workspace) throws AbortException {
        String d = Util.fixEmptyAndTrim(dir);
        if (d == null || d.equals(".")) {
            return workspace;
        }
        String norm = d.replace('\\', '/');
        if (norm.startsWith("/") || norm.matches("^[A-Za-z]:.*")) {
            throw new AbortException(WHO + ": dir must be relative to the workspace, not " + d);
        }
        for (String part : norm.split("/")) {
            if (part.equals("..")) {
                throw new AbortException(WHO + ": dir must stay inside the workspace, not " + d);
            }
        }
        return workspace.child(norm);
    }

    /** The {@code nipa} binary: the named installation, the only one, or {@code nipa} on {@code PATH}. */
    String executable(FilePath workspace, EnvVars env, Launcher launcher, TaskListener listener)
            throws IOException, InterruptedException {
        NipaInstallation[] all = NipaInstallation.installations();
        NipaInstallation inst = null;
        if (tool != null) {
            for (NipaInstallation i : all) {
                if (tool.equals(i.getName())) {
                    inst = i;
                }
            }
            if (inst == null) {
                throw new AbortException(WHO + ": no Nipa CLI installation named '" + tool
                        + "' (Manage Jenkins → Tools → Nipa CLI installations)");
            }
        } else if (all.length == 1) {
            inst = all[0];
        }
        if (inst == null) {
            String name = NipaInstallation.binaryName(launcher.isUnix());
            VirtualChannel channel = workspace.getChannel();
            String found = channel == null ? null : channel.call(new FindOnPath(env.get("PATH"), name));
            if (found == null) {
                throw new AbortException(WHO + ": the nipa CLI is not on the agent's PATH and no Nipa CLI installation"
                        + " is selected; add one under Manage Jenkins → Tools (or set tool:)");
            }
            return found;
        }
        Computer computer = workspace.toComputer();
        Node node = computer == null ? null : computer.getNode();
        if (node == null) {
            throw new AbortException(WHO + ": the agent of " + workspace.getRemote() + " is offline");
        }
        NipaInstallation onNode = inst.forNode(node, listener).forEnvironment(env);
        String exe = onNode.executable(launcher.isUnix());
        if (exe == null) {
            throw new AbortException(WHO + ": the Nipa CLI installation '" + inst.getName()
                    + "' has neither an installation directory nor an installer for this agent");
        }
        if (!new FilePath(workspace.getChannel(), exe).exists()) {
            throw new AbortException(WHO + ": the nipa CLI was not found at " + exe + " (installation '"
                    + inst.getName() + "')");
        }
        return exe;
    }

    /** The first {@code PATH} entry (of the build's environment, on the agent) holding the binary. */
    static final class FindOnPath extends MasterToSlaveCallable<String, IOException> {
        @Serial
        private static final long serialVersionUID = 1L;
        private final String path;
        private final String binary;

        FindOnPath(@CheckForNull String path, String binary) {
            this.path = path;
            this.binary = binary;
        }

        @Override
        public String call() {
            // runs on the agent, so File.pathSeparator is the agent's (';' on Windows, ':' elsewhere)
            return find(path, binary, File.pathSeparator);
        }

        /**
         * Searches {@code path} split by {@code separator}. Windows allows quoted
         * entries ({@code "C:\Program Files\nipa"}), so surrounding quotes are dropped.
         */
        @CheckForNull
        static String find(@CheckForNull String path, String binary, String separator) {
            for (String raw : Util.fixNull(path).split(Pattern.quote(separator))) {
                String entry = raw;
                if (entry.length() >= 2 && entry.startsWith("\"") && entry.endsWith("\"")) {
                    entry = entry.substring(1, entry.length() - 1);
                }
                if (entry.isBlank()) {
                    continue;
                }
                File f = new File(entry, binary);
                if (f.isFile() && f.canExecute()) {
                    return f.getAbsolutePath();
                }
            }
            return null;
        }
    }

    @CheckForNull
    static WorkingCopy readWorkingCopy(FilePath target) throws IOException, InterruptedException {
        FilePath cfg = target.child(".nipa").child("config");
        if (!cfg.exists()) {
            return null;
        }
        try {
            return NipaApiClient.MAPPER.readValue(cfg.readToString(), WorkingCopy.class);
        } catch (IOException e) {
            throw new AbortException(WHO + ": cannot read " + cfg.getRemote() + " (" + e.getMessage()
                    + "); use clean: true to re-clone");
        }
    }

    /** Same scheme, host and port, and the URL path starts with {@code /org/project}. */
    static boolean sameProject(@CheckForNull String copyUrl, String serverUrl, String org, String project) {
        if (copyUrl == null) {
            return false;
        }
        try {
            URI c = new URI(copyUrl);
            URI s = new URI(serverUrl);
            if (!eqIgnoreCase(c.getScheme(), s.getScheme()) || !eqIgnoreCase(c.getHost(), s.getHost())
                    || port(c) != port(s)) {
                return false;
            }
            String[] parts = Util.fixNull(c.getPath()).replaceAll("^/+", "").split("/");
            return parts.length >= 2 && parts[0].equals(org) && parts[1].equals(project);
        } catch (URISyntaxException e) {
            return false;
        }
    }

    /** The path of the server URL without slashes at either end ("" for none or an unparsable URL). */
    static String serverPath(String serverUrl) {
        try {
            return Util.fixNull(new URI(serverUrl).getPath()).replaceAll("^/+|/+$", "");
        } catch (URISyntaxException e) {
            return "";
        }
    }

    private static boolean eqIgnoreCase(String a, String b) {
        return a != null && a.equalsIgnoreCase(b);
    }

    private static int port(URI u) {
        if (u.getPort() != -1) {
            return u.getPort();
        }
        return "https".equalsIgnoreCase(u.getScheme()) ? 443 : 80;
    }

    /** Comma, space or newline separated path prefixes. */
    static List<String> sparsePrefixes(@CheckForNull String value) {
        List<String> out = new ArrayList<>();
        for (String s : Util.fixNull(value).split("[,\\s]+")) {
            if (!s.isEmpty()) {
                out.add(s);
            }
        }
        return out;
    }

    private static String pick(String explicit, String fromEnv) {
        return explicit != null ? explicit : Util.fixEmptyAndTrim(fromEnv);
    }

    private static String required(String what, String value) throws AbortException {
        if (value == null) {
            throw new AbortException(WHO + ": " + what + " is not set and the build has no NIPA_* value for it");
        }
        return value;
    }

    /** Runs {@code nipa} subcommands in the working copy with the token in the environment only. */
    static final class Cli {
        private final String exe;
        private final Launcher launcher;
        private final EnvVars env;
        private final Secret token;
        private final TaskListener listener;
        private final NipaBinding binding;
        private final FilePath pwd;

        Cli(String exe, Launcher launcher, EnvVars env, Secret token, TaskListener listener, NipaBinding binding,
                FilePath pwd) {
            this.exe = exe;
            this.launcher = launcher;
            this.env = env;
            this.token = token;
            this.listener = listener;
            this.binding = binding;
            this.pwd = pwd;
        }

        void run(ArgumentListBuilder sub) throws IOException, InterruptedException {
            ArgumentListBuilder cmd = new ArgumentListBuilder(exe);
            cmd.add(sub.toList());
            EnvVars procEnv = new EnvVars(env);
            procEnv.put(TOKEN_ENV, token.getPlainText());
            procEnv.put("NO_COLOR", "1");
            String name = sub.toList().get(0);
            int code;
            MaskingOutputStream out = new MaskingOutputStream(listener.getLogger(), token.getPlainText());
            try {
                code = launcher.launch().cmds(cmd).envs(procEnv).pwd(pwd).stdout(out).quiet(false).join();
            } catch (IOException e) {
                throw new AbortException(WHO + ": cannot run " + exe + " (" + out.mask(Objects.toString(e.getMessage(), ""))
                        + "). Configure a Nipa CLI installation under Manage Jenkins → Tools, or put nipa on the agent's PATH");
            } finally {
                out.forceEol();
                out.flush();
            }
            if (code != 0) {
                throw new AbortException(failure(name, code, out.lastLine(), out.tail()));
            }
        }

        private String failure(String sub, int code, String last, List<String> tail) {
            StringBuilder msg = new StringBuilder(WHO + ": nipa " + sub + " failed (exit code " + code + ")");
            if (last != null) {
                msg.append(": ").append(last);
            }
            String all = String.join("\n", tail).toLowerCase(Locale.ROOT);
            String slug = binding.project().getSlug();
            String cred = binding.project().getCredentialsId();
            if (all.contains("contents:read")) {
                msg.append(". The service token of ").append(slug).append(" (credential '").append(cred)
                        .append("') needs the contents:read scope; create one under Settings → Service tokens in Nipa");
            } else if (all.contains("rejected nipa_service_token") || all.contains("invalid service token")) {
                msg.append(". Nipa rejected the service token of ").append(slug).append(" (credential '").append(cred)
                        .append("'): it is unknown, revoked or expired");
            } else if (all.contains("not valid for this project")) {
                msg.append(". The service token in credential '").append(cred).append("' belongs to another project than ")
                        .append(slug);
            }
            return msg.toString();
        }
    }
}
