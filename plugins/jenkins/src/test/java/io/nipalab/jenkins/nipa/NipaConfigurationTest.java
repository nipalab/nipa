package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.AbortException;
import hudson.model.FreeStyleProject;
import hudson.model.Item;
import hudson.model.User;
import hudson.security.ACL;
import hudson.security.ACLContext;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import java.util.List;
import jenkins.model.Jenkins;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.MockAuthorizationStrategy;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

@WithJenkins
class NipaConfigurationTest {

    private static NipaServer.DescriptorImpl descriptor(JenkinsRule j) {
        return j.jenkins.getDescriptorByType(NipaServer.DescriptorImpl.class);
    }

    @Test
    void globalConfigRoundtripAndReload(JenkinsRule j) throws Exception {
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        TestSupport.addSecret("hook", TestSupport.SECRET);
        NipaServer a = new NipaServer("nipa", "https://nipa.example.com/");
        a.setCredentialsId("tok");
        a.setWebhookSecretCredentialsId("hook");
        a.setSkipTlsVerify(true);
        a.setCliDownloadUrl("https://dl.example.com/nipa/{version}/nipa-{os}-{arch}");
        NipaServer b = new NipaServer("staging", "https://staging.example.com");
        NipaGlobalConfiguration.get().setServers(List.of(a, b));

        j.configRoundtrip();

        List<NipaServer> after = NipaGlobalConfiguration.get().getServers();
        assertEquals(2, after.size());
        j.assertEqualDataBoundBeans(a, after.get(0));
        j.assertEqualDataBoundBeans(b, after.get(1));
        assertEquals("https://nipa.example.com", after.get(0).getUrl());
        assertTrue(after.get(0).isSkipTlsVerify());

        NipaGlobalConfiguration reloaded = new NipaGlobalConfiguration();
        assertEquals(2, reloaded.getServers().size());
        assertEquals("https://dl.example.com/nipa/{version}/nipa-{os}-{arch}", reloaded.getServers().get(0).getCliDownloadUrl());

        assertSame(after.get(1), NipaGlobalConfiguration.get().findServer("staging"));
        assertNull(NipaGlobalConfiguration.get().findServer("missing"));
        assertNull(NipaGlobalConfiguration.get().findServer(""), "blank is ambiguous with two servers");
        NipaGlobalConfiguration.get().setServers(List.of(a));
        assertEquals("nipa", NipaGlobalConfiguration.get().findServer(null).getId());
        NipaGlobalConfiguration.get().setServers(null);
        assertTrue(NipaGlobalConfiguration.get().getServers().isEmpty());
    }

    @Test
    void emptyGlobalConfigRoundtrip(JenkinsRule j) throws Exception {
        j.configRoundtrip();
        assertTrue(NipaGlobalConfiguration.get().getServers().isEmpty());
    }

    @Test
    void serverClientNeedsToken(JenkinsRule j) throws Exception {
        NipaServer s = new NipaServer("nipa", "https://nipa.example.com");
        assertThrows(AbortException.class, s::client);
        s.setCredentialsId("nope");
        assertThrows(AbortException.class, s::client);
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        s.setCredentialsId("tok");
        assertEquals("https://nipa.example.com", s.client().getBaseUrl());
        assertNull(s.webhookSecret());
    }

    @Test
    void fieldValidation(JenkinsRule j) {
        NipaServer.DescriptorImpl d = descriptor(j);
        assertEquals("Nipa server", d.getDisplayName());
        assertEquals(FormValidation.Kind.ERROR, d.doCheckId("").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckId("bad id").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckId("nipa-prod").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("ftp://x").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("nipa.example.com").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("https://x/?a=b").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckUrl("https://x y").kind);
        assertEquals(FormValidation.Kind.WARNING, d.doCheckUrl("http://nipa.local").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckUrl("https://nipa.example.com").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckCliDownloadUrl("").kind);
        assertEquals(FormValidation.Kind.OK,
                d.doCheckCliDownloadUrl("https://dl.example.com/{version}/nipa_{os}_{arch}.tar.gz").kind);
        assertEquals(FormValidation.Kind.WARNING, d.doCheckCliDownloadUrl("http://dl/{version}").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckCliDownloadUrl("https://dl/{platform}").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckCliDownloadUrl("dl/{version}").kind);
    }

