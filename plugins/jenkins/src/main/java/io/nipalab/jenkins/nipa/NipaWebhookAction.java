package io.nipalab.jenkins.nipa;

import hudson.Extension;
import hudson.Util;
import hudson.model.Job;
import hudson.model.UnprotectedRootAction;
import hudson.util.Secret;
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
import jenkins.util.Timer;
import org.kohsuke.accmod.Restricted;
import org.kohsuke.accmod.restrictions.NoExternalUse;
import org.kohsuke.stapler.StaplerRequest2;
import org.kohsuke.stapler.StaplerResponse2;

/**
 * {@code POST <jenkins>/nipa-webhook/}: receives Nipa webhooks. The signature is
 * checked over the raw body before anything is parsed; matching jobs are
 * resolved and scheduled asynchronously so the sender gets a fast 2xx.
 */
@Extension
public class NipaWebhookAction implements UnprotectedRootAction {
    public static final String URL_NAME = "nipa-webhook";
    static final int MAX_BODY_BYTES = 10 * 1024 * 1024;
    private static final Logger LOGGER = Logger.getLogger(NipaWebhookAction.class.getName());

    private final DeliveryCache deliveries = new DeliveryCache(2048);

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
        NipaServer server = verify(body, signature, Util.fixEmptyAndTrim(req.getParameter("server")));
        if (server == null) {
            reply(rsp, 401, "invalid signature");
            return;
        }
        handle(server, Util.fixEmptyAndTrim(req.getHeader("X-Nipa-Delivery")), body, rsp);
    }

    private void handle(NipaServer server, String delivery, byte[] body, StaplerResponse2 rsp) throws IOException {
        WebhookPayload payload;
        try {
            payload = WebhookPayload.parse(body);
        } catch (IOException e) {
            reply(rsp, 400, "invalid payload");
            return;
        }
        // X-Nipa-Delivery is not signed, so a captured body could be replayed
        // with a fresh id. Dedupe on the signed body too: Nipa redelivers the
        // stored payload verbatim, and distinct events always differ in it
        // (timestamp, ids, webhook_id). Both keys are recorded on every call.
        List<String> keys = new ArrayList<>(2);
        keys.add(server.getId() + "#" + bodyDigest(body));
        if (delivery != null) {
            keys.add(server.getId() + "/" + delivery);
        }
        boolean fresh = true;
        for (String k : keys) {
            fresh &= deliveries.add(k);
        }
        if (!fresh) {
            reply(rsp, 200, "duplicate");
            return;
        }
        if (payload.event().equals("ping")) {
            reply(rsp, 200, "pong");
            return;
        }
        List<Job<?, ?>> jobs = NipaWebhookDispatcher.matchingJobs(server.getId(), payload);
        if (jobs.isEmpty()) {
            reply(rsp, 200, "no matching jobs");
            return;
        }
        lastDispatch = Timer.get().submit(() -> dispatch(server, delivery, keys, payload, jobs));
        reply(rsp, 202, "accepted for " + jobs.size() + " job(s)");
    }

    private Integer dispatch(NipaServer server, String delivery, List<String> keys, WebhookPayload p,
            List<Job<?, ?>> jobs) {
        try {
            return NipaWebhookDispatcher.resolveAndSchedule(server, delivery, p, jobs);
        } catch (IOException e) {
            forget(keys);
            LOGGER.log(Level.WARNING, "Nipa webhook {0} ({1} {2}/{3}): could not resolve the ref on {4}: {5}",
                    new Object[] {delivery, p.event(), p.org(), p.project(), server.getId(), e.getMessage()});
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

    static String bodyDigest(byte[] body) {
        try {
            return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(body));
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is unavailable", e);
        }
    }

    /**
     * The server whose webhook secret produced this signature: only the named
     * one with {@code ?server=}, otherwise every server with a secret is tried.
     */
    static NipaServer verify(byte[] body, String signature, String serverId) {
        List<NipaServer> candidates = new ArrayList<>();
        NipaGlobalConfiguration config = NipaGlobalConfiguration.get();
        if (serverId != null) {
            for (NipaServer s : config.getServers()) {
                if (serverId.equals(s.getId())) {
                    candidates.add(s);
                }
            }
        } else {
            candidates.addAll(config.getServers());
        }
        for (NipaServer s : candidates) {
            Secret secret = s.webhookSecret();
            if (secret != null && WebhookSignature.verify(body, secret.getPlainText(), signature)) {
                return s;
            }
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
