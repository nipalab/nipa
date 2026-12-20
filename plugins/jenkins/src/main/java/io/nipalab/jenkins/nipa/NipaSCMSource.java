package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.AbortException;
import hudson.Extension;
import hudson.Util;
import hudson.model.Action;
import hudson.model.Item;
import hudson.model.TaskListener;
import hudson.scm.SCM;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import java.io.IOException;
import java.util.ArrayList;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Set;
import jenkins.scm.api.SCMHead;
import jenkins.scm.api.SCMHeadCategory;
import jenkins.scm.api.SCMHeadEvent;
import jenkins.scm.api.SCMHeadObserver;
import jenkins.scm.api.SCMProbe;
import jenkins.scm.api.SCMProbeStat;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMSource;
import jenkins.scm.api.SCMSourceCriteria;
import jenkins.scm.api.SCMSourceDescriptor;
import jenkins.scm.api.SCMSourceEvent;
import jenkins.scm.api.SCMSourceOwner;
import jenkins.scm.api.metadata.ObjectMetadataAction;
import jenkins.scm.api.trait.SCMSourceRequest;
import jenkins.scm.api.trait.SCMSourceTrait;
import jenkins.scm.api.trait.SCMSourceTraitDescriptor;
import jenkins.scm.impl.ChangeRequestSCMHeadCategory;
import jenkins.scm.impl.TagSCMHeadCategory;
import jenkins.scm.impl.UncategorizedSCMHeadCategory;
import jenkins.scm.impl.form.NamedArrayList;
import jenkins.scm.impl.trait.Discovery;
import jenkins.scm.impl.trait.Selection;
import org.jenkinsci.Symbol;
import org.kohsuke.stapler.AncestorInPath;
import org.kohsuke.stapler.DataBoundConstructor;
import org.kohsuke.stapler.DataBoundSetter;
import org.kohsuke.stapler.QueryParameter;
import org.kohsuke.stapler.verb.POST;

/**
 * Multibranch branch source for ONE Nipa project (service tokens are bound to a
 * project, so there is no organization folder). Discovers branches, open merge
 * requests ({@code MR-<n>}) and tags through the REST API with the configured
 * project's service token, and reads files (the Jenkinsfile) over
 * {@code GET .../tree} and {@code GET .../blob} at the head's commit.
 */
public class NipaSCMSource extends SCMSource {
    static final String WHO = "Nipa branch source";
    /**
     * Version of the saved trait list. 0 (absent in XML) = saved before
     * automatic MR checks existed: {@link #readResolve} adds
     * {@link NipaReportChecksTrait} once, so checks are on by default for old
     * jobs too. A source saved since then keeps whatever its traits say, so
     * removing the trait persists.
     */
    static final int TRAITS_VERSION = 1;

    private final String org;
    private final String project;
    @CheckForNull
    private String server;
    private List<SCMSourceTrait> traits;
    private int traitsVersion;

    @DataBoundConstructor
    public NipaSCMSource(String org, String project) {
        this.org = Util.fixNull(org).strip();
        this.project = Util.fixNull(project).strip();
        this.traits = defaultTraits();
        this.traitsVersion = TRAITS_VERSION;
    }

    static List<SCMSourceTrait> defaultTraits() {
        List<SCMSourceTrait> t = new ArrayList<>();
        t.add(new NipaBranchDiscoveryTrait(NipaBranchDiscoveryTrait.EXCLUDE_MR_BRANCHES));
        t.add(new NipaMergeRequestDiscoveryTrait());
        t.add(new NipaReportChecksTrait());
        return t;
    }

    protected Object readResolve() {
        if (traits == null) {
            traits = defaultTraits();
        } else if (traitsVersion < 1 && reportChecksTrait() == null) {
            traits = new ArrayList<>(traits);
            traits.add(new NipaReportChecksTrait());
        }
        traitsVersion = TRAITS_VERSION;
        return this;
    }

