package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.FilePath;
import hudson.Util;
import hudson.model.Node;
import hudson.model.TaskListener;
import hudson.remoting.VirtualChannel;
import hudson.tools.ToolInstallation;
import hudson.tools.ToolInstaller;
import hudson.tools.ToolInstallerDescriptor;
import hudson.util.FormValidation;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.io.Serial;
import java.io.Serializable;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.security.DigestInputStream;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.util.HexFormat;
import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import jenkins.MasterToSlaveFileCallable;
import jenkins.model.Jenkins;
import jenkins.security.MasterToSlaveCallable;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;
import org.kohsuke.stapler.verb.POST;

/**
 * Installs the {@code nipa} CLI from a release archive: by default the public
 * GitHub release assets of nipalab/nipa ({@code nipa-<tag>-<os>-<arch>.tar.gz},
 * {@code .zip} on Windows), verified against the release's
 * {@code SHA256SUMS-cli.txt}. The platform is detected on the agent and the
 * download, verification and extraction all run there. An installation is
 * reused until the expanded archive or checksums URL changes.
 */
public class NipaCliInstaller extends ToolInstaller {
    static final String DEFAULT_URL =
            "https://github.com/nipalab/nipa/releases/download/{version}/nipa-{version}-{os}-{arch}.{ext}";
    static final String DEFAULT_CHECKSUMS_URL =
            "https://github.com/nipalab/nipa/releases/download/{version}/SHA256SUMS-cli.txt";
    static final Pattern VERSION_PATTERN = Pattern.compile("[A-Za-z0-9][A-Za-z0-9._+-]*");
    static final String MARKER = ".nipa-cli-installed";
    private static final Pattern PLACEHOLDER = Pattern.compile("\\{[^}]*}");
    private static final int MAX_CHECKSUMS_BYTES = 1 << 20;

    private final String version;
    private String url = DEFAULT_URL;
    private String checksumsUrl = DEFAULT_CHECKSUMS_URL;
    private boolean skipChecksum;

    @DataBoundConstructor
    public NipaCliInstaller(String label, String version) {
        super(Util.fixEmptyAndTrim(label));
        this.version = Util.fixNull(version).strip();
    }

    public String getVersion() {
        return version;
    }

    public String getUrl() {
        return url;
    }

    /** Archive URL template; blank means {@link #DEFAULT_URL}. */
    @DataBoundSetter
    public void setUrl(String url) {
        String u = Util.fixEmptyAndTrim(url);
        this.url = u == null ? DEFAULT_URL : u;
    }

    public String getChecksumsUrl() {
        return checksumsUrl;
    }

    /** {@code sha256sum}-format checksums URL template; blank means {@link #DEFAULT_CHECKSUMS_URL}. */
    @DataBoundSetter
    public void setChecksumsUrl(String checksumsUrl) {
        String u = Util.fixEmptyAndTrim(checksumsUrl);
        this.checksumsUrl = u == null ? DEFAULT_CHECKSUMS_URL : u;
    }

    public boolean isSkipChecksum() {
        return skipChecksum;
    }

    /** Installs the archive without checking its SHA-256 (for mirrors without a checksums file). */
    @DataBoundSetter
    public void setSkipChecksum(boolean skipChecksum) {
        this.skipChecksum = skipChecksum;
    }

    @Override
    public FilePath performInstallation(ToolInstallation tool, Node node, TaskListener log)
            throws IOException, InterruptedException {
        FormValidation v = validateVersion(version);
        if (v.kind == FormValidation.Kind.ERROR) {
            throw new IOException("Nipa CLI installer for '" + tool.getName() + "': " + v.getMessage());
        }
        VirtualChannel channel = node.getChannel();
        if (channel == null) {
            throw new IOException("Cannot install the nipa CLI on " + node.getDisplayName() + ": the agent is offline");
        }
        Platform platform = detectPlatform(channel);
        String archiveUrl = httpUrl(expand(url, version, platform));
        String sumsUrl = skipChecksum || checksumsUrl == null ? null : httpUrl(expand(checksumsUrl, version, platform));
        String stamp = version + "\n" + archiveUrl + "\n" + Util.fixNull(sumsUrl) + "\n";

        FilePath dir = preferredLocation(tool, node);
        FilePath marker = dir.child(MARKER);
        if (marker.exists() && stamp.equals(marker.readToString())) {
            String rel = dir.act(new Locate(platform.binaryName()));
            if (rel != null) {
                return rel.isEmpty() ? dir : dir.child(rel);
            }
        }
        log.getLogger().printf("Installing the nipa CLI %s (%s/%s) from %s%n", version, platform.os(), platform.arch(),
                archiveUrl);
        String rel = dir.act(new Install(archiveUrl, sumsUrl, platform));
        if (sumsUrl == null) {
            log.getLogger().println("WARNING: checksum verification is turned off; the archive was not verified");
        } else {
            log.getLogger().println("Verified the SHA-256 of the archive against " + sumsUrl);
        }
        marker.write(stamp, StandardCharsets.UTF_8.name());
        return rel.isEmpty() ? dir : dir.child(rel);
    }

