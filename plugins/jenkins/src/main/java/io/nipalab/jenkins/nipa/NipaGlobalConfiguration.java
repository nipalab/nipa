package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.Extension;
import hudson.ExtensionList;
import hudson.model.Descriptor;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import jenkins.model.GlobalConfiguration;
import net.sf.json.JSONObject;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.StaplerRequest2;

/** Manage Jenkins › System › Nipa: the list of Nipa servers, each with its projects. */
@Extension
@Symbol("nipa")
public class NipaGlobalConfiguration extends GlobalConfiguration {
    private List<NipaServer> servers = new ArrayList<>();

    public NipaGlobalConfiguration() {
        load();
    }

    @NonNull
    public static NipaGlobalConfiguration get() {
        return ExtensionList.lookupSingleton(NipaGlobalConfiguration.class);
    }

    @NonNull
    public List<NipaServer> getServers() {
        return servers == null ? Collections.emptyList() : Collections.unmodifiableList(servers);
    }

    /**
     * Replaces the servers after the same checks as the form ({@link #validate}),
     * so Configuration as Code (which binds through this setter) refuses a
     * duplicate server id or project like the UI does.
     *
     * @throws IllegalArgumentException when the list is invalid; nothing is changed then
     */
    @DataBoundSetter
    public void setServers(@CheckForNull List<NipaServer> servers) {
        List<NipaServer> list = servers == null ? new ArrayList<>() : new ArrayList<>(servers);
        try {
            validate(list);
        } catch (Descriptor.FormException e) {
            throw new IllegalArgumentException(e.getMessage(), e);
        }
        this.servers = list;
        save();
    }

    /**
     * The server with this id; with a blank id, the only configured server (if
     * exactly one exists).
     */
    @CheckForNull
    public NipaServer findServer(@CheckForNull String id) {
        List<NipaServer> all = getServers();
        if (id == null || id.isBlank()) {
            return all.size() == 1 ? all.get(0) : null;
        }
        for (NipaServer s : all) {
            if (id.equals(s.getId())) {
                return s;
            }
        }
        return null;
    }

    /**
     * Every configured project {@code org/project}, on the server with this id
     * or, with a blank id, on any server (in configuration order).
     */
    @NonNull
    List<NipaBinding> bindings(@CheckForNull String serverId, @CheckForNull String org, @CheckForNull String project) {
        String sid = serverId == null || serverId.isBlank() ? null : serverId;
        List<NipaBinding> found = new ArrayList<>();
        for (NipaServer s : getServers()) {
            if (sid != null && !sid.equals(s.getId())) {
                continue;
            }
            NipaProject p = s.findProject(org, project);
            if (p != null) {
                found.add(new NipaBinding(s, p));
            }
        }
        return found;
    }

    /**
     * The configured project a step takes its token from; with no server id it
     * must be configured under exactly one server. {@code who} prefixes the
     * error messages (the step name).
     */
    @NonNull
    NipaBinding resolveBinding(String who, @CheckForNull String serverId, String org, String project)
            throws AbortException {
        List<NipaBinding> found = bindings(serverId, org, project);
        boolean anyServer = serverId == null || serverId.isBlank();
        if (found.isEmpty()) {
            throw new AbortException(who + ": no Nipa project " + org + "/" + project + " is configured"
                    + (anyServer ? "" : " under server '" + serverId + "'")
                    + " (Manage Jenkins → System → Nipa)");
        }
        if (found.size() > 1) {
            StringBuilder ids = new StringBuilder();
            for (NipaBinding b : found) {
                ids.append(ids.length() == 0 ? "" : ", ").append(b.serverId());
            }
            throw new AbortException(who + ": " + org + "/" + project
                    + " is configured on several Nipa servers (" + ids + "); set server:");
        }
        return found.get(0);
    }

    @Override
    public boolean configure(StaplerRequest2 req, JSONObject json) throws Descriptor.FormException {
        List<NipaServer> list = req.bindJSONToList(NipaServer.class, json.opt("servers"));
        validate(list); // as a FormException, which the form shows next to the field
        setServers(list);
        return true;
    }

    /** Server ids are valid and unique; every project has org and project, unique within its server. */
    static void validate(List<NipaServer> list) throws Descriptor.FormException {
        Set<String> ids = new HashSet<>();
        for (NipaServer s : list) {
            if (s.getId() == null || !NipaServer.ID_PATTERN.matcher(s.getId()).matches()) {
                throw new Descriptor.FormException("Every Nipa server needs a valid ID", "servers");
            }
            if (!ids.add(s.getId())) {
                throw new Descriptor.FormException("Duplicate Nipa server ID: " + s.getId(), "servers");
            }
            Set<String> slugs = new HashSet<>();
            for (NipaProject p : s.getProjects()) {
                if (p.getOrg().isEmpty() || p.getProject().isEmpty()) {
                    throw new Descriptor.FormException(
                            "Every Nipa project of server " + s.getId() + " needs an organization and a project", "servers");
                }
                if (!slugs.add(p.getSlug())) {
                    throw new Descriptor.FormException(
                            "Duplicate Nipa project " + p.getSlug() + " on server " + s.getId(), "servers");
                }
            }
        }
    }
}