    /** The automatic MR check settings, or null when the source does not report checks. */
    @CheckForNull
    NipaReportChecksTrait reportChecksTrait() {
        for (SCMSourceTrait t : getTraits()) {
            if (t instanceof NipaReportChecksTrait r) {
                return r;
            }
        }
        return null;
    }

    /** The project's page in the Nipa web UI, or null when the project is not configured. */
    @CheckForNull
    String webUrl() {
        return NipaWebLinks.configured(server, org, project);
    }

    public String getOrg() {
        return org;
    }

    public String getProject() {
        return project;
    }

    @CheckForNull
    public String getServer() {
        return server;
    }

    /** Server id; blank means the only server with this project. */
    @DataBoundSetter
    public void setServer(@CheckForNull String server) {
        this.server = Util.fixEmptyAndTrim(server);
    }

    @NonNull
    @Override
    public List<SCMSourceTrait> getTraits() {
        return traits == null ? List.of() : List.copyOf(traits);
    }

    @DataBoundSetter
    @Override
    public void setTraits(@CheckForNull List<SCMSourceTrait> traits) {
        this.traits = new ArrayList<>(Util.fixNull(traits));
    }

    /** Whether a verified webhook of {@code serverId}'s {@code org/project} concerns this source. */
    boolean matches(String serverId, String org, String project) {
        return this.org.equals(org) && this.project.equals(project) && (server == null || server.equals(serverId));
    }

    /** The configured project whose token this source uses. */
    @NonNull
    NipaBinding binding() throws AbortException {
        return NipaGlobalConfiguration.get().resolveBinding(WHO, server, org, project);
    }

    @NonNull
    NipaApiClient client() throws AbortException {
        return binding().client();
    }

    @Override
    protected void retrieve(@CheckForNull SCMSourceCriteria criteria, @NonNull SCMHeadObserver observer,
            @CheckForNull SCMHeadEvent<?> event, @NonNull TaskListener listener)
            throws IOException, InterruptedException {
        NipaApiClient client = client();
        try (NipaSCMSourceRequest request = new NipaSCMSourceContext(criteria, observer)
                .withTraits(getTraits())
                .newRequest(this, listener)) {
            Map<String, String> branchHeads = new LinkedHashMap<>();
            if (request.isFetchBranches() || request.isFetchMergeRequests()) {
                for (NipaModels.Branch b : client.getBranches(org, project)) {
                    if (b.name() != null && !blank(b.commitId())) {
                        branchHeads.put(b.name(), b.commitId());
                    }
                }
            }
            if (request.needsMergeRequests()) {
                request.setMergeRequests(client.getOpenMergeRequests(org, project));
            }
            if (request.isFetchBranches() && fetchBranches(request, branchHeads, listener)) {
                return;
            }
            if (request.isFetchMergeRequests() && fetchMergeRequests(request, branchHeads, listener)) {
                return;
            }
            if (request.isFetchTags()) {
                fetchTags(request, client, listener);
            }
        }
    }

    private boolean fetchBranches(NipaSCMSourceRequest request, Map<String, String> heads, TaskListener listener)
            throws IOException, InterruptedException {
        listener.getLogger().format("Checking branches of %s/%s...%n", org, project);
        int count = 0;
        for (Map.Entry<String, String> e : heads.entrySet()) {
            count++;
            NipaBranchSCMHead head = new NipaBranchSCMHead(e.getKey());
            if (request.process(head, new NipaSCMRevision(head, e.getValue()), this::probe, witness(listener))) {
                listener.getLogger().format("%d branches were processed (query complete)%n", count);
                return true;
            }
        }
        listener.getLogger().format("%d branches were processed%n", count);
        return false;
    }

