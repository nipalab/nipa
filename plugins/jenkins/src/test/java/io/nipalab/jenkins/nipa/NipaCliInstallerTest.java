package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;
import static org.junit.jupiter.api.Assumptions.assumeTrue;

import com.sun.net.httpserver.HttpServer;
import hudson.FilePath;
import hudson.Functions;
import hudson.model.FreeStyleProject;
import hudson.model.Result;
import hudson.model.TaskListener;
import hudson.tasks.Shell;
import hudson.tools.InstallSourceProperty;
import hudson.tools.ToolProperty;
import hudson.util.FormValidation;
import hudson.util.StreamTaskListener;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.zip.GZIPOutputStream;
import org.jenkinsci.plugins.workflow.cps.CpsFlowDefinition;
import org.jenkinsci.plugins.workflow.job.WorkflowJob;
import org.jenkinsci.plugins.workflow.job.WorkflowRun;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaCliInstallerTest {
    private JenkinsRule j;
    private HttpServer server;
    private final Map<String, byte[]> files = new ConcurrentHashMap<>();
    private final List<String> hits = new CopyOnWriteArrayList<>();
    private Path work;

    @BeforeEach
    void setUp(JenkinsRule rule) throws Exception {
        j = rule;
        work = Files.createTempDirectory("nipa-installer-test");
        server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        server.createContext("/", ex -> {
            String path = ex.getRequestURI().getPath();
            hits.add(path);
            byte[] body = files.get(path);
            ex.sendResponseHeaders(body == null ? 404 : 200, body == null ? -1 : body.length);
            try (OutputStream out = ex.getResponseBody()) {
                if (body != null) {
                    out.write(body);
                }
            }
        });
        server.start();
    }

    @AfterEach
    void tearDown() {
        server.stop(0);
    }

    private String base() {
        return "http://127.0.0.1:" + server.getAddress().getPort();
    }

    private static NipaCliInstaller.Platform here() throws IOException {
        return NipaCliInstaller.Platform.of(System.getProperty("os.name"), System.getProperty("os.arch"));
    }

    /** Builds the release archive for {@code version} on platform {@code p} and serves it with a checksums file. */
    private byte[] publish(String version, NipaCliInstaller.Platform p, String script) throws Exception {
        String top = "nipa-" + version + "-" + p.os() + "-" + p.arch();
        Path src = Files.createDirectories(work.resolve(version + "-" + p.os() + "/" + top));
        Files.writeString(src.resolve(p.binaryName()), script, StandardCharsets.UTF_8);
        Files.writeString(src.resolve(p.windows() ? "nipad.exe" : "nipad"), "server", StandardCharsets.UTF_8);
        ByteArrayOutputStream archive = new ByteArrayOutputStream();
        FilePath root = new FilePath(src.getParent().toFile());
        if (p.windows()) {
            root.zip(archive, "**");
        } else {
            try (GZIPOutputStream gz = new GZIPOutputStream(archive)) {
                root.tar(gz, "**");
            }
        }
        byte[] bytes = archive.toByteArray();
        String name = top + "." + p.ext();
        files.put("/" + version + "/" + name, bytes);
        files.put("/" + version + "/SHA256SUMS-cli.txt", (sha256(bytes) + "  " + name + "\n"
                + "0".repeat(64) + "  other.tar.gz\n").getBytes(StandardCharsets.UTF_8));
        return bytes;
    }

    private static String sha256(byte[] b) throws Exception {
        return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(b));
    }

    private NipaCliInstaller installer(String version) {
        NipaCliInstaller i = new NipaCliInstaller(null, version);
        i.setUrl(base() + "/{version}/nipa-{version}-{os}-{arch}.{ext}");
        i.setChecksumsUrl(base() + "/{version}/SHA256SUMS-cli.txt");
        return i;
    }

    private NipaInstallation install(String name, NipaCliInstaller installer) throws IOException {
        NipaInstallation inst = new NipaInstallation(name, null,
                List.of(new InstallSourceProperty(List.of(installer))));
        j.jenkins.getDescriptorByType(NipaInstallation.DescriptorImpl.class).setInstallations(inst);
        return inst;
    }

    private static TaskListener listener(ByteArrayOutputStream log) {
        return new StreamTaskListener(log, StandardCharsets.UTF_8);
    }

    @Test
    void installsVerifiesAndCaches() throws Exception {
        assumeTrue(!Functions.isWindows());
        publish("v1.2.3", here(), "#!/bin/sh\necho nipa 1.2.3\n");
        NipaInstallation inst = install("cli", installer("v1.2.3"));
        ByteArrayOutputStream log = new ByteArrayOutputStream();

        NipaInstallation onNode = inst.forNode(j.jenkins, listener(log));
        File bin = new File(onNode.executable(true));
        assertTrue(bin.isFile(), bin.toString());
        assertTrue(bin.canExecute(), "the binary is executable");
        assertEquals("nipa-v1.2.3-" + here().os() + "-" + here().arch(), bin.getParentFile().getName());
        String out = log.toString(StandardCharsets.UTF_8);
        assertTrue(out.contains("Installing the nipa CLI v1.2.3"), out);
        assertTrue(out.contains("Verified the SHA-256"), out);
        assertEquals(2, hits.size(), hits.toString());

        // cached: same version and URLs, no download
        assertEquals(onNode.getHome(), inst.forNode(j.jenkins, listener(log)).getHome());
        assertEquals(2, hits.size(), hits.toString());

        // a new version re-installs into the same tool directory
        publish("v1.2.4", here(), "#!/bin/sh\necho nipa 1.2.4\n");
        NipaInstallation newer = install("cli", installer("v1.2.4"));
        String home = newer.forNode(j.jenkins, listener(log)).getHome();
        assertTrue(home.endsWith("nipa-v1.2.4-" + here().os() + "-" + here().arch()), home);
        assertEquals(4, hits.size(), hits.toString());
        assertTrue(!bin.exists(), "the old version was replaced");

        // a failed upgrade (checksum mismatch) keeps the installed CLI and leaves no staging dirs
        publish("v1.2.5", here(), "#!/bin/sh\necho nipa 1.2.5\n");
        files.put("/v1.2.5/SHA256SUMS-cli.txt", ("0".repeat(64) + "  nipa-v1.2.5-" + here().os() + "-" + here().arch()
                + "." + here().ext() + "\n").getBytes(StandardCharsets.UTF_8));
        NipaInstallation broken = install("cli", installer("v1.2.5"));
        assertThrows(IOException.class, () -> broken.forNode(j.jenkins, listener(log)));
        File kept = new File(home, here().binaryName());
        assertTrue(kept.isFile() && kept.canExecute(), "the v1.2.4 binary survived the failed upgrade");
        File toolsDir = new File(home).getParentFile().getParentFile();
        String[] leftovers = toolsDir.list((d, n) -> n.contains(".installing-"));
        assertEquals(0, leftovers == null ? 0 : leftovers.length, String.join(",", leftovers == null ? new String[0] : leftovers));
        // fixing the release installs it
        publish("v1.2.5", here(), "#!/bin/sh\necho nipa 1.2.5\n");
        assertTrue(broken.forNode(j.jenkins, listener(log)).getHome().endsWith("nipa-v1.2.5-" + here().os() + "-"
                + here().arch()));
        assertTrue(!kept.exists());
    }

    @Test
    void checksumMismatchAndMissingFilesFail() throws Exception {
        assumeTrue(!Functions.isWindows());
        publish("v1.0.0", here(), "#!/bin/sh\n");
        String name = "nipa-v1.0.0-" + here().os() + "-" + here().arch() + "." + here().ext();
        files.put("/v1.0.0/SHA256SUMS-cli.txt", ("f".repeat(64) + " *" + name + "\n").getBytes(StandardCharsets.UTF_8));
        NipaInstallation inst = install("cli", installer("v1.0.0"));
        IOException mismatch = assertThrows(IOException.class,
                () -> inst.forNode(j.jenkins, listener(new ByteArrayOutputStream())));
        assertTrue(mismatch.getMessage().contains("SHA-256 mismatch for " + name), mismatch.getMessage());

        files.put("/v1.0.0/SHA256SUMS-cli.txt", ("f".repeat(64) + "  something-else.tar.gz\n").getBytes(StandardCharsets.UTF_8));
        IOException noEntry = assertThrows(IOException.class,
                () -> inst.forNode(j.jenkins, listener(new ByteArrayOutputStream())));
        assertTrue(noEntry.getMessage().contains("No SHA-256 for " + name), noEntry.getMessage());

        files.remove("/v1.0.0/SHA256SUMS-cli.txt");
        IOException noSums = assertThrows(IOException.class,
                () -> inst.forNode(j.jenkins, listener(new ByteArrayOutputStream())));
        assertTrue(noSums.getMessage().contains("HTTP 404"), noSums.getMessage());

        IOException noArchive = assertThrows(IOException.class,
                () -> install("cli", installer("v9.9.9")).forNode(j.jenkins, listener(new ByteArrayOutputStream())));
        assertTrue(noArchive.getMessage().contains("HTTP 404"), noArchive.getMessage());

        // with verification turned off the archive is installed unverified, with a warning
        NipaCliInstaller unverified = installer("v1.0.0");
        unverified.setSkipChecksum(true);
        ByteArrayOutputStream log = new ByteArrayOutputStream();
        install("cli", unverified).forNode(j.jenkins, listener(log));
        assertTrue(log.toString(StandardCharsets.UTF_8).contains("was not verified"));

        IOException server = assertThrows(IOException.class,
                () -> install("cli", installer("server-v1.0.0")).forNode(j.jenkins, listener(new ByteArrayOutputStream())));
        assertTrue(server.getMessage().contains("server-only"), server.getMessage());

        NipaCliInstaller ftp = installer("v1.0.0");
        ftp.setUrl("ftp://example.com/{version}.tar.gz");
        IOException scheme = assertThrows(IOException.class,
                () -> install("cli", ftp).forNode(j.jenkins, listener(new ByteArrayOutputStream())));
        assertTrue(scheme.getMessage().contains("Only http(s) downloads"), scheme.getMessage());
    }

    @Test
    void installsCloseTheirHttpClient() throws Exception {
        NipaCliInstaller.Platform win = new NipaCliInstaller.Platform("windows", "amd64");
        publish("v4.0.0", win, "MZ");
        String url = base() + "/v4.0.0/nipa-v4.0.0-windows-amd64.zip";
        String sums = base() + "/v4.0.0/SHA256SUMS-cli.txt";
        java.util.Set<Thread> before = selectorThreads();
        File dir = work.resolve("closing").toFile();
        for (int n = 0; n < 3; n++) {
            new NipaCliInstaller.Install(url, sums, win).invoke(dir, null);
        }
        files.put("/v4.0.0/SHA256SUMS-cli.txt", ("0".repeat(64) + "  nipa-v4.0.0-windows-amd64.zip\n")
                .getBytes(StandardCharsets.UTF_8));
        assertThrows(IOException.class, () -> new NipaCliInstaller.Install(url, sums, win).invoke(dir, null));
        java.util.Set<Thread> leaked = selectorThreads();
        leaked.removeAll(before);
        assertTrue(leaked.isEmpty(), "HttpClient selector threads left running: " + leaked);
    }

    private static java.util.Set<Thread> selectorThreads() {
        java.util.Set<Thread> out = new java.util.HashSet<>();
        for (Thread t : Thread.getAllStackTraces().keySet()) {
            if (t.isAlive() && t.getName().contains("SelectorManager")) {
                out.add(t);
            }
        }
        return out;
    }

    @Test
    void installsZipArchivesForWindows() throws Exception {
        NipaCliInstaller.Platform win = new NipaCliInstaller.Platform("windows", "arm64");
        publish("v2.0.0", win, "MZ");
        String url = base() + "/v2.0.0/nipa-v2.0.0-windows-arm64.zip";
        File dir = Files.createDirectories(work.resolve("win-install")).toFile();
        Files.writeString(dir.toPath().resolve("old.txt"), "stale");
        String rel = new NipaCliInstaller.Install(url, base() + "/v2.0.0/SHA256SUMS-cli.txt", win).invoke(dir, null);
        assertEquals("nipa-v2.0.0-windows-arm64", rel);
        assertTrue(new File(dir, rel + "/nipa.exe").isFile());
        assertTrue(!new File(dir, "old.txt").exists(), "the install dir is emptied first");
        assertEquals(rel, NipaCliInstaller.locate(dir, "nipa.exe"));
        assertNull(NipaCliInstaller.locate(dir, "nipa"));
        assertNull(NipaCliInstaller.locate(new File(dir, "missing"), "nipa"));

        // an archive without the binary
        files.put("/empty.zip", files.get("/v2.0.0/nipa-v2.0.0-windows-arm64.zip"));
        IOException none = assertThrows(IOException.class, () -> new NipaCliInstaller.Install(base() + "/empty.zip", null,
                new NipaCliInstaller.Platform("linux", "amd64")).invoke(dir, null));
        assertTrue(none.getMessage().contains("has no nipa"), none.getMessage());
    }

    @Test
    void checkoutUsesTheInstalledCli() throws Exception {
        assumeTrue(!Functions.isWindows());
        TestSupport.configureServer("https://nipa.example.com");
        File logFile = work.resolve("calls.log").toFile();
        publish("v3.0.0", here(), FakeCli.script(logFile.getAbsolutePath()));
        install("nipa-v3", installer("v3.0.0"));

        WorkflowJob p = j.createProject(WorkflowJob.class);
        p.setDefinition(new CpsFlowDefinition(
                "node { nipaCheckout org: 'acme', project: 'game', tool: 'nipa-v3', branch: 'main' }", true));
        WorkflowRun r = j.assertBuildStatus(Result.SUCCESS, p.scheduleBuild2(0));
        j.assertLogContains("Installing the nipa CLI v3.0.0", r);
        String calls = Files.readString(logFile.toPath());
        assertTrue(calls.contains("argv: clone -b main https://nipa.example.com/acme/game ."), calls);
        assertTrue(calls.contains("token=set"), calls);

        // the tool step (type symbol "nipa") puts the installation on PATH; nipaCheckout finds it there too
        j.jenkins.getDescriptorByType(NipaInstallation.DescriptorImpl.class).setInstallations(
                j.jenkins.getDescriptorByType(NipaInstallation.DescriptorImpl.class).getInstallations()[0],
                new NipaInstallation("other", "/nonexistent", List.<ToolProperty<?>>of()));
        WorkflowJob d = j.createProject(WorkflowJob.class);
        d.setDefinition(new CpsFlowDefinition("node { def home = tool name: 'nipa-v3', type: 'nipa'\n"
                + " withEnv([\"PATH+NIPA=${home}\"]) { nipaCheckout org: 'acme', project: 'game', dir: 'x' } }", true));
        j.assertBuildStatus(Result.SUCCESS, d.scheduleBuild2(0));

        // Freestyle: the builder, then NIPA_CHECKOUT_* in a later step
        FreeStyleProject f = j.createFreeStyleProject();
        NipaCheckoutBuilder b = new NipaCheckoutBuilder();
        b.setOrg("acme");
        b.setProject("game");
        b.setTool("nipa-v3");
        b.setBranch("${BRANCH_TO_BUILD}");
        b.setTag("${EMPTY}");
        b.setDir("src");
        f.getBuildersList().add(b);
        f.getBuildersList().add(new Shell("echo \"freestyle dir=$NIPA_CHECKOUT_DIR branch=$NIPA_CHECKOUT_BRANCH\""));
        f.addProperty(new hudson.model.ParametersDefinitionProperty(
                new hudson.model.StringParameterDefinition("BRANCH_TO_BUILD", "rel"),
                new hudson.model.StringParameterDefinition("EMPTY", "")));
        hudson.model.FreeStyleBuild fb = j.buildAndAssertSuccess(f);
        j.assertLogContains("freestyle dir=" + j.jenkins.getWorkspaceFor(f).child("src").getRemote() + " branch=rel", fb);
    }

    @Test
    void forms() throws Exception {
        NipaCliInstaller.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaCliInstaller.DescriptorImpl.class);
        assertEquals("Install the nipa CLI from a release", d.getDisplayName());
        assertTrue(d.isApplicable(NipaInstallation.class));
        assertEquals(NipaCliInstaller.DEFAULT_URL, d.getDefaultUrl());
        assertEquals(NipaCliInstaller.DEFAULT_CHECKSUMS_URL, d.getDefaultChecksumsUrl());
        assertEquals(FormValidation.Kind.OK, d.doCheckVersion("v26.12.3").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckVersion("v0.1.0-beta.1").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckVersion("").kind);
        FormValidation server = d.doCheckVersion("server-v26.12.3");
        assertEquals(FormValidation.Kind.ERROR, server.kind);
        assertTrue(server.getMessage().contains("server-only"), server.getMessage());
        assertEquals(FormValidation.Kind.ERROR, d.doCheckVersion("v1/../../x").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckUrl("").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckUrl(NipaCliInstaller.DEFAULT_URL).kind);
        assertEquals(FormValidation.Kind.WARNING, d.doCheckUrl("http://dl/{version}/{os}-{arch}.{ext}").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("https://dl/{platform}").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("file:///tmp/{version}").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("https://x y/{version}").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckChecksumsUrl("").kind);
        assertEquals(FormValidation.Kind.WARNING, d.doCheckSkipChecksum(true).kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckSkipChecksum(false).kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckChecksumsUrl(NipaCliInstaller.DEFAULT_CHECKSUMS_URL).kind);

        NipaCliInstaller i = new NipaCliInstaller(" linux ", " v1 ");
        assertEquals("v1", i.getVersion());
        assertEquals("linux", i.getLabel());
        assertEquals(NipaCliInstaller.DEFAULT_URL, i.getUrl());
        assertEquals(NipaCliInstaller.DEFAULT_CHECKSUMS_URL, i.getChecksumsUrl());
        i.setUrl(" ");
        assertEquals(NipaCliInstaller.DEFAULT_URL, i.getUrl());
        i.setChecksumsUrl("");
        assertEquals(NipaCliInstaller.DEFAULT_CHECKSUMS_URL, i.getChecksumsUrl());

        NipaInstallation.DescriptorImpl td = j.jenkins.getDescriptorByType(NipaInstallation.DescriptorImpl.class);
        assertEquals("Nipa CLI", td.getDisplayName());
        assertEquals(1, td.getDefaultInstallers().size());
    }

    @Test
    void toolConfigurationRoundtrip() throws Exception {
        NipaCliInstaller i = new NipaCliInstaller("linux", "v26.12.3");
        i.setUrl("https://mirror.example.com/{version}/nipa-{os}-{arch}.{ext}");
        i.setChecksumsUrl("https://mirror.example.com/{version}/sums.txt");
        i.setSkipChecksum(true);
        NipaInstallation inst = new NipaInstallation("nipa-26", null, List.of(new InstallSourceProperty(List.of(i))));
        NipaInstallation manual = new NipaInstallation("manual", "/opt/nipa", List.<ToolProperty<?>>of());
        NipaInstallation.DescriptorImpl td = j.jenkins.getDescriptorByType(NipaInstallation.DescriptorImpl.class);
        td.setInstallations(inst, manual);

        j.submit(j.createWebClient().goTo("manage/configureTools").getFormByName("config"));

        NipaInstallation[] after = td.getInstallations();
        assertEquals(2, after.length);
        j.assertEqualDataBoundBeans(inst, after[0]);
        j.assertEqualDataBoundBeans(manual, after[1]);
        NipaCliInstaller back = (NipaCliInstaller) after[0].getProperties().get(InstallSourceProperty.class)
                .installers.get(0);
        assertEquals("v26.12.3", back.getVersion());
        assertTrue(back.isSkipChecksum());
        assertEquals("/opt/nipa/nipa", after[1].executable(true));
        assertEquals("C:\\nipa\\nipa.exe",
                new NipaInstallation("w", "C:\\nipa\\", List.<ToolProperty<?>>of()).executable(false));

        // persisted
        NipaInstallation.DescriptorImpl reloaded = new NipaInstallation.DescriptorImpl();
        assertEquals(2, reloaded.getInstallations().length);
        assertSame(NipaInstallation.DescriptorImpl.class, reloaded.getClass());
    }

    @Test
    void platformAndTemplates() throws Exception {
        NipaCliInstaller.Platform linux = NipaCliInstaller.Platform.of("Linux", "amd64");
        NipaCliInstaller.Platform mac = NipaCliInstaller.Platform.of("Mac OS X", "aarch64");
        NipaCliInstaller.Platform win = NipaCliInstaller.Platform.of("Windows 11", "x86_64");
        assertEquals(new NipaCliInstaller.Platform("linux", "amd64"), linux);
        assertEquals(new NipaCliInstaller.Platform("darwin", "arm64"), mac);
        assertEquals(new NipaCliInstaller.Platform("windows", "amd64"), win);
        assertEquals(new NipaCliInstaller.Platform("linux", "arm64"), NipaCliInstaller.Platform.of("Linux", "arm64"));
        assertEquals("darwin", NipaCliInstaller.Platform.of("Darwin", "x64").os());
        assertThrows(IOException.class, () -> NipaCliInstaller.Platform.of("FreeBSD", "amd64"));
        assertThrows(IOException.class, () -> NipaCliInstaller.Platform.of("Linux", "s390x"));
        assertThrows(IOException.class, () -> NipaCliInstaller.Platform.of(null, null));

        String gh = "https://github.com/nipalab/nipa/releases/download/v26.12.3/";
        assertEquals(gh + "nipa-v26.12.3-linux-amd64.tar.gz",
                NipaCliInstaller.expand(NipaCliInstaller.DEFAULT_URL, "v26.12.3", linux));
        assertEquals(gh + "nipa-v26.12.3-darwin-arm64.tar.gz",
                NipaCliInstaller.expand(NipaCliInstaller.DEFAULT_URL, "v26.12.3", mac));
        assertEquals(gh + "nipa-v26.12.3-windows-amd64.zip",
                NipaCliInstaller.expand(NipaCliInstaller.DEFAULT_URL, "v26.12.3", win));
        assertEquals(gh + "SHA256SUMS-cli.txt",
                NipaCliInstaller.expand(NipaCliInstaller.DEFAULT_CHECKSUMS_URL, "v26.12.3", win));
        assertEquals("nipa.exe", win.binaryName());
        assertEquals("nipa", mac.binaryName());
        assertThrows(IOException.class, () -> NipaCliInstaller.expand("https://x/{platform}", "v1", linux));

        assertEquals("a.tar.gz", NipaCliInstaller.archiveName("https://x/y/a.tar.gz"));
        assertThrows(IOException.class, () -> NipaCliInstaller.archiveName("https://x/"));
        assertThrows(IOException.class, () -> NipaCliInstaller.archiveName("https://x y/"));
        assertThrows(IOException.class, () -> NipaCliInstaller.httpUrl("https://x y"));
        assertThrows(IOException.class, () -> NipaCliInstaller.httpUrl("https:///nohost"));

        String hex = "a".repeat(64);
        assertEquals(hex, NipaCliInstaller.expectedSha256(hex + "  dir/a.zip\nshort  a.zip\n", "a.zip"));
        assertEquals(hex, NipaCliInstaller.expectedSha256("garbage\r\n" + hex.toUpperCase() + " *a.zip\r\n", "a.zip"));
        assertNull(NipaCliInstaller.expectedSha256(hex + "  b.zip", "a.zip"));
        assertEquals(here(), new NipaCliInstaller.DetectPlatform().call());
    }

    /** An installer that reports a fixed agent platform instead of asking the agent JVM. */
    private static NipaCliInstaller simulated(String version, String base, NipaCliInstaller.Platform p) {
        NipaCliInstaller i = new NipaCliInstaller(null, version) {
            @Override
            Platform detectPlatform(hudson.remoting.VirtualChannel channel) {
                return p;
            }
        };
        i.setUrl(base + "/{version}/nipa-{version}-{os}-{arch}.{ext}");
        i.setChecksumsUrl(base + "/{version}/SHA256SUMS-cli.txt");
        return i;
    }

    /**
     * Simulates the release assets each supported agent downloads (Linux, macOS
     * and Windows on amd64/arm64): the asset name, tar.gz vs zip, nipa vs
     * nipa.exe, the executable bit and the reuse marker. The archives are
     * extracted on this (Linux) JVM; a real macOS or Windows agent is not run.
     */
    @Test
    void simulatedAgentPlatformsGetTheirReleaseAsset() throws Exception {
        assumeTrue(!Functions.isWindows());
        List<NipaCliInstaller.Platform> platforms = List.of(
                NipaCliInstaller.Platform.of("Linux", "aarch64"),
                NipaCliInstaller.Platform.of("Mac OS X", "aarch64"),
                NipaCliInstaller.Platform.of("Mac OS X", "x86_64"),
                NipaCliInstaller.Platform.of("Windows Server 2022", "amd64"),
                NipaCliInstaller.Platform.of("Windows 11", "aarch64"));
        for (NipaCliInstaller.Platform p : platforms) {
            String version = "v5.0.0-" + p.os() + "-" + p.arch();
            publish(version, p, p.windows() ? "MZ fake exe" : "#!/bin/sh\necho nipa\n");
            NipaInstallation tool = new NipaInstallation("sim-" + p.os() + "-" + p.arch(), null, List.<ToolProperty<?>>of());
            NipaCliInstaller installer = simulated(version, base(), p);
            hits.clear();
            ByteArrayOutputStream log = new ByteArrayOutputStream();

            FilePath home = installer.performInstallation(tool, j.jenkins, listener(log));

            String asset = "nipa-" + version + "-" + p.os() + "-" + p.arch() + (p.windows() ? ".zip" : ".tar.gz");
            assertEquals(List.of("/" + version + "/" + asset, "/" + version + "/SHA256SUMS-cli.txt"), hits);
            assertEquals("nipa-" + version + "-" + p.os() + "-" + p.arch(), home.getName());
            FilePath bin = home.child(p.windows() ? "nipa.exe" : "nipa");
            assertTrue(bin.exists(), bin.getRemote());
            if (!p.windows()) {
                assertTrue(new File(bin.getRemote()).canExecute(), "executable bit on " + p);
            }
            assertTrue(log.toString(StandardCharsets.UTF_8).contains("(" + p.os() + "/" + p.arch() + ")"));
            // the marker makes the next build reuse it without downloading
            hits.clear();
            assertEquals(home, installer.performInstallation(tool, j.jenkins, listener(log)));
            assertTrue(hits.isEmpty(), hits.toString());
        }
    }

    @Test
    void pathLookupFollowsTheAgentsConventions() throws Exception {
        assumeTrue(!Functions.isWindows());
        Path spaced = Files.createDirectories(work.resolve("Program Files/nipa"));
        Path exe = Files.writeString(spaced.resolve("nipa.exe"), "MZ");
        assertTrue(exe.toFile().setExecutable(true, false));
        Path unix = Files.createDirectories(work.resolve("bin"));
        Path nipa = Files.writeString(unix.resolve("nipa"), "#!/bin/sh\n");

        // Windows: ';' separated, entries may be quoted and contain spaces, the binary is nipa.exe
        String winPath = "C:\\Windows\\system32;;\"" + spaced + "\";" + unix;
        assertEquals(exe.toString(), NipaCheckout.FindOnPath.find(winPath, "nipa.exe", ";"));
        assertNull(NipaCheckout.FindOnPath.find(winPath, "nipa", ";"), "not executable yet");
        assertTrue(nipa.toFile().setExecutable(true, false));
        assertEquals(nipa.toString(), NipaCheckout.FindOnPath.find(winPath, "nipa", ";"));
        // macOS / Linux: ':' separated; an entry of only quotes is skipped
        assertEquals(nipa.toString(), NipaCheckout.FindOnPath.find("\"\":/nonexistent:" + unix, "nipa", ":"));
        assertNull(NipaCheckout.FindOnPath.find(unix + ";" + spaced, "nipa", ":"), "';' is not a separator there");

        // the installation's binary inside its home, per agent kind
        assertEquals("C:/tools/nipa\\nipa.exe",
                new NipaInstallation("w", "C:/tools/nipa/", List.<ToolProperty<?>>of()).executable(false));
        assertEquals("/Users/ci/tools/nipa/nipa",
                new NipaInstallation("m", "/Users/ci/tools/nipa", List.<ToolProperty<?>>of()).executable(true));
        hudson.EnvVars env = new hudson.EnvVars();
        new NipaInstallation("w", "C:\\tools\\nipa", List.<ToolProperty<?>>of()).buildEnvVars(env);
        assertEquals("C:\\tools\\nipa", env.get("PATH+NIPA"));
    }
}
