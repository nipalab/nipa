package io.nipalab.jenkins.nipa;

import hudson.Extension;
import hudson.ExtensionList;
import hudson.init.Terminator;
import hudson.Util;
import hudson.model.Job;
import hudson.model.UnprotectedRootAction;
import hudson.util.Secret;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintWriter;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.HexFormat;
import java.util.List;
import java.util.concurrent.Future;
import java.util.logging.Level;
import java.util.logging.Logger;
import jenkins.model.Jenkins;
import jenkins.scm.api.SCMEvent;
import jenkins.util.Timer;
import org.kohsuke.accmod.Restricted;
import org.kohsuke.accmod.restrictions.NoExternalUse;
import org.kohsuke.stapler.StaplerRequest2;
import org.kohsuke.stapler.StaplerResponse2;

/**
 * {@code POST <jenkins>/nipa-webhook/}: receives Nipa webhooks. Every Nipa
 * project webhook has its own signing secret, so the endpoint first reads only
 * the org/project slugs to pick which configured {@link NipaProject}s' secrets to
 * try, then verifies the signature over the raw body; the payload is trusted and
 * used only after a secret matched. Matching jobs are resolved and scheduled
 * asynchronously so the sender gets a fast 2xx.
 */
@Extension
public class NipaWebhookAction implements UnprotectedRootAction {
    public static final String URL_NAME = "nipa-webhook";
    static final int MAX_BODY_BYTES = 10 * 1024 * 1024;
    private static final Logger LOGGER = Logger.getLogger(NipaWebhookAction.class.getName());

    private static final String UNKNOWN_SECRET = "nipa-webhook-unknown-project";

    /** Entries of the dedupe cache (two per delivery: body digest and delivery id). */
    static final int DELIVERY_CACHE_SIZE = 2048;
    /** {@code $JENKINS_HOME/nipa-webhook-deliveries.txt}: the dedupe cache across restarts. */
    static final String DELIVERY_CACHE_FILE = "nipa-webhook-deliveries.txt";
    /** Write-behind delay of the dedupe cache file. */
    static final long DELIVERY_CACHE_SAVE_DELAY_MS = 1000;

    private final DeliveryCache deliveries = new DeliveryCache(DELIVERY_CACHE_SIZE,
            new File(Jenkins.get().getRootDir(), DELIVERY_CACHE_FILE).toPath(), Timer.get(), DELIVERY_CACHE_SAVE_DELAY_MS);

    /** The last asynchronous dispatch, for tests. */
    @Restricted(NoExternalUse.class)
    volatile Future<Integer> lastDispatch;

    @Override
    public String getIconFileName() {
        return null;
    }

    @Override
    public String getDisplayName() {
        return null;
    }

    @Override
    public String getUrlName() {
        return URL_NAME;
    }

    public void doIndex(StaplerRequest2 req, StaplerResponse2 rsp) throws IOException {
        if (!"POST".equals(req.getMethod())) {
            rsp.setHeader("Allow", "POST");
            reply(rsp, 405, "Nipa webhooks must be POSTed");
            return;
        }
        if (req.getContentLengthLong() > MAX_BODY_BYTES) {
            reply(rsp, 413, "payload too large");
            return;
        }
        byte[] body;
        try (InputStream in = req.getInputStream()) {
            body = in.readNBytes(MAX_BODY_BYTES + 1);
        }
        if (body.length > MAX_BODY_BYTES) {
            reply(rsp, 413, "payload too large");
            return;
        }
        String signature = req.getHeader("X-Nipa-Signature");
        if (Util.fixEmptyAndTrim(signature) == null) {
            reply(rsp, 401, "missing X-Nipa-Signature");
            return;
        }
        NipaBinding binding = verify(body, signature, Util.fixEmptyAndTrim(req.getParameter("server")));
        if (binding == null) {
            // Same answer whether the project is unknown, has no secret or the
            // signature is wrong: no oracle about which projects are configured.
            reply(rsp, 401, "invalid signature");
            return;
        }
        handle(binding, Util.fixEmptyAndTrim(req.getHeader("X-Nipa-Delivery")), body, SCMEvent.originOf(req), rsp);
    }

