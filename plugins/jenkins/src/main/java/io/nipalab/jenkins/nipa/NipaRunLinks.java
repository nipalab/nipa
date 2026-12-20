package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.CheckForNull;
import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.Extension;
import hudson.Util;
import hudson.model.Action;
import hudson.model.Run;
import java.util.ArrayList;
import java.util.Collection;
import java.util.List;
import java.util.Map;
import jenkins.model.TransientActionFactory;
import jenkins.scm.api.SCMRevision;
import jenkins.scm.api.SCMRevisionAction;
import jenkins.scm.api.SCMSource;

/**
 * "View commit in Nipa" (and "View merge request in Nipa" for webhook-started
 * MR builds) on the build page. Computed on the fly, nothing is stored:
 * <ul>
 * <li>Multibranch builds on a {@link NipaSCMSource}: the built revision;</li>
 * <li>builds started by the {@code nipa} trigger ({@link NipaEnvironmentAction}):
 * {@code NIPA_HEAD_COMMIT} and {@code NIPA_MR_NUMBER};</li>
 * <li>otherwise the last {@code nipaCheckout} ({@link NipaCheckoutAction}):
 * its pinned commit, else its tag list or branch.</li>
 * </ul>
 * Links need the project to be configured (for its server URL) and make no
 * REST call.
 */
@Extension
@SuppressWarnings("rawtypes")
public class NipaRunLinks extends TransientActionFactory<Run> {
    static final String COMMIT = "View commit in Nipa";
    static final String MERGE_REQUEST = "View merge request in Nipa";

    @Override
    public Class<Run> type() {
        return Run.class;
    }

    @Override
    public Class<? extends Action> actionType() {
        return NipaLinkAction.class;
    }

    @NonNull
    @Override
    public Collection<? extends Action> createFor(@NonNull Run target) {
        List<Action> links = new ArrayList<>();
        Run<?, ?> run = target;
        if (multibranch(run, links) || webhook(run, links)) {
            return links;
        }
        checkout(run, links);
        return links;
    }

    private static boolean multibranch(Run<?, ?> run, List<Action> links) {
        SCMSource source = SCMSource.SourceByItem.findSource(run.getParent());
        if (!(source instanceof NipaSCMSource nipa)) {
            return false;
        }
        SCMRevision rev = SCMRevisionAction.getRevision(nipa, run);
        String base = rev instanceof NipaSCMRevision ? nipa.webUrl() : null;
        if (base != null) {
            links.add(new NipaLinkAction(COMMIT, NipaWebLinks.commit(base, ((NipaSCMRevision) rev).getCommitId())));
        }
        return true;
    }

    private static boolean webhook(Run<?, ?> run, List<Action> links) {
        NipaEnvironmentAction env = run.getAction(NipaEnvironmentAction.class);
        if (env == null) {
            return false;
        }
        Map<String, String> v = env.getValues();
        String org = Util.fixEmptyAndTrim(v.get("NIPA_ORG"));
        String project = Util.fixEmptyAndTrim(v.get("NIPA_PROJECT"));
        String base = org == null || project == null ? null
                : NipaWebLinks.configured(Util.fixEmptyAndTrim(v.get("NIPA_SERVER")), org, project);
        if (base == null) {
            return false;
        }
        long mr = number(v.get("NIPA_MR_NUMBER"));
        if (mr > 0) {
            links.add(new NipaLinkAction(MERGE_REQUEST, NipaWebLinks.mergeRequest(base, mr)));
        }
        String commit = Util.fixEmptyAndTrim(v.get("NIPA_HEAD_COMMIT"));
        if (commit != null) {
            links.add(new NipaLinkAction(COMMIT, NipaWebLinks.commit(base, commit)));
        }
        return !links.isEmpty();
    }

    private static void checkout(Run<?, ?> run, List<Action> links) {
        NipaCheckoutAction co = run.getAction(NipaCheckoutAction.class);
        String base = co == null ? null : co.getProjectUrl();
        if (base == null) {
            return;
        }
        Map<String, String> v = co.getValues();
        String commit = Util.fixEmptyAndTrim(v.get(NipaCheckout.ENV_COMMIT));
        String tag = Util.fixEmptyAndTrim(v.get(NipaCheckout.ENV_TAG));
        String branch = Util.fixEmptyAndTrim(v.get(NipaCheckout.ENV_BRANCH));
        if (commit != null) {
            links.add(new NipaLinkAction(COMMIT, NipaWebLinks.commit(base, commit)));
        } else if (tag != null) {
            links.add(new NipaLinkAction("View tags in Nipa", NipaWebLinks.tags(base)));
        } else if (branch != null) {
            links.add(new NipaLinkAction("View branch in Nipa", NipaWebLinks.branch(base, branch)));
        }
    }

    private static long number(@CheckForNull String s) {
        try {
            return Long.parseLong(Util.fixNull(s).strip());
        } catch (NumberFormatException e) {
            return 0;
        }
    }
}
