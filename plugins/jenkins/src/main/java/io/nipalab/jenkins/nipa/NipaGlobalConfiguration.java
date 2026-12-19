package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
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

/** Manage Jenkins › System › Nipa: the list of Nipa servers. */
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

    @DataBoundSetter
    public void setServers(@CheckForNull List<NipaServer> servers) {
        this.servers = servers == null ? new ArrayList<>() : new ArrayList<>(servers);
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

    @Override
    public boolean configure(StaplerRequest2 req, JSONObject json) throws Descriptor.FormException {
        List<NipaServer> list = req.bindJSONToList(NipaServer.class, json.opt("servers"));
        Set<String> ids = new HashSet<>();
        for (NipaServer s : list) {
            if (s.getId() == null || !NipaServer.ID_PATTERN.matcher(s.getId()).matches()) {
                throw new Descriptor.FormException("Every Nipa server needs a valid ID", "servers");
            }
            if (!ids.add(s.getId())) {
                throw new Descriptor.FormException("Duplicate Nipa server ID: " + s.getId(), "servers");
            }
        }
        setServers(list);
        return true;
    }
}