    @Test
    void testConnection(JenkinsRule j) throws Exception {
        NipaServer.DescriptorImpl d = descriptor(j);
        try (FakeNipa nipa = new FakeNipa()) {
            nipa.on("GET /version", 200, "{\"version\":\"v1.4.0\"}");
            TestSupport.addSecret("tok", TestSupport.TOKEN);
            TestSupport.addSecret("plain", "not-a-service-token");
            FormValidation ok = d.doTestConnection(nipa.url(), "tok", false);
            assertEquals(FormValidation.Kind.OK, ok.kind, ok.getMessage());
            assertTrue(ok.getMessage().contains("v1.4.0"));
            assertEquals(FormValidation.Kind.WARNING, d.doTestConnection(nipa.url(), "", false).kind);
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), "missing", false).kind);
            assertEquals(FormValidation.Kind.WARNING, d.doTestConnection(nipa.url(), "plain", false).kind);
            nipa.on("GET /version", 200, "{}");
            assertTrue(d.doTestConnection(nipa.url(), "tok", false).getMessage().contains("unknown version"));
            nipa.on("GET /version", 503, "down");
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), "tok", false).kind);
        }
        assertEquals(FormValidation.Kind.ERROR, d.doTestConnection("not a url", "tok", false).kind);
    }

    @Test
    void credentialListsNeedAdminister(JenkinsRule j) throws Exception {
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        NipaServer.DescriptorImpl d = descriptor(j);
        ListBoxModel admin = d.doFillCredentialsIdItems("");
        assertTrue(admin.stream().anyMatch(o -> o.value.equals("tok")));
        assertTrue(d.doFillWebhookSecretCredentialsIdItems("").stream().anyMatch(o -> o.value.equals("tok")));

        j.jenkins.setSecurityRealm(j.createDummySecurityRealm());
        j.jenkins.setAuthorizationStrategy(new MockAuthorizationStrategy()
                .grant(Jenkins.READ, Item.READ).everywhere().to("bob"));
        try (ACLContext ignored = ACL.as2(User.getById("bob", true).impersonate2())) {
            assertFalse(d.doFillCredentialsIdItems("").stream().anyMatch(o -> o.value.equals("tok")));
            assertThrows(org.springframework.security.access.AccessDeniedException.class, () -> d.doCheckUrl("https://x"));
        }
    }

    @Test
    void triggerConfigRoundtrip(JenkinsRule j) throws Exception {
        NipaGlobalConfiguration.get().setServers(List.of(new NipaServer("nipa", "https://nipa.example.com")));
        FreeStyleProject p = j.createFreeStyleProject();
        NipaTrigger t = new NipaTrigger("acme", "game");
        t.setServer("nipa");
        t.setEvents("push, tag.created");
        t.setBranchRegex("main|release/.*");
        p.addTrigger(t);
        j.configRoundtrip(p);
        NipaTrigger after = p.getTrigger(NipaTrigger.class);
        j.assertEqualDataBoundBeans(t, after);

        NipaTrigger.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaTrigger.DescriptorImpl.class);
        assertTrue(d.isApplicable(p));
        assertEquals(NipaTrigger.DEFAULT_EVENTS, d.getDefaultEvents());
        assertEquals(2, d.doFillServerItems(p).size());
        assertEquals(0, d.doFillServerItems(null).size());
        assertEquals(FormValidation.Kind.ERROR, d.doCheckBranchRegex(p, "([").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckBranchRegex(null, "([").kind);
    }
}
