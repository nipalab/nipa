package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.EnvVars;
import hudson.Extension;
import hudson.Util;
import hudson.model.EnvironmentSpecific;
import hudson.model.Node;
import hudson.model.TaskListener;
import hudson.slaves.NodeSpecific;
import hudson.tools.ToolDescriptor;
import hudson.tools.ToolInstallation;
import hudson.tools.ToolInstaller;
import hudson.tools.ToolProperty;
import java.io.IOException;
import java.io.Serial;
import java.util.List;
import jenkins.model.Jenkins;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundConstructor;

/**
 * A {@code nipa} CLI known to Jenkins (Manage Jenkins › Tools › Nipa CLI). The
 * home is the directory that holds the {@code nipa} ({@code nipa.exe}) binary;
 * the {@link NipaCliInstaller} fills it in per agent.
 */
public class NipaInstallation extends ToolInstallation
        implements EnvironmentSpecific<NipaInstallation>, NodeSpecific<NipaInstallation> {
    @Serial
    private static final long serialVersionUID = 1L;

    @DataBoundConstructor
    public NipaInstallation(String name, String home, List<? extends ToolProperty<?>> properties) {
        super(Util.fixEmptyAndTrim(name), Util.fixEmptyAndTrim(home), properties);
    }

    /** The binary inside {@link #getHome()} for an agent of this kind, or null without a home. */
    @CheckForNull
    String executable(boolean unix) {
        String home = getHome();
        if (home == null) {
            return null;
        }
        String sep = unix ? "/" : "\\";
        String trimmed = home.endsWith("/") || home.endsWith("\\") ? home.substring(0, home.length() - 1) : home;
        return trimmed + sep + binaryName(unix);
    }

    static String binaryName(boolean unix) {
        return unix ? "nipa" : "nipa.exe";
    }

    /** Puts the binary's directory first on {@code PATH} for tools-aware steps. */
    @Override
    public void buildEnvVars(EnvVars env) {
        String home = getHome();
        if (home != null) {
            env.put("PATH+NIPA", home);
        }
    }

    @Override
    public NipaInstallation forEnvironment(EnvVars environment) {
        return new NipaInstallation(getName(), environment.expand(Util.fixNull(getHome())), getProperties().toList());
    }

    @Override
    public NipaInstallation forNode(@NonNull Node node, TaskListener log) throws IOException, InterruptedException {
        return new NipaInstallation(getName(), translateFor(node, log), getProperties().toList());
    }

    /** All configured installations. */
    @NonNull
    static NipaInstallation[] installations() {
        DescriptorImpl d = Jenkins.get().getDescriptorByType(DescriptorImpl.class);
        return d == null ? new NipaInstallation[0] : d.getInstallations();
    }

    @Extension
    @Symbol("nipa")
    public static class DescriptorImpl extends ToolDescriptor<NipaInstallation> {
        public DescriptorImpl() {
            load();
        }

        @NonNull
        @Override
        public String getDisplayName() {
            return "Nipa CLI";
        }

        @Override
        public void setInstallations(NipaInstallation... installations) {
            super.setInstallations(installations);
            save();
        }

        @Override
        public List<? extends ToolInstaller> getDefaultInstallers() {
            return List.of(new NipaCliInstaller(null, ""));
        }
    }
}