    /**
     * The agent's OS and CPU, from the agent JVM's {@code os.name}/{@code os.arch}
     * (an x86_64 JVM under Rosetta 2 or Windows on Arm emulation gets the amd64
     * build, which runs there). Tests override it to simulate other platforms.
     */
    Platform detectPlatform(VirtualChannel channel) throws IOException, InterruptedException {
        return channel.call(new DetectPlatform());
    }

    /** The operating system and CPU of an agent, in release-asset terms. */
    record Platform(String os, String arch) implements Serializable {
        boolean windows() {
            return "windows".equals(os);
        }

        String ext() {
            return windows() ? "zip" : "tar.gz";
        }

        String binaryName() {
            return NipaInstallation.binaryName(!windows());
        }

        /** Maps the JVM's {@code os.name}/{@code os.arch} to linux|darwin|windows and amd64|arm64. */
        static Platform of(String osName, String osArch) throws IOException {
            String n = Util.fixNull(osName).toLowerCase(Locale.ROOT);
            String a = Util.fixNull(osArch).toLowerCase(Locale.ROOT);
            String os;
            if (n.startsWith("windows")) {
                os = "windows";
            } else if (n.startsWith("mac") || n.startsWith("darwin")) {
                os = "darwin";
            } else if (n.startsWith("linux")) {
                os = "linux";
            } else {
                throw new IOException("The nipa CLI is released for Linux, macOS and Windows, not " + osName);
            }
            String arch = switch (a) {
                case "amd64", "x86_64", "x64" -> "amd64";
                case "aarch64", "arm64" -> "arm64";
                default -> throw new IOException("The nipa CLI is released for amd64 and arm64, not " + osArch);
            };
            return new Platform(os, arch);
        }
    }

    /** Replaces {version}, {os}, {arch} and {ext}; any other placeholder is an error. */
    static String expand(String template, String version, Platform p) throws IOException {
        String s = template.replace("{version}", version)
                .replace("{os}", p.os())
                .replace("{arch}", p.arch())
                .replace("{ext}", p.ext());
        Matcher m = PLACEHOLDER.matcher(s);
        if (m.find()) {
            throw new IOException("Unknown placeholder " + m.group() + " in " + template
                    + "; use {version}, {os}, {arch} and {ext}");
        }
        return s;
    }

    /** Only http(s) URLs with a host are downloaded. */
    static String httpUrl(String value) throws IOException {
        try {
            URI uri = new URI(value);
            String scheme = uri.getScheme();
            if (uri.getHost() == null || !("https".equals(scheme) || "http".equals(scheme))) {
                throw new IOException("Only http(s) downloads are allowed, not " + value);
            }
            return value;
        } catch (URISyntaxException e) {
            throw new IOException("Invalid download URL " + value + ": " + e.getReason(), e);
        }
    }

    static FormValidation validateVersion(String value) {
        String v = Util.fixEmptyAndTrim(value);
        if (v == null) {
            return FormValidation.error("A release tag is required, e.g. v26.12.3");
        }
        if (v.startsWith("server-v")) {
            return FormValidation.error("server-v* tags are server-only releases without nipa CLI assets; use the matching v* tag");
        }
        if (!VERSION_PATTERN.matcher(v).matches()) {
            return FormValidation.error("Use a release tag such as v26.12.3 (letters, digits, '.', '_', '+', '-')");
        }
        return FormValidation.ok();
    }