    private boolean fetchMergeRequests(NipaSCMSourceRequest request, Map<String, String> branchHeads,
            TaskListener listener) throws IOException, InterruptedException {
        listener.getLogger().format("Checking open merge requests of %s/%s...%n", org, project);
        int count = 0;
        for (NipaModels.MergeRequest mr : request.getMergeRequests()) {
            if (!mr.isOpen() || blank(mr.sourceBranch()) || blank(mr.targetBranch())) {
                continue;
            }
            String commit = branchHeads.get(mr.sourceBranch());
            if (commit == null) {
                listener.getLogger().format("Skipping MR-%d: its source branch %s has no commits or no longer exists%n",
                        mr.number(), mr.sourceBranch());
                continue;
            }
            count++;
            NipaMergeRequestSCMHead head =
                    new NipaMergeRequestSCMHead(mr.number(), mr.sourceBranch(), mr.targetBranch(), mr.title());
            if (request.process(head, new NipaSCMRevision(head, commit), this::probe, witness(listener))) {
                listener.getLogger().format("%d merge requests were processed (query complete)%n", count);
                return true;
            }
        }
        listener.getLogger().format("%d merge requests were processed%n", count);
        return false;
    }

    private void fetchTags(NipaSCMSourceRequest request, NipaApiClient client, TaskListener listener)
            throws IOException, InterruptedException {
        listener.getLogger().format("Checking tags of %s/%s...%n", org, project);
        int count = 0;
        for (NipaModels.Tag tag : client.getTags(org, project)) {
            if (tag.name() == null || blank(tag.commitId())) {
                continue;
            }
            count++;
            NipaTagSCMHead head = new NipaTagSCMHead(tag.name(), tag.createdAtMillis());
            if (request.process(head, new NipaSCMRevision(head, tag.commitId()), this::probe, witness(listener))) {
                break;
            }
        }
        listener.getLogger().format("%d tags were processed%n", count);
    }

    private SCMSourceCriteria.Probe probe(SCMHead head, SCMRevision revision) throws IOException {
        return createProbe(head, revision);
    }

    private static <H extends SCMHead, R extends SCMRevision> SCMSourceRequest.Witness<H, R> witness(
            TaskListener listener) {
        return (head, revision, isMatch) -> listener.getLogger().format("    %s %s: %s%n", head.getPronoun(),
                head.getName(), isMatch ? "met criteria at " + revision : "does not meet criteria");
    }

    @Override
    protected SCMRevision retrieve(@NonNull SCMHead head, @NonNull TaskListener listener)
            throws IOException, InterruptedException {
        NipaApiClient client = client();
        try {
            if (head instanceof NipaMergeRequestSCMHead mrHead) {
                NipaModels.MergeRequest mr = client.getMergeRequest(org, project, mrHead.getNumber());
                if (!mr.isOpen()) {
                    return null;
                }
                return new NipaSCMRevision(head, client.getBranchHead(org, project, mr.sourceBranch()));
            }
            if (head instanceof NipaTagSCMHead) {
                NipaModels.Tag tag = client.getTag(org, project, head.getName());
                return blank(tag.commitId()) ? null : new NipaSCMRevision(head, tag.commitId());
            }
            return new NipaSCMRevision(head, client.getBranchHead(org, project, head.getName()));
        } catch (NipaApiException e) {
            if (e.isNotFound()) {
                return null;
            }
            throw e;
        }
    }

