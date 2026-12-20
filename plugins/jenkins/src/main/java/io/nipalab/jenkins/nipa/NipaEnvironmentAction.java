package io.nipalab.jenkins.nipa;

import edu.umd.cs.findbugs.annotations.NonNull;
import hudson.EnvVars;
import hudson.model.Action;
import hudson.model.EnvironmentContributingAction;
import hudson.model.InvisibleAction;
import hudson.model.Queue;
import hudson.model.Run;
import java.util.Collections;
import java.util.List;
import java.util.Map;
import java.util.TreeMap;

/** Exposes the {@code NIPA_*} variables of the webhook that started a build. */
public class NipaEnvironmentAction extends InvisibleAction
        implements EnvironmentContributingAction, Queue.QueueAction {
    public static final String DELIVERY = "NIPA_DELIVERY";

    private final TreeMap<String, String> values;

    public NipaEnvironmentAction(Map<String, String> values) {
        this.values = new TreeMap<>(values);
    }

    public Map<String, String> getValues() {
        return Collections.unmodifiableMap(values);
    }

    @Override
    public void buildEnvironment(@NonNull Run<?, ?> run, @NonNull EnvVars env) {
        env.putAll(values);
    }

    /**
     * Two webhooks for the same job and the same event/ref/head fold into one
     * queue item; anything else (a new head, another MR) is scheduled separately.
     */
    @Override
    public boolean shouldSchedule(List<Action> actions) {
        for (NipaEnvironmentAction other : hudson.Util.filter(actions, NipaEnvironmentAction.class)) {
            if (withoutDelivery().equals(other.withoutDelivery())) {
                return false;
            }
        }
        return true;
    }

    private Map<String, String> withoutDelivery() {
        Map<String, String> m = new TreeMap<>(values);
        m.remove(DELIVERY);
        return m;
    }
}