    static FormValidation validateTemplate(String value) {
        String v = Util.fixEmptyAndTrim(value);
        if (v == null) {
            return FormValidation.ok("Uses the default GitHub release URL");
        }
        try {
            String sample = httpUrl(expand(v, "v1.0.0", new Platform("linux", "amd64")));
            if (sample.startsWith("http:")) {
                return FormValidation.warning("Plain http downloads can be tampered with; prefer https");
            }
            return FormValidation.ok();
        } catch (IOException e) {
            return FormValidation.error(e.getMessage());
        }
    }

    /** Detects the agent's platform. */
    static final class DetectPlatform extends MasterToSlaveCallable<Platform, IOException> {
        @Serial
        private static final long serialVersionUID = 1L;

        @Override
        public Platform call() throws IOException {
            return Platform.of(System.getProperty("os.name"), System.getProperty("os.arch"));
        }
    }

    /** The directory (relative to the install dir, "" for itself) holding the binary, or null. */
    static final class Locate extends MasterToSlaveFileCallable<String> {
        @Serial
        private static final long serialVersionUID = 1L;
        private final String binary;

        Locate(String binary) {
            this.binary = binary;
        }

        @Override
        public String invoke(File dir, VirtualChannel channel) {
            return locate(dir, binary);
        }
    }

    @CheckForNull
    static String locate(File dir, String binary) {
        if (new File(dir, binary).isFile()) {
            return "";
        }
        File[] children = dir.listFiles(File::isDirectory);
        if (children == null) {
            return null;
        }
        java.util.Arrays.sort(children);
        for (File child : children) {
            if (new File(child, binary).isFile()) {
                return child.getName();
            }
        }
        return null;
    }

    /** Downloads, verifies and extracts the archive into the install dir, on the agent. */
    static final class Install extends MasterToSlaveFileCallable<String> {
        @Serial
        private static final long serialVersionUID = 1L;
        private final String archiveUrl;
        private final String checksumsUrl;
        private final Platform platform;

        Install(String archiveUrl, @CheckForNull String checksumsUrl, Platform platform) {
            this.archiveUrl = archiveUrl;
            this.checksumsUrl = checksumsUrl;
            this.platform = platform;
        }

        /**
         * Downloads, verifies and extracts into a sibling staging directory; the
         * current installation in {@code dir} is replaced only once the new one
         * is complete, so a failed download or checksum keeps it intact.
         */
        @Override
        public String invoke(File dir, VirtualChannel channel) throws IOException, InterruptedException {
            String name = archiveName(archiveUrl);
            File parent = dir.getAbsoluteFile().getParentFile();
            Files.createDirectories(parent.toPath());
            File staging = Files.createTempDirectory(parent.toPath(), dir.getName() + ".installing-").toFile();
            try {
                String rel = fetchAndExtract(name, staging);
                if (dir.exists()) {
                    Util.deleteContentsRecursive(dir);
                }
                Files.createDirectories(dir.toPath());
                File[] children = staging.listFiles();
                if (children != null) {
                    for (File child : children) {
                        Files.move(child.toPath(), new File(dir, child.getName()).toPath());
                    }
                }
                return rel;
            } finally {
                Util.deleteRecursive(staging);
            }
        }

        private String fetchAndExtract(String name, File staging) throws IOException, InterruptedException {
            File archive = new File(staging, ".download-" + name);
            // one client per installation, closed (selector thread and pool) as soon as the files are fetched
            try (HttpClient http = HttpClient.newBuilder()
                    .followRedirects(HttpClient.Redirect.NORMAL)
                    .connectTimeout(Duration.ofSeconds(30))
                    .build()) {
                String actual = download(http, archiveUrl, archive);
                if (checksumsUrl != null) {
                    String expected = expectedSha256(fetchText(http, checksumsUrl), name);
                    if (expected == null) {
                        throw new IOException("No SHA-256 for " + name + " in " + checksumsUrl);
                    }
                    if (!expected.equalsIgnoreCase(actual)) {
                        throw new IOException("SHA-256 mismatch for " + name + ": expected " + expected + ", got "
                                + actual + "; refusing to install it");
                    }
                }
                FilePath target = new FilePath(staging);
                if (name.endsWith(".zip")) {
                    new FilePath(archive).unzip(target);
                } else {
                    new FilePath(archive).untar(target, FilePath.TarCompression.GZIP);
                }
            } finally {
                Files.deleteIfExists(archive.toPath());
            }
            String rel = locate(staging, platform.binaryName());
            if (rel == null) {
                throw new IOException("The archive " + name + " has no " + platform.binaryName()
                        + " at its top level or in its top directory");
            }
            File bin = new File(rel.isEmpty() ? staging : new File(staging, rel), platform.binaryName());
            if (!platform.windows() && !bin.setExecutable(true, false)) {
                throw new IOException("Cannot make " + bin + " executable");
            }
            return rel;
        }
    }

