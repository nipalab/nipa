package io.nipalab.jenkins.nipa;

import com.cloudbees.plugins.credentials.CredentialsMatchers;
import com.cloudbees.plugins.credentials.CredentialsProvider;
import com.cloudbees.plugins.credentials.common.StandardListBoxModel;
import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.Extension;
import hudson.Util;
import hudson.model.AbstractDescribableImpl;
import hudson.model.Descriptor;
import hudson.security.ACL;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import hudson.util.Secret;
import java.io.IOException;
import java.net.URI;
import java.net.URISyntaxException;
import java.util.Collections;
import java.util.regex.Pattern;
import jenkins.model.Jenkins;
import org.jenkinsci.plugins.plaincredentials.StringCredentials;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;
import org.kohsuke.stapler.verb.POST;

/** One Nipa server known to Jenkins (global configuration). */
public class NipaServer extends AbstractDescribableImpl<NipaServer> {
    static final Pattern ID_PATTERN = Pattern.compile("[A-Za-z0-9][A-Za-z0-9._-]*");

    private final String id;
    private final String url;
    private String credentialsId;
    private String webhookSecretCredentialsId;
    private boolean skipTlsVerify;
    private String cliDownloadUrl;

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

    public String getCredentialsId() {
        return credentialsId;
    }

    @DataBoundSetter
    public void setCredentialsId(String credentialsId) {
        this.credentialsId = Util.fixEmptyAndTrim(credentialsId);
    }

    public String getWebhookSecretCredentialsId() {
        return webhookSecretCredentialsId;
    }

    @DataBoundSetter
    public void setWebhookSecretCredentialsId(String webhookSecretCredentialsId) {
        this.webhookSecretCredentialsId = Util.fixEmptyAndTrim(webhookSecretCredentialsId);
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

    /** The webhook signing secret, or null when none is configured or found. */
    @CheckForNull
    Secret webhookSecret() {
        return lookupSecret(webhookSecretCredentialsId);
    }

    /** A REST client authenticated with this server's service token. */
    @NonNull
    public NipaApiClient client() throws AbortException {
        Secret token = lookupSecret(credentialsId);
        if (token == null) {
            throw new AbortException("Nipa server '" + id + "' has no service token credential (Secret text) configured"
                    + " or the credential '" + credentialsId + "' was not found");
        }
        return new NipaApiClient(url, token.getPlainText(), skipTlsVerify);
    }

    /** Looks up a global {@link StringCredentials} by id as SYSTEM. */
    @CheckForNull
    static Secret lookupSecret(@CheckForNull String credentialsId) {
        if (Util.fixEmpty(credentialsId) == null) {
            return null;
        }
        StringCredentials c = CredentialsMatchers.firstOrNull(
                CredentialsProvider.lookupCredentialsInItemGroup(
                        StringCredentials.class, Jenkins.get(), ACL.SYSTEM2, Collections.emptyList()),
                CredentialsMatchers.withId(credentialsId));
        return c == null ? null : c.getSecret();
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

        @POST
        public ListBoxModel doFillCredentialsIdItems(@QueryParameter String credentialsId) {
            return secretTextItems(credentialsId);
        }

        @POST
        public ListBoxModel doFillWebhookSecretCredentialsIdItems(@QueryParameter String webhookSecretCredentialsId) {
            return secretTextItems(webhookSecretCredentialsId);
        }

        private static ListBoxModel secretTextItems(String current) {
            StandardListBoxModel result = new StandardListBoxModel();
            if (!Jenkins.get().hasPermission(Jenkins.ADMINISTER)) {
                return result.includeCurrentValue(current);
            }
            return result.includeEmptyValue()
                    .includeMatchingAs(
                            ACL.SYSTEM2,
                            Jenkins.get(),
                            StringCredentials.class,
                            Collections.emptyList(),
                            CredentialsMatchers.always())
                    .includeCurrentValue(current);
        }

        @POST
        public FormValidation doTestConnection(
                @QueryParameter String url,
                @QueryParameter String credentialsId,
                @QueryParameter boolean skipTlsVerify) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            FormValidation urlCheck = validateUrl(url);
            if (urlCheck.kind == FormValidation.Kind.ERROR) {
                return urlCheck;
            }
            Secret token = lookupSecret(credentialsId);
            try {
                NipaModels.Version v = new NipaApiClient(url, null, skipTlsVerify).getVersion();
                String found = "Connected to Nipa " + (v.version() == null ? "(unknown version)" : v.version());
                if (Util.fixEmpty(credentialsId) == null) {
                    return FormValidation.warning(found + ", but no service token is selected");
                }
                if (token == null) {
                    return FormValidation.error(found + ", but the service token credential was not found");
                }
                if (!token.getPlainText().startsWith("nipa_st_")) {
                    return FormValidation.warning(found + ", but the token does not look like a project service token (nipa_st_...)");
                }
                return FormValidation.ok(found);
            } catch (IOException e) {
                return FormValidation.error("Cannot reach Nipa: " + e.getMessage());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return FormValidation.error("Interrupted");
            }
        }
    }
}
