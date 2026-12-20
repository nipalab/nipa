package io.nipalab.jenkins.nipa;

import com.cloudbees.plugins.credentials.CredentialsMatchers;
import com.cloudbees.plugins.credentials.CredentialsProvider;
import com.cloudbees.plugins.credentials.common.StandardListBoxModel;
import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.Util;
import hudson.model.AbstractDescribableImpl;
import hudson.model.Descriptor;
import hudson.security.ACL;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import hudson.util.Secret;
import java.io.IOException;
import java.util.Collections;
import jenkins.model.Jenkins;
import org.jenkinsci.plugins.plaincredentials.StringCredentials;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;
import org.kohsuke.stapler.verb.POST;

/**
 * One Nipa project under a {@link NipaServer}: its service token and the
 * signing secret of its webhook. Both are per project in Nipa (a service token
 * is bound to one project; every webhook gets its own server-generated secret),
 * so a server entry holds one of these per project Jenkins builds.
 */
public class NipaProject extends AbstractDescribableImpl<NipaProject> {
    private final String org;
    private final String project;
    private String credentialsId;
    private String webhookSecretCredentialsId;

    @DataBoundConstructor
    public NipaProject(String org, String project) {
        this.org = Util.fixNull(org).strip();
        this.project = Util.fixNull(project).strip();
    }

    public String getOrg() {
        return org;
    }

    public String getProject() {
        return project;
    }

    public String getCredentialsId() {
        return credentialsId;
    }

    /** Secret text credential holding the project service token ({@code nipa_st_...}). */
    @DataBoundSetter
    public void setCredentialsId(String credentialsId) {
        this.credentialsId = Util.fixEmptyAndTrim(credentialsId);
    }

    public String getWebhookSecretCredentialsId() {
        return webhookSecretCredentialsId;
    }

    /** Secret text credential holding the signing secret of this project's webhook. */
    @DataBoundSetter
    public void setWebhookSecretCredentialsId(String webhookSecretCredentialsId) {
        this.webhookSecretCredentialsId = Util.fixEmptyAndTrim(webhookSecretCredentialsId);
    }

    /** {@code org/project}. */
    public String getSlug() {
        return org + "/" + project;
    }

    boolean is(@CheckForNull String org, @CheckForNull String project) {
        return this.org.equals(org) && this.project.equals(project);
    }

    /** The webhook signing secret, or null when none is configured or found. */
    @CheckForNull
    Secret webhookSecret() {
        return lookupSecret(webhookSecretCredentialsId);
    }

    /** The service token, or null when none is configured or found. */
    @CheckForNull
    Secret token() {
        return lookupSecret(credentialsId);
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
    public static class DescriptorImpl extends Descriptor<NipaProject> {
        @NonNull
        @Override
        public String getDisplayName() {
            return "Nipa project";
        }

        @POST
        public FormValidation doCheckOrg(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return required(value, "The organization slug is required, e.g. acme");
        }

        @POST
        public FormValidation doCheckProject(@QueryParameter String value) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            return required(value, "The project slug is required, e.g. game");
        }

        private static FormValidation required(String value, String message) {
            return Util.fixEmptyAndTrim(value) == null ? FormValidation.error(message) : FormValidation.ok();
        }

        @POST
        public ListBoxModel doFillCredentialsIdItems(@QueryParameter String credentialsId) {
            return secretTextItems(credentialsId);
        }

        @POST
        public ListBoxModel doFillWebhookSecretCredentialsIdItems(@QueryParameter String webhookSecretCredentialsId) {
            return secretTextItems(webhookSecretCredentialsId);
        }

        @POST
        public FormValidation doCheckCredentialsId(@QueryParameter String value) {
            return checkSecretCredential(value,
                    "Select or add the project's service token; resolving refs and nipaReportCheck fail without it.");
        }

        @POST
        public FormValidation doCheckWebhookSecretCredentialsId(@QueryParameter String value) {
            return checkSecretCredential(value,
                    "No webhook secret: every delivery for this project is rejected (401) until one is selected.");
        }

        static FormValidation checkSecretCredential(String value, String whenEmpty) {
            if (!Jenkins.get().hasPermission(Jenkins.ADMINISTER)) {
                return FormValidation.ok();
            }
            if (Util.fixEmptyAndTrim(value) == null) {
                return FormValidation.warning(whenEmpty);
            }
            if (lookupSecret(value) == null) {
                return FormValidation.error("No global Secret text credential with id '" + value + "'");
            }
            return FormValidation.ok();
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

        /**
         * {@code GET /version}, then {@code GET /api/v1/orgs/{org}/projects/{project}}
         * with the selected token. {@code url} and {@code skipTlsVerify} come from
         * the enclosing server entry. The token is never echoed.
         */
        @POST
        public FormValidation doTestConnection(
                @QueryParameter String url,
                @QueryParameter boolean skipTlsVerify,
                @QueryParameter String org,
                @QueryParameter String project,
                @QueryParameter String credentialsId) {
            Jenkins.get().checkPermission(Jenkins.ADMINISTER);
            FormValidation urlCheck = NipaServer.DescriptorImpl.validateUrl(url);
            if (urlCheck.kind == FormValidation.Kind.ERROR) {
                return urlCheck;
            }
            String o = Util.fixEmptyAndTrim(org);
            String p = Util.fixEmptyAndTrim(project);
            if (o == null || p == null) {
                return FormValidation.error("Enter the organization and the project first");
            }
            String found;
            try {
                NipaModels.Version v = new NipaApiClient(url, null, skipTlsVerify).getVersion();
                found = "Connected to Nipa " + (v.version() == null ? "(unknown version)" : v.version());
            } catch (IOException e) {
                return FormValidation.error("Cannot reach Nipa: " + e.getMessage());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return FormValidation.error("Interrupted");
            }
            if (Util.fixEmpty(credentialsId) == null) {
                return FormValidation.warning(found + ", but no service token is selected");
            }
            Secret token = lookupSecret(credentialsId);
            if (token == null) {
                return FormValidation.error(found + ", but the service token credential was not found");
            }
            try {
                new NipaApiClient(url, token.getPlainText(), skipTlsVerify).getProject(o, p);
            } catch (IOException e) {
                return FormValidation.error(found + ", but " + o + "/" + p + " is not readable with the token: "
                        + e.getMessage());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return FormValidation.error("Interrupted");
            }
            if (!token.getPlainText().startsWith("nipa_st_")) {
                return FormValidation.warning(found + "; " + o + "/" + p
                        + " is readable, but the token does not look like a project service token (nipa_st_...)");
            }
            return FormValidation.ok(found + "; " + o + "/" + p + " is readable with the service token");
        }
    }
}
