package io.nipalab.jenkins.nipa;

import java.net.Socket;
import java.security.cert.X509Certificate;
import javax.net.ssl.SSLEngine;
import javax.net.ssl.X509ExtendedTrustManager;

/**
 * Accepts any server certificate and host name. Used only when a server is
 * configured with "skip TLS verification" (off by default). Being an
 * {@link X509ExtendedTrustManager} it also bypasses the endpoint (host name)
 * check that JSSE would otherwise run.
 */
@SuppressWarnings("java:S4830") // explicit opt-in for self-signed test servers
final class TrustAllManager extends X509ExtendedTrustManager {
    @Override
    public void checkClientTrusted(X509Certificate[] chain, String authType) {
        // trust all
    }

    @Override
    public void checkServerTrusted(X509Certificate[] chain, String authType) {
        // trust all
    }

    @Override
    public void checkClientTrusted(X509Certificate[] chain, String authType, Socket socket) {
        // trust all
    }

    @Override
    public void checkServerTrusted(X509Certificate[] chain, String authType, Socket socket) {
        // trust all
    }

    @Override
    public void checkClientTrusted(X509Certificate[] chain, String authType, SSLEngine engine) {
        // trust all
    }

    @Override
    public void checkServerTrusted(X509Certificate[] chain, String authType, SSLEngine engine) {
        // trust all
    }

    @Override
    public X509Certificate[] getAcceptedIssuers() {
        return new X509Certificate[0];
    }
}