    /** {@code MR-<n>}, else a branch, else a tag of that name. */
    @Override
    protected SCMRevision retrieve(@NonNull String thingName, @NonNull TaskListener listener, @CheckForNull Item context)
            throws IOException, InterruptedException {
        NipaApiClient client = client();
        long number = NipaMergeRequestSCMHead.parseNumber(thingName);
        if (number > 0) {
            NipaModels.MergeRequest mr = notFoundAsNull(() -> client.getMergeRequest(org, project, number));
            if (mr != null && mr.isOpen()) {
                NipaMergeRequestSCMHead head =
                        new NipaMergeRequestSCMHead(mr.number(), mr.sourceBranch(), mr.targetBranch(), mr.title());
                return retrieve(head, listener);
            }
            return null;
        }
        String commit = notFoundAsNull(() -> client.getBranchHead(org, project, thingName));
        if (commit != null) {
            return new NipaSCMRevision(new NipaBranchSCMHead(thingName), commit);
        }
        NipaModels.Tag tag = notFoundAsNull(() -> client.getTag(org, project, thingName));
        if (tag != null && !blank(tag.commitId())) {
            return new NipaSCMRevision(new NipaTagSCMHead(tag.name(), tag.createdAtMillis()), tag.commitId());
        }
        return null;
    }

    @NonNull
    @Override
    protected Set<String> retrieveRevisions(@NonNull TaskListener listener, @CheckForNull Item context)
            throws IOException, InterruptedException {
        NipaApiClient client = client();
        Set<String> names = new LinkedHashSet<>();
        for (NipaModels.Branch b : client.getBranches(org, project)) {
            names.add(b.name());
        }
        for (NipaModels.Tag t : client.getTags(org, project)) {
            names.add(t.name());
        }
        for (NipaModels.MergeRequest mr : client.getOpenMergeRequests(org, project)) {
            names.add(NipaMergeRequestSCMHead.PREFIX + mr.number());
        }
        return names;
    }

    /** The project URL in the Nipa web UI as metadata and a sidebar link on the Multibranch job. */
    @NonNull
    @Override
    protected List<Action> retrieveActions(@CheckForNull SCMSourceEvent event, @NonNull TaskListener listener) {
        List<Action> actions = new ArrayList<>();
        String url = webUrl();
        if (url != null) {
            actions.add(new ObjectMetadataAction(null, null, url));
            actions.add(new NipaLinkAction("View project in Nipa", url));
        }
        return actions;
    }

    /**
     * MR title (display name) and the head's page in the Nipa web UI: the
     * branch tree, the merge request, or the tag list.
     */
    @NonNull
    @Override
    protected List<Action> retrieveActions(@NonNull SCMHead head, @CheckForNull SCMHeadEvent event,
            @NonNull TaskListener listener) {
        List<Action> actions = new ArrayList<>();
        String base = webUrl();
        String url = null;
        String label = null;
        if (base != null) {
            if (head instanceof NipaMergeRequestSCMHead mr) {
                url = NipaWebLinks.mergeRequest(base, mr.getNumber());
                label = "View merge request in Nipa";
            } else if (head instanceof NipaTagSCMHead) {
                url = NipaWebLinks.tags(base);
                label = "View tags in Nipa";
            } else {
                url = NipaWebLinks.branch(base, head.getName());
                label = "View branch in Nipa";
            }
        }
        String title = head instanceof NipaMergeRequestSCMHead mr && !blank(mr.getTitle()) ? mr.getTitle() : null;
        if (title != null || url != null) {
            actions.add(new ObjectMetadataAction(title, null, url));
        }
        if (url != null) {
            actions.add(new NipaLinkAction(label, url));
        }
        return actions;
    }

    @Override
    protected boolean isCategoryEnabled(@NonNull SCMHeadCategory category) {
        for (SCMSourceTrait trait : getTraits()) {
            if (trait.isCategoryEnabled(category)) {
                return true;
            }
        }
        return false;
    }

    @NonNull
    @Override
    protected SCMProbe createProbe(@NonNull SCMHead head, @CheckForNull SCMRevision revision) throws IOException {
        NipaSCMRevision rev;
        try {
            rev = revision instanceof NipaSCMRevision r ? r : (NipaSCMRevision) retrieve(head, TaskListener.NULL);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while resolving " + head.getName(), e);
        }
        NipaSCMFileSystem fs = rev == null ? null : new NipaSCMFileSystem(client(), org, project, rev);
        return new Probe(head.getName(), fs);
    }

