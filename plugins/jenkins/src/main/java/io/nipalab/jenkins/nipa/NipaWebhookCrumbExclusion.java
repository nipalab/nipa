package io.nipalab.jenkins.nipa;

import hudson.Extension;
import hudson.security.csrf.CrumbExclusion;
import jakarta.servlet.FilterChain;
import jakarta.servlet.ServletException;
import jakarta.servlet.http.HttpServletRequest;
import jakarta.servlet.http.HttpServletResponse;
import java.io.IOException;

/** Webhooks carry no crumb; they are authenticated by the HMAC signature instead. */
@Extension
public class NipaWebhookCrumbExclusion extends CrumbExclusion {
    @Override
    public boolean process(HttpServletRequest req, HttpServletResponse resp, FilterChain chain)
            throws IOException, ServletException {
        String path = req.getPathInfo();
        if (path != null && (path.equals("/" + NipaWebhookAction.URL_NAME)
                || path.equals("/" + NipaWebhookAction.URL_NAME + "/"))) {
            chain.doFilter(req, resp);
            return true;
        }
        return false;
    }
}