    /** The file name the archive URL ends with. */
    static String archiveName(String url) throws IOException {
        String path;
        try {
            path = new URI(url).getPath();
        } catch (URISyntaxException e) {
            throw new IOException("Invalid download URL " + url, e);
        }
        String name = path == null ? "" : path.substring(path.lastIndexOf('/') + 1);
        if (name.isEmpty() || name.equals("..") || name.equals(".")) {
            throw new IOException("The download URL " + url + " does not end with a file name");
        }
        return name;
    }

    /** Streams {@code url} into {@code out} and returns its hex SHA-256. */
    static String download(HttpClient http, String url, File out) throws IOException, InterruptedException {
        HttpResponse<InputStream> rsp = http.send(
                HttpRequest.newBuilder(URI.create(url)).timeout(Duration.ofMinutes(10)).GET().build(),
                HttpResponse.BodyHandlers.ofInputStream());
        MessageDigest sha = sha256();
        try (InputStream body = rsp.body()) {
            if (rsp.statusCode() != 200) {
                throw new IOException("Downloading " + url + " failed: HTTP " + rsp.statusCode());
            }
            try (InputStream in = new DigestInputStream(body, sha); OutputStream os = Files.newOutputStream(out.toPath())) {
                in.transferTo(os);
            }
        }
        return HexFormat.of().formatHex(sha.digest());
    }

    static String fetchText(HttpClient http, String url) throws IOException, InterruptedException {
        HttpResponse<InputStream> rsp = http.send(
                HttpRequest.newBuilder(URI.create(url)).timeout(Duration.ofMinutes(1)).GET().build(),
                HttpResponse.BodyHandlers.ofInputStream());
        try (InputStream body = rsp.body()) {
            if (rsp.statusCode() != 200) {
                throw new IOException("Downloading " + url + " failed: HTTP " + rsp.statusCode());
            }
            byte[] data = body.readNBytes(MAX_CHECKSUMS_BYTES + 1);
            if (data.length > MAX_CHECKSUMS_BYTES) {
                throw new IOException(url + " is larger than 1 MiB; it is not a checksums file");
            }
            return new String(data, StandardCharsets.UTF_8);
        }
    }

    /** The hash for {@code name} in a {@code sha256sum} listing ({@code <hex>  name} or {@code <hex> *name}). */
    @CheckForNull
    static String expectedSha256(String listing, String name) {
        for (String line : listing.split("\\R")) {
            String l = line.strip();
            int sp = l.indexOf(' ');
            if (sp != 64) {
                continue;
            }
            String file = l.substring(sp).strip();
            if (file.startsWith("*")) {
                file = file.substring(1);
            }
            if (file.equals(name) || file.endsWith("/" + name)) {
                return l.substring(0, 64).toLowerCase(Locale.ROOT);
            }
        }
        return null;
    }

    private static MessageDigest sha256() {
        try {
            return MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }

    @Extension
    @Symbol("nipaCli")
    public static class DescriptorImpl extends ToolInstallerDescriptor<NipaCliInstaller> {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Install the nipa CLI from a release";
        }

        @Override
        public boolean isApplicable(Class<? extends ToolInstallation> toolType) {
            return NipaInstallation.class.isAssignableFrom(toolType);
        }

        public String getDefaultUrl() {
            return DEFAULT_URL;
        }

        public String getDefaultChecksumsUrl() {
            return DEFAULT_CHECKSUMS_URL;
        }

        @POST
        public FormValidation doCheckVersion(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return validateVersion(value);
        }

        @POST
        public FormValidation doCheckUrl(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return validateTemplate(value);
        }

        @POST
        public FormValidation doCheckChecksumsUrl(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return validateTemplate(value);
        }

        @POST
        public FormValidation doCheckSkipChecksum(@QueryParameter boolean value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return value
                    ? FormValidation.warning("The downloaded archive is installed without verifying its SHA-256")
                    : FormValidation.ok();
        }
    }
}