    /** Stats files through {@link NipaSCMFileSystem}; a vanished head has no files. */
    static final class Probe extends SCMProbe {
        private static final long serialVersionUID = 1L;
        private final String name;
        @CheckForNull
        private final transient NipaSCMFileSystem fs;

        Probe(String name, @CheckForNull NipaSCMFileSystem fs) {
            this.name = name;
            this.fs = fs;
        }

        @NonNull
        @Override
        public SCMProbeStat stat(@NonNull String path) throws IOException {
            if (fs == null) {
                return SCMProbeStat.fromType(jenkins.scm.api.SCMFile.Type.NONEXISTENT);
            }
            try {
                return SCMProbeStat.fromType(fs.child(path).getType());
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                throw new IOException("interrupted while probing " + path, e);
            }
        }

        @Override
        public String name() {
            return name;
        }

        @Override
        public long lastModified() {
            return 0L;
        }

        @Override
        public void close() {
            // nothing held open
        }
    }

    @NonNull
    @Override
    public SCM build(@NonNull SCMHead head, @CheckForNull SCMRevision revision) {
        NipaSCM scm = new NipaSCM(org, project);
        scm.setServer(server);
        String commit = revision instanceof NipaSCMRevision r ? r.getCommitId() : null;
        if (head instanceof NipaMergeRequestSCMHead mr) {
            scm.setBranch(mr.getSourceBranch());
            scm.setMergeRequest(mr.getNumber());
            scm.setMergeRequestTarget(mr.getTarget().getName());
            scm.setCommit(commit);
        } else if (head instanceof NipaTagSCMHead) {
            scm.setTag(head.getName());
            scm.setCommit(commit);
        } else {
            scm.setBranch(head.getName());
            scm.setCommit(commit);
        }
        return scm;
    }

    interface ApiCall<T> {
        T call() throws IOException, InterruptedException;
    }

    @CheckForNull
    static <T> T notFoundAsNull(ApiCall<T> call) throws IOException, InterruptedException {
        try {
            return call.call();
        } catch (NipaApiException e) {
            if (e.isNotFound()) {
                return null;
            }
            throw e;
        }
    }

    private static boolean blank(String s) {
        return s == null || s.isBlank();
    }

    @Extension
    @Symbol("nipa")
    public static class DescriptorImpl extends SCMSourceDescriptor {
        @NonNull
        @Override
        public String getDisplayName() {
            return Messages.NipaSCMSource_DisplayName();
        }

        @POST
        public ListBoxModel doFillServerItems(@AncestorInPath Item context) {
            ListBoxModel m = new ListBoxModel();
            if (context == null || !context.hasPermission(Item.CONFIGURE)) {
                return m;
            }
            m.add("(the only server with this project)", "");
            for (NipaServer s : NipaGlobalConfiguration.get().getServers()) {
                m.add(s.getId() + " (" + s.getUrl() + ")", s.getId());
            }
            return m;
        }

        @POST
        public ListBoxModel doFillOrgItems(@AncestorInPath Item context, @QueryParameter String server) {
            if (context == null || !context.hasPermission(Item.CONFIGURE)) {
                return new ListBoxModel();
            }
            NipaSCMSource current = currentSource(context);
            return NipaTrigger.DescriptorImpl.orgItems(server, current == null ? null : current.getOrg());
        }

        @POST
        public ListBoxModel doFillProjectItems(
                @AncestorInPath Item context, @QueryParameter String server, @QueryParameter String org) {
            if (context == null || !context.hasPermission(Item.CONFIGURE)) {
                return new ListBoxModel();
            }
            NipaSCMSource current = currentSource(context);
            return NipaTrigger.DescriptorImpl.projectItems(server, org, current == null ? null : current.getOrg(),
                    current == null ? null : current.getProject());
        }

