package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.EnvVars;
import hudson.model.EnvironmentContributingAction;
import hudson.model.InvisibleAction;
import hudson.model.Run;
import java.util.Collections;
import java.util.Map;
import java.util.TreeMap;

/** Exposes {@code NIPA_CHECKOUT_*} of the latest {@code nipaCheckout} in a build to later steps. */
public class NipaCheckoutAction extends InvisibleAction implements EnvironmentContributingAction {
    private final TreeMap<String, String> values;
    @CheckForNull
    private final String projectUrl;

    public NipaCheckoutAction(Map<String, String> values) {
        this(values, null);
    }

    /** @param projectUrl the checked-out project's page in the Nipa web UI, for the build page link */
    public NipaCheckoutAction(Map<String, String> values, @CheckForNull String projectUrl) {
        this.values = new TreeMap<>(values);
        this.projectUrl = projectUrl;
    }

    @CheckForNull
    public String getProjectUrl() {
        return projectUrl;
    }

    public Map<String, String> getValues() {
        return Collections.unmodifiableMap(values);
    }

    @Override
    public void buildEnvironment(@NonNull Run<?, ?> run, @NonNull EnvVars env) {
        env.putAll(values);
    }
}
