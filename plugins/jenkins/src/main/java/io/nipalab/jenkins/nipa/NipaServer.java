package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.Util;
import hudson.model.AbstractDescribableImpl;
import hudson.model.Descriptor;
import hudson.util.FormValidation;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.ArrayList;
import java.util.Collections;
import java.util.List;
import java.util.regex.Pattern;
import jenkins.model.Jenkins;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;
import org.kohsuke.stapler.verb.POST;

/**
 * One Nipa server known to Jenkins (global configuration) and the projects on it
 * Jenkins builds. Tokens and webhook secrets live on the {@link NipaProject}s.
 */
public class NipaServer extends AbstractDescribableImpl<NipaServer> {
    static final Pattern ID_PATTERN = Pattern.compile("[A-Za-z0-9][A-Za-z0-9._-]*");

    private final String id;
    private final String url;
    private boolean skipTlsVerify;
    private String cliDownloadUrl;
    private List<NipaProject> projects = new ArrayList<>();

    @DataBoundConstructor
    public NipaServer(String id, String url) {
        this.id = Util.fixEmptyAndTrim(id);
        this.url = NipaApiClient.stripTrailingSlash(url);
    }

    public String getId() {
        return id;
    }

    public String getUrl() {
        return url;
    }

    public boolean isSkipTlsVerify() {
        return skipTlsVerify;
    }

    @DataBoundSetter
    public void setSkipTlsVerify(boolean skipTlsVerify) {
        this.skipTlsVerify = skipTlsVerify;
    }

    public String getCliDownloadUrl() {
        return cliDownloadUrl;
    }

    /**
     * Optional URL template the phase-2 tool installer downloads the {@code nipa}
     * CLI from; {@code {version}}, {@code {os}} and {@code {arch}} are substituted.
     */
    @DataBoundSetter
    public void setCliDownloadUrl(String cliDownloadUrl) {
        this.cliDownloadUrl = Util.fixEmptyAndTrim(cliDownloadUrl);
    }

    /** The Nipa projects (token + webhook secret each) Jenkins builds from this server. */
    @NonNull
    public List<NipaProject> getProjects() {
        return projects == null ? Collections.emptyList() : Collections.unmodifiableList(projects);
    }

    @DataBoundSetter
    public void setProjects(@CheckForNull List<NipaProject> projects) {
        this.projects = projects == null ? new ArrayList<>() : new ArrayList<>(projects);
    }

    /** The project binding for {@code org/project}, or null. */
    @CheckForNull
    public NipaProject findProject(@CheckForNull String org, @CheckForNull String project) {
        for (NipaProject p : getProjects()) {
            if (p.is(org, project)) {
                return p;
            }
        }
        return null;
    }

    @Extension
    public static class DescriptorImpl extends Descriptor<NipaServer> {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Nipa server";
        }

        @POST
        public FormValidation doCheckId(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            String v = Util.fixEmptyAndTrim(value);
            if (v == null) {
                return FormValidation.error("An ID is required; jobs and steps refer to the server by it");
            }
            if (!ID_PATTERN.matcher(v).matches()) {
                return FormValidation.error("Use letters, digits, '.', '_' or '-'");
            }
            return FormValidation.ok();
        }

        @POST
        public FormValidation doCheckUrl(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return validateUrl(value);
        }

        @POST
        public FormValidation doCheckCliDownloadUrl(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return validateCliDownloadUrl(value);
        }

        static FormValidation validateCliDownloadUrl(String value) {
            String v = Util.fixEmptyAndTrim(value);
            if (v == null) {
                return FormValidation.ok();
            }
            String sample = v.replace("{version}", "1.0.0").replace("{os}", "linux").replace("{arch}", "amd64");
            if (sample.contains("{") || sample.contains("}")) {
                return FormValidation.error("Only the {version}, {os} and {arch} placeholders are supported");
            }
            FormValidation url = validateUrl(sample);
            if (url.kind == FormValidation.Kind.ERROR) {
                return url;
            }
            if (sample.startsWith("http:")) {
                return FormValidation.warning("Plain http downloads can be tampered with; prefer https");
            }
            return FormValidation.ok();
        }

        static FormValidation validateUrl(String value) {
            String v = Util.fixEmptyAndTrim(value);
            if (v == null) {
                return FormValidation.error("The server URL is required");
            }
            try {
                URI uri = new URI(v);
                String scheme = uri.getScheme();
                if (scheme == null || uri.getHost() == null
                        || !(scheme.equals("http") || scheme.equals("https"))) {
                    return FormValidation.error("Enter an http(s) URL such as https://nipa.example.com");
                }
                if (uri.getQuery() != null || uri.getFragment() != null) {
                    return FormValidation.error("The URL must not have a query or fragment");
                }
                if (scheme.equals("http")) {
                    return FormValidation.warning("Plain http sends the service token unencrypted");
                }
                return FormValidation.ok();
            } catch (URISyntaxException e) {
                return FormValidation.error("Invalid URL: " + e.getReason());
            }
        }

        /** {@code GET /version} only; each project's own Test connection checks its token. */
        @POST
        public FormValidation doTestConnection(@QueryParameter String url, @QueryParameter boolean skipTlsVerify) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            FormValidation urlCheck = validateUrl(url);
            if (urlCheck.kind == FormValidation.Kind.ERROR) {
                return urlCheck;
            }
            try {
                NipaModels.Version v = new NipaApiClient(url, null, skipTlsVerify).getVersion();
                return FormValidation.ok(
                        "Connected to Nipa " + (v.version() == null ? "(unknown version)" : v.version()));
            } catch (IOException e) {
                return FormValidation.error("Cannot reach Nipa: " + e.getMessage());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return FormValidation.error("Interrupted");
            }
        }
    }
}