        @CheckForNull
        static NipaSCMSource currentSource(Item context) {
            if (context instanceof SCMSourceOwner owner) {
                for (SCMSource s : owner.getSCMSources()) {
                    if (s instanceof NipaSCMSource n) {
                        return n;
                    }
                }
            }
            return null;
        }

        @POST
        public FormValidation doCheckOrg(@AncestorInPath Item context, @QueryParameter String value) {
            if (context == null || !context.hasPermission(Item.CONFIGURE)) {
                return FormValidation.ok();
            }
            return Util.fixEmptyAndTrim(value) == null
                    ? FormValidation.error("The organization slug is required")
                    : FormValidation.ok();
        }

        /**
         * Indexing needs a configured project with a service token (read +
         * contents:read); events additionally need its webhook secret.
         */
        @POST
        public FormValidation doCheckProject(@AncestorInPath Item context, @QueryParameter String value,
                @QueryParameter String org, @QueryParameter String server) {
            if (context == null || !context.hasPermission(Item.CONFIGURE)) {
                return FormValidation.ok();
            }
            String p = Util.fixEmptyAndTrim(value);
            if (p == null) {
                return FormValidation.error("The project slug is required");
            }
            return checkSource(Util.fixEmptyAndTrim(server), Util.fixEmptyAndTrim(org), p);
        }

        static FormValidation checkSource(@CheckForNull String server, @CheckForNull String org, String project) {
            if (org == null) {
                return FormValidation.ok();
            }
            List<NipaBinding> bindings = NipaGlobalConfiguration.get().bindings(server, org, project);
            String where = server == null ? "" : " under server '" + server + "'";
            if (bindings.isEmpty()) {
                return FormValidation.error("No Nipa project " + org + "/" + project + " is configured" + where
                        + " in Manage Jenkins → System → Nipa; branch indexing will fail.");
            }
            if (bindings.size() > 1) {
                return FormValidation.error(org + "/" + project + " is configured on several Nipa servers; select one.");
            }
            NipaProject np = bindings.get(0).project();
            if (np.token() == null) {
                return FormValidation.error("Nipa project " + org + "/" + project + where
                        + " has no service token credential (missing or not selected); branch indexing will fail.");
            }
            if (np.webhookSecret() == null) {
                return FormValidation.warning("Nipa project " + org + "/" + project + where
                        + " has no webhook secret credential; webhooks are rejected, so only periodic indexing"
                        + " finds new branches, merge requests and commits.");
            }
            return FormValidation.ok();
        }

        /** Discovery traits first ("Within project"), anything else applicable after. */
        public List<NamedArrayList<? extends SCMSourceTraitDescriptor>> getTraitsDescriptorLists() {
            List<SCMSourceTraitDescriptor> all = new ArrayList<>(SCMSourceTrait._for(this, NipaSCMSourceContext.class, null));
            Set<SCMSourceTraitDescriptor> dedup = new HashSet<>();
            all.removeIf(d -> !dedup.add(d));
            List<NamedArrayList<? extends SCMSourceTraitDescriptor>> result = new ArrayList<>();
            NamedArrayList.select(all, "Within project", NamedArrayList.anyOf(
                    NamedArrayList.withAnnotation(Discovery.class), NamedArrayList.withAnnotation(Selection.class)),
                    true, result);
            NamedArrayList.select(all, "Additional", null, true, result);
            return result;
        }

        @NonNull
        @Override
        public List<SCMSourceTrait> getTraitsDefaults() {
            return defaultTraits();
        }

        @NonNull
        @Override
        protected SCMHeadCategory[] createCategories() {
            return new SCMHeadCategory[] {
                new UncategorizedSCMHeadCategory(Messages._NipaSCMSource_BranchCategory()),
                new ChangeRequestSCMHeadCategory(Messages._NipaSCMSource_MergeRequestCategory()),
                new TagSCMHeadCategory(Messages._NipaSCMSource_TagCategory())
            };
        }
    }
}