    private void handle(NipaBinding binding, String delivery, byte[] body, String origin, StaplerResponse2 rsp)
            throws IOException {
        WebhookPayload payload;
        try {
            payload = WebhookPayload.parse(body);
        } catch (IOException e) {
            reply(rsp, 400, "invalid payload");
            return;
        }
        // The full parse must agree with the slugs the secret was chosen by (it
        // could only differ for a body with duplicate keys, which Nipa never signs).
        if (!binding.project().is(payload.org(), payload.project())) {
            reply(rsp, 400, "invalid payload");
            return;
        }
        // X-Nipa-Delivery is not signed, so a captured body could be replayed
        // with a fresh id. Dedupe on the signed body too: Nipa redelivers the
        // stored payload verbatim, and distinct events always differ in it
        // (timestamp, ids, webhook_id). The keys are recorded all-or-nothing:
        // a rejected duplicate leaves the cache untouched.
        List<String> keys = new ArrayList<>(2);
        keys.add(binding.id() + "#" + bodyDigest(body));
        if (delivery != null) {
            keys.add(binding.id() + "@" + delivery);
        }
        if (!deliveries.addAll(keys)) {
            reply(rsp, 200, "duplicate");
            return;
        }
        if (payload.event().equals("ping")) {
            reply(rsp, 200, "pong");
            return;
        }
        // Multibranch sources of this project get a Branch API event (they re-read heads over REST).
        boolean multibranch = NipaSCMHeadEvent.fireIfWanted(binding.serverId(), payload, origin);
        List<Job<?, ?>> jobs = NipaWebhookDispatcher.matchingJobs(binding.serverId(), payload);
        if (jobs.isEmpty()) {
            if (multibranch) {
                reply(rsp, 202, "accepted for multibranch sources");
            } else {
                reply(rsp, 200, "no matching jobs");
            }
            return;
        }
        lastDispatch = Timer.get().submit(() -> dispatch(binding, delivery, keys, payload, jobs));
        reply(rsp, 202, "accepted for " + jobs.size() + " job(s)" + (multibranch ? " and multibranch sources" : ""));
    }

    private Integer dispatch(NipaBinding binding, String delivery, List<String> keys, WebhookPayload p,
            List<Job<?, ?>> jobs) {
        try {
            return NipaWebhookDispatcher.resolveAndSchedule(binding, delivery, p, jobs);
        } catch (IOException e) {
            forget(keys);
            LOGGER.log(Level.WARNING, "Nipa webhook {0} ({1} {2}/{3}): could not resolve the ref on {4}: {5}",
                    new Object[] {delivery, p.event(), p.org(), p.project(), binding.serverId(), e.getMessage()});
        } catch (InterruptedException e) {
            forget(keys);
            Thread.currentThread().interrupt();
        }
        return 0;
    }

    /** Lets Nipa's redelivery of a delivery that failed transiently be processed again. */
    private void forget(List<String> keys) {
        for (String k : keys) {
            deliveries.remove(k);
        }
    }

    /** The dedupe cache, for tests. */
    @Restricted(NoExternalUse.class)
    DeliveryCache deliveries() {
        return deliveries;
    }

    /** Writes pending dedupe entries before Jenkins stops, so an orderly restart loses none. */
    @Terminator
    public static void flushDeliveries() {
        for (NipaWebhookAction action : ExtensionList.lookup(NipaWebhookAction.class)) {
            action.deliveries.flush();
        }
    }

    static String bodyDigest(byte[] body) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(body));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is unavailable", e);
        }
    }

    /**
     * The project binding whose webhook secret produced this signature, or null.
     *
     * <p>Candidates are the configured projects named by the body's
     * {@code organization.slug}/{@code project.slug} (on every server, or only the
     * {@code ?server=} one). Reading those two fields before the signature is
     * checked is safe: they only choose which secrets to try, and a forged value
     * just selects a secret the attacker does not have, so verification fails.
     * Nothing else in the body is read until a secret matched.
     */
    static NipaBinding verify(byte[] body, String signature, String serverId) {
        WebhookPayload.Target target = WebhookPayload.peekTarget(body);
        List<NipaBinding> candidates = target == null
                ? List.of()
                : NipaGlobalConfiguration.get().bindings(serverId, target.org(), target.project());
        boolean tried = false;
        for (NipaBinding b : candidates) {
            Secret secret = b.project().webhookSecret();
            if (secret == null) {
                continue;
            }
            tried = true;
            if (WebhookSignature.verify(body, secret.getPlainText(), signature)) {
                return b;
            }
        }
        if (!tried) {
            // Spend one HMAC anyway so an unknown project is not cheaper to probe
            // than a known one with a wrong signature.
            WebhookSignature.verify(body, UNKNOWN_SECRET, signature);
        }
        return null;
    }

    private static void reply(StaplerResponse2 rsp, int status, String message) throws IOException {
        rsp.setStatus(status);
        rsp.setContentType("text/plain;charset=UTF-8");
        PrintWriter w = rsp.getWriter();
        w.println(message);
        w.flush();
    }
}
