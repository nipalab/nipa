package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.AbortException;
import hudson.model.Descriptor;
import hudson.model.FreeStyleProject;
import hudson.model.Item;
import hudson.model.User;
import hudson.security.ACL;
import hudson.security.ACLContext;
import hudson.util.FormValidation;
import hudson.util.ListBoxModel;
import java.io.File;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.util.List;
import jenkins.model.Jenkins;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.MockAuthorizationStrategy;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;
import org.springframework.security.access.AccessDeniedException;

@WithJenkins
class NipaConfigurationTest {

    private static NipaServer.DescriptorImpl descriptor(JenkinsRule j) {
        return j.jenkins.getDescriptorByType(NipaServer.DescriptorImpl.class);
    }

    private static NipaProject.DescriptorImpl projectDescriptor(JenkinsRule j) {
        return j.jenkins.getDescriptorByType(NipaProject.DescriptorImpl.class);
    }

    @Test
    void globalConfigRoundtripAndReload(JenkinsRule j) throws Exception {
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        TestSupport.addSecret("hook", TestSupport.SECRET);
        TestSupport.addSecret("tok2", "nipa_st_tools");
        TestSupport.addSecret("hook2", "tools-secret");
        NipaServer a = new NipaServer("nipa", "https://nipa.example.com/");
        a.setSkipTlsVerify(true);
        a.setProjects(List.of(
                TestSupport.project("acme", "game", "tok", "hook"),
                TestSupport.project("acme", "tools", "tok2", "hook2")));
        NipaServer b = new NipaServer("staging", "https://staging.example.com");
        b.setProjects(List.of(TestSupport.project("acme", "game", "tok2", null)));
        NipaServer c = new NipaServer("empty", "https://empty.example.com");
        NipaGlobalConfiguration.get().setServers(List.of(a, b, c));

        j.configRoundtrip();

        List<NipaServer> after = NipaGlobalConfiguration.get().getServers();
        assertEquals(3, after.size());
        j.assertEqualDataBoundBeans(a, after.get(0));
        j.assertEqualDataBoundBeans(b, after.get(1));
        j.assertEqualDataBoundBeans(c, after.get(2));
        assertEquals("https://nipa.example.com", after.get(0).getUrl());
        assertTrue(after.get(0).isSkipTlsVerify());
        assertEquals(2, after.get(0).getProjects().size());
        NipaProject tools = after.get(0).getProjects().get(1);
        assertEquals("acme/tools", tools.getSlug());
        assertEquals("tok2", tools.getCredentialsId());
        assertEquals("hook2", tools.getWebhookSecretCredentialsId());
        assertEquals(1, after.get(1).getProjects().size(), "a single nested project binds as a list too");
        assertNull(after.get(1).getProjects().get(0).getWebhookSecretCredentialsId());
        assertTrue(after.get(2).getProjects().isEmpty());

        NipaGlobalConfiguration reloaded = new NipaGlobalConfiguration();
        assertEquals(3, reloaded.getServers().size());
        assertEquals("hook2", reloaded.getServers().get(0).findProject("acme", "tools").getWebhookSecretCredentialsId());

        NipaGlobalConfiguration config = NipaGlobalConfiguration.get();
        assertSame(after.get(1), config.findServer("staging"));
        assertNull(config.findServer("missing"));
        assertNull(config.findServer(""), "blank is ambiguous with several servers");
        assertNull(after.get(0).findProject("acme", "nope"));
        assertEquals(2, config.bindings(null, "acme", "game").size());
        assertEquals(2, config.bindings(" ", "acme", "game").size());
        assertEquals("staging/acme/game", config.bindings("staging", "acme", "game").get(0).id());
        assertTrue(config.bindings("empty", "acme", "game").isEmpty());
        assertTrue(config.bindings(null, "acme", "missing").isEmpty());
        config.setServers(List.of(a));
        assertEquals("nipa", config.findServer(null).getId());
        config.setServers(null);
        assertTrue(config.getServers().isEmpty());
    }

    @Test
    void emptyGlobalConfigRoundtrip(JenkinsRule j) throws Exception {
        j.configRoundtrip();
        assertTrue(NipaGlobalConfiguration.get().getServers().isEmpty());
    }

    @Test
    void duplicateProjectOnAServerIsRejected(JenkinsRule j) throws Exception {
        NipaServer s = new NipaServer("nipa", "https://nipa.example.com");
        s.setProjects(List.of(new NipaProject("acme", "game"), new NipaProject("acme", "game")));
        // the setter (also used by Configuration as Code) refuses it and keeps the old list
        IllegalArgumentException set = assertThrows(IllegalArgumentException.class,
                () -> NipaGlobalConfiguration.get().setServers(List.of(s)));
        assertTrue(set.getMessage().contains("Duplicate Nipa project acme/game on server nipa"), set.getMessage());
        assertTrue(NipaGlobalConfiguration.get().getServers().isEmpty());
        // a hand-edited config.xml with the duplicate still loads (XStream, no setter) ...
        Files.writeString(new File(j.jenkins.getRootDir(), NipaGlobalConfiguration.class.getName() + ".xml").toPath(),
                """
                <?xml version='1.1' encoding='UTF-8'?>
                <io.nipalab.jenkins.nipa.NipaGlobalConfiguration>
                  <servers>
                    <io.nipalab.jenkins.nipa.NipaServer>
                      <id>nipa</id>
                      <url>https://nipa.example.com</url>
                      <projects>
                        <io.nipalab.jenkins.nipa.NipaProject><org>acme</org><project>game</project></io.nipalab.jenkins.nipa.NipaProject>
                        <io.nipalab.jenkins.nipa.NipaProject><org>acme</org><project>game</project></io.nipalab.jenkins.nipa.NipaProject>
                      </projects>
                    </io.nipalab.jenkins.nipa.NipaServer>
                  </servers>
                </io.nipalab.jenkins.nipa.NipaGlobalConfiguration>
                """, StandardCharsets.UTF_8);
        NipaGlobalConfiguration.get().load();
        assertEquals(2, NipaGlobalConfiguration.get().getServers().get(0).getProjects().size());
        // ... but the form submission goes through configure(), which refuses the duplicate
        assertThrows(org.htmlunit.FailingHttpStatusCodeException.class, j::configRoundtrip);

        Descriptor.FormException dup = assertThrows(Descriptor.FormException.class,
                () -> NipaGlobalConfiguration.validate(List.of(s)));
        assertTrue(dup.getMessage().contains("Duplicate Nipa project acme/game on server nipa"), dup.getMessage());

        NipaServer blank = new NipaServer("nipa", "https://nipa.example.com");
        blank.setProjects(List.of(new NipaProject("acme", " ")));
        assertThrows(Descriptor.FormException.class, () -> NipaGlobalConfiguration.validate(List.of(blank)));
        blank.setProjects(List.of(new NipaProject("", "game")));
        assertThrows(Descriptor.FormException.class, () -> NipaGlobalConfiguration.validate(List.of(blank)));

        // the same org/project on two servers (two Nipa instances) is fine
        NipaServer other = new NipaServer("other", "https://other.example.com");
        other.setProjects(List.of(new NipaProject("acme", "game")));
        NipaServer single = new NipaServer("nipa", "https://nipa.example.com");
        single.setProjects(List.of(new NipaProject("acme", "game"), new NipaProject("acme", "tools")));
        NipaGlobalConfiguration.validate(List.of(single, other));

        assertThrows(Descriptor.FormException.class, () -> NipaGlobalConfiguration.validate(
                List.of(new NipaServer("x", "u"), new NipaServer("x", "v"))));
        assertThrows(Descriptor.FormException.class, () -> NipaGlobalConfiguration.validate(
                List.of(new NipaServer("bad id", "u"))));
        assertThrows(Descriptor.FormException.class, () -> NipaGlobalConfiguration.validate(
                List.of(new NipaServer(null, "u"))));
    }

    @Test
    void legacyServerLevelCredentialsStillLoad(JenkinsRule j) throws Exception {
        // config.xml written before tokens/secrets moved to projects and before the
        // CLI download moved to the Nipa CLI tool installer: the removed fields are
        // dropped (XStream keeps them as "old data"), nothing fails
        String xml = """
                <?xml version='1.1' encoding='UTF-8'?>
                <io.nipalab.jenkins.nipa.NipaGlobalConfiguration plugin="nipa@1.0">
                  <servers>
                    <io.nipalab.jenkins.nipa.NipaServer>
                      <id>nipa</id>
                      <url>https://nipa.example.com</url>
                      <credentialsId>tok</credentialsId>
                      <webhookSecretCredentialsId>hook</webhookSecretCredentialsId>
                      <skipTlsVerify>true</skipTlsVerify>
                      <cliDownloadUrl>https://dl.example.com/{version}</cliDownloadUrl>
                    </io.nipalab.jenkins.nipa.NipaServer>
                  </servers>
                </io.nipalab.jenkins.nipa.NipaGlobalConfiguration>
                """;
        Files.writeString(new File(j.jenkins.getRootDir(), NipaGlobalConfiguration.class.getName() + ".xml").toPath(),
                xml, StandardCharsets.UTF_8);
        NipaGlobalConfiguration loaded = new NipaGlobalConfiguration();
        assertEquals(1, loaded.getServers().size());
        NipaServer s = loaded.getServers().get(0);
        assertEquals("nipa", s.getId());
        assertEquals("https://nipa.example.com", s.getUrl());
        assertTrue(s.isSkipTlsVerify());
        assertTrue(s.getProjects().isEmpty(), "no projects: the old single token/secret are not carried over");
        assertTrue(loaded.bindings(null, "acme", "game").isEmpty());
        // saving again writes none of the removed fields
        loaded.setServers(loaded.getServers());
        String saved = Files.readString(
                new File(j.jenkins.getRootDir(), NipaGlobalConfiguration.class.getName() + ".xml").toPath());
        assertFalse(saved.contains("cliDownloadUrl"), saved);
        assertFalse(saved.contains("webhookSecretCredentialsId"), saved);
    }

    @Test
    void bindingClientNeedsToken(JenkinsRule j) throws Exception {
        NipaServer s = new NipaServer("nipa", "https://nipa.example.com");
        NipaProject p = new NipaProject(" acme ", " game ");
        assertEquals("acme/game", p.getSlug());
        NipaBinding b = new NipaBinding(s, p);
        assertSame(s, b.server());
        assertEquals("nipa/acme/game", b.id());
        AbortException none = assertThrows(AbortException.class, b::client);
        assertTrue(none.getMessage().contains("acme/game"), none.getMessage());
        p.setCredentialsId("nope");
        assertThrows(AbortException.class, b::client);
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        p.setCredentialsId("tok");
        assertEquals("https://nipa.example.com", b.client().getBaseUrl());
        assertNull(p.webhookSecret());
        assertNull(NipaProject.lookupSecret(null));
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

        NipaProject.DescriptorImpl pd = projectDescriptor(j);
        assertEquals("Nipa project", pd.getDisplayName());
        assertEquals(FormValidation.Kind.ERROR, pd.doCheckOrg(" ").kind);
        assertEquals(FormValidation.Kind.OK, pd.doCheckOrg("acme").kind);
        assertEquals(FormValidation.Kind.ERROR, pd.doCheckProject("").kind);
        assertEquals(FormValidation.Kind.OK, pd.doCheckProject("game").kind);
    }

    @Test
    void serverTestConnection(JenkinsRule j) throws Exception {
        NipaServer.DescriptorImpl d = descriptor(j);
        try (FakeNipa nipa = new FakeNipa()) {
            nipa.on("GET /version", 200, "{\"version\":\"v1.4.0\"}");
            FormValidation ok = d.doTestConnection(nipa.url(), false);
            assertEquals(FormValidation.Kind.OK, ok.kind, ok.getMessage());
            assertTrue(ok.getMessage().contains("v1.4.0"));
            nipa.on("GET /version", 200, "{}");
            assertTrue(d.doTestConnection(nipa.url(), false).getMessage().contains("unknown version"));
            nipa.on("GET /version", 503, "down");
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), false).kind);
        }
        assertEquals(FormValidation.Kind.ERROR, d.doTestConnection("not a url", false).kind);
    }

    @Test
    void projectTestConnection(JenkinsRule j) throws Exception {
        NipaProject.DescriptorImpl d = projectDescriptor(j);
        String project = "GET /api/v1/orgs/acme/projects/game";
        try (FakeNipa nipa = new FakeNipa()) {
            nipa.on("GET /version", 200, "{\"version\":\"v1.4.0\"}");
            nipa.on(project, 200, "{\"id\":\"p1\",\"slug\":\"game\"}");
            TestSupport.addSecret("tok", TestSupport.TOKEN);
            TestSupport.addSecret("plain", "not-a-service-token");
            FormValidation ok = d.doTestConnection(nipa.url(), false, "acme", "game", "tok");
            assertEquals(FormValidation.Kind.OK, ok.kind, ok.getMessage());
            assertTrue(ok.getMessage().contains("v1.4.0") && ok.getMessage().contains("acme/game"), ok.getMessage());
            FakeNipa.Request last = nipa.requests.get(nipa.requests.size() - 1);
            assertEquals("/api/v1/orgs/acme/projects/game", last.target());
            assertEquals("Bearer " + TestSupport.TOKEN, last.authorization());
            assertNull(nipa.requests.get(0).authorization(), "GET /version is sent without the token");

            assertEquals(FormValidation.Kind.WARNING, d.doTestConnection(nipa.url(), false, "acme", "game", "").kind);
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), false, "acme", "game", "missing").kind);
            assertEquals(FormValidation.Kind.WARNING, d.doTestConnection(nipa.url(), false, "acme", "game", "plain").kind);
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), false, " ", "game", "tok").kind);
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), false, "acme", null, "tok").kind);

            nipa.on(project, 403, "{\"error\":\"token is for another project\"}");
            FormValidation denied = d.doTestConnection(nipa.url(), false, "acme", "game", "tok");
            assertEquals(FormValidation.Kind.ERROR, denied.kind);
            assertTrue(denied.getMessage().contains("not readable"), denied.getMessage());
            assertFalse(denied.getMessage().contains(TestSupport.TOKEN), "the token is never echoed");

            nipa.on("GET /version", 200, "{}");
            assertTrue(d.doTestConnection(nipa.url(), false, "acme", "game", "tok").getMessage().contains("unknown version"));
            nipa.on("GET /version", 503, "down");
            assertEquals(FormValidation.Kind.ERROR, d.doTestConnection(nipa.url(), false, "acme", "game", "tok").kind);
        }
        assertEquals(FormValidation.Kind.ERROR, d.doTestConnection("not a url", false, "acme", "game", "tok").kind);
    }

    @Test
    void credentialListsNeedAdminister(JenkinsRule j) throws Exception {
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        NipaProject.DescriptorImpl d = projectDescriptor(j);
        ListBoxModel admin = d.doFillCredentialsIdItems("");
        assertTrue(admin.stream().anyMatch(o -> o.value.equals("tok")));
        assertTrue(d.doFillWebhookSecretCredentialsIdItems("").stream().anyMatch(o -> o.value.equals("tok")));

        j.jenkins.setSecurityRealm(j.createDummySecurityRealm());
        j.jenkins.setAuthorizationStrategy(new MockAuthorizationStrategy()
                .grant(Jenkins.READ, Item.READ).everywhere().to("bob"));
        try (ACLContext ignored = ACL.as2(User.getById("bob", true).impersonate2())) {
            assertFalse(d.doFillCredentialsIdItems("").stream().anyMatch(o -> o.value.equals("tok")));
            assertFalse(d.doFillWebhookSecretCredentialsIdItems("").stream().anyMatch(o -> o.value.equals("tok")));
            assertThrows(AccessDeniedException.class, () -> descriptor(j).doCheckUrl("https://x"));
            assertThrows(AccessDeniedException.class, () -> descriptor(j).doTestConnection("https://x", false));
            assertThrows(AccessDeniedException.class, () -> d.doCheckOrg("acme"));
            assertThrows(AccessDeniedException.class, () -> d.doCheckProject("game"));
            assertThrows(AccessDeniedException.class,
                    () -> d.doTestConnection("https://x", false, "acme", "game", "tok"));
        }
    }

    @Test
    void credentialFieldsOfferAddButton(JenkinsRule j) throws Exception {
        NipaServer s = new NipaServer("nipa", "https://nipa.example.com");
        s.setProjects(List.of(new NipaProject("acme", "game")));
        NipaGlobalConfiguration.get().setServers(List.of(s));
        String html = j.createWebClient().goTo("configure").getWebResponse().getContentAsString();
        // one store-backed Add menu per credential field of the project (service token + webhook secret)
        int menus = html.split("credentials-add-menu", -1).length - 1;
        assertTrue(menus >= 2, "expected an Add menu for both credential fields, found " + menus);
        assertTrue(html.contains("Add Nipa project"), "projects are a repeatable list inside the server");
    }

    @Test
    void credentialChecksExplainMissingSecrets(JenkinsRule j) throws Exception {
        TestSupport.addSecret("hook", TestSupport.SECRET);
        NipaProject.DescriptorImpl d = projectDescriptor(j);
        FormValidation empty = d.doCheckWebhookSecretCredentialsId("");
        assertEquals(FormValidation.Kind.WARNING, empty.kind);
        assertTrue(empty.getMessage().contains("rejected (401)"));
        assertEquals(FormValidation.Kind.WARNING, d.doCheckCredentialsId(" ").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckWebhookSecretCredentialsId("gone").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckCredentialsId("gone").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckWebhookSecretCredentialsId("hook").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckCredentialsId("hook").kind);

        j.jenkins.setSecurityRealm(j.createDummySecurityRealm());
        j.jenkins.setAuthorizationStrategy(new MockAuthorizationStrategy()
                .grant(Jenkins.READ).everywhere().to("bob"));
        try (ACLContext ignored = ACL.as2(User.getById("bob", true).impersonate2())) {
            assertEquals(FormValidation.Kind.OK, d.doCheckWebhookSecretCredentialsId("gone").kind,
                    "non-admins learn nothing about credential ids");
            assertEquals(FormValidation.Kind.OK, d.doCheckCredentialsId("").kind);
        }
    }

    @Test
    void triggerConfigRoundtrip(JenkinsRule j) throws Exception {
        NipaServer server = new NipaServer("nipa", "https://nipa.example.com");
        server.setProjects(List.of(new NipaProject("acme", "game")));
        NipaGlobalConfiguration.get().setServers(List.of(server, new NipaServer("other", "https://other.example.com")));
        FreeStyleProject p = j.createFreeStyleProject();
        NipaTrigger t = new NipaTrigger("acme", "game");
        t.setServer("nipa");
        t.setEvents("push, tag.created");
        t.setBranchRegex("main|release/.*");
        t.setTagRegex("v.*");
        p.addTrigger(t);
        j.configRoundtrip(p);
        NipaTrigger after = p.getTrigger(NipaTrigger.class);
        j.assertEqualDataBoundBeans(t, after);

        NipaTrigger.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaTrigger.DescriptorImpl.class);
        assertTrue(d.isApplicable(p));
        assertEquals(NipaTrigger.DEFAULT_EVENTS, d.getDefaultEvents());
        assertEquals(3, d.doFillServerItems(p).size());
        assertEquals(0, d.doFillServerItems(null).size());
        assertEquals(FormValidation.Kind.ERROR, d.doCheckBranchRegex(p, "([").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckBranchRegex(null, "([").kind);
        assertEquals(FormValidation.Kind.ERROR, d.doCheckTagRegex(p, "([").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckTagRegex(p, "server-v.*").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckTagRegex(null, "([").kind);
    }

    @Test
    void triggerOrgAndProjectAreDropdownsOfConfiguredProjects(JenkinsRule j) throws Exception {
        NipaServer a = new NipaServer("nipa", "https://nipa.example.com");
        a.setProjects(List.of(new NipaProject("acme", "game"), new NipaProject("acme", "tools"),
                new NipaProject("beta", "site")));
        NipaServer b = new NipaServer("other", "https://other.example.com");
        b.setProjects(List.of(new NipaProject("zeta", "app"), new NipaProject("acme", "mirror")));
        NipaGlobalConfiguration.get().setServers(List.of(a, b));
        FreeStyleProject p = j.createFreeStyleProject();
        NipaTrigger.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaTrigger.DescriptorImpl.class);

        assertEquals(List.of("acme", "beta"), values(d.doFillOrgItems(p, "nipa")));
        assertEquals(List.of("acme", "beta", "zeta"), values(d.doFillOrgItems(p, "")), "any server: union, sorted");
        assertEquals(List.of("game", "tools"), values(d.doFillProjectItems(p, "nipa", "acme")));
        assertEquals(List.of("game", "mirror", "tools"), values(d.doFillProjectItems(p, "", "acme")));
        assertEquals(List.of(), values(d.doFillProjectItems(p, "nipa", "")), "no org selected yet");
        assertEquals(List.of(), values(d.doFillOrgItems(p, "missing")));

        // a saved value that is no longer configured stays selectable, labelled
        NipaTrigger t = new NipaTrigger("gone", "old");
        t.setServer("nipa");
        p.addTrigger(t);
        ListBoxModel orgs = d.doFillOrgItems(p, "nipa");
        assertEquals(List.of("acme", "beta", "gone"), values(orgs));
        assertEquals("gone (not configured)", orgs.get(2).name);
        assertEquals(List.of("old"), values(d.doFillProjectItems(p, "nipa", "gone")));
        assertEquals(List.of("game", "tools"), values(d.doFillProjectItems(p, "nipa", "acme")),
                "the saved project is only kept under its own org");
        j.configRoundtrip(p);
        j.assertEqualDataBoundBeans(t, p.getTrigger(NipaTrigger.class));

        assertEquals(0, d.doFillOrgItems(null, "nipa").size());
        assertEquals(0, d.doFillProjectItems(null, "nipa", "acme").size());
        j.jenkins.setSecurityRealm(j.createDummySecurityRealm());
        j.jenkins.setAuthorizationStrategy(new MockAuthorizationStrategy()
                .grant(Jenkins.READ, Item.READ).everywhere().to("bob"));
        try (ACLContext ignored = ACL.as2(User.getById("bob", true).impersonate2())) {
            assertEquals(0, d.doFillOrgItems(p, "nipa").size(), "needs Configure on the job");
            assertEquals(0, d.doFillProjectItems(p, "nipa", "acme").size());
        }
    }

    private static List<String> values(ListBoxModel m) {
        return m.stream().map(o -> o.value).toList();
    }

    @Test
    void triggerWarnsWhenTheProjectIsNotConfigured(JenkinsRule j) throws Exception {
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        TestSupport.addSecret("hook", TestSupport.SECRET);
        NipaServer server = new NipaServer("nipa", "https://nipa.example.com");
        server.setProjects(List.of(TestSupport.project("acme", "game", "tok", "hook")));
        NipaGlobalConfiguration.get().setServers(List.of(server, new NipaServer("other", "https://other.example.com")));
        FreeStyleProject p = j.createFreeStyleProject();
        NipaTrigger.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaTrigger.DescriptorImpl.class);

        assertEquals(FormValidation.Kind.OK, d.doCheckProject(p, "game", "acme", "").kind, "any server");
        assertEquals(FormValidation.Kind.OK, d.doCheckProject(p, "game", "acme", "nipa").kind);
        FormValidation missing = d.doCheckProject(p, "tools", "acme", "");
        assertEquals(FormValidation.Kind.WARNING, missing.kind);
        assertTrue(missing.getMessage().contains("No Nipa project acme/tools is configured"), missing.getMessage());
        assertTrue(missing.getMessage().contains("will be rejected"), missing.getMessage());
        FormValidation otherServer = d.doCheckProject(p, "game", "acme", "other");
        assertEquals(FormValidation.Kind.WARNING, otherServer.kind);
        assertTrue(otherServer.getMessage().contains("under server &#039;other&#039;")
                || otherServer.getMessage().contains("under server 'other'"), otherServer.getMessage());
        assertEquals(FormValidation.Kind.ERROR, d.doCheckProject(p, " ", "acme", "").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckProject(p, "game", "", "").kind, "org is flagged on its own field");
        assertEquals(FormValidation.Kind.ERROR, d.doCheckOrg(p, "").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckOrg(p, "acme").kind);
        // no job context or no CONFIGURE: nothing is revealed
        assertEquals(FormValidation.Kind.OK, d.doCheckProject(null, "tools", "acme", "").kind);
        assertEquals(FormValidation.Kind.OK, d.doCheckOrg(null, "").kind);
    }

    @Test
    void triggerWarnsWhenTheBindingCannotAuthenticate(JenkinsRule j) throws Exception {
        TestSupport.addSecret("tok", TestSupport.TOKEN);
        TestSupport.addSecret("hook", TestSupport.SECRET);
        NipaServer server = new NipaServer("nipa", "https://nipa.example.com");
        server.setProjects(List.of(
                TestSupport.project("acme", "nohook", "tok", null),
                TestSupport.project("acme", "gonehook", "tok", "deleted"),
                TestSupport.project("acme", "notoken", null, "hook"),
                TestSupport.project("acme", "split", null, "hook")));
        NipaServer other = new NipaServer("other", "https://other.example.com");
        other.setProjects(List.of(TestSupport.project("acme", "split", "tok", null)));
        NipaGlobalConfiguration.get().setServers(List.of(server, other));
        FreeStyleProject p = j.createFreeStyleProject();
        NipaTrigger.DescriptorImpl d = j.jenkins.getDescriptorByType(NipaTrigger.DescriptorImpl.class);

        for (String project : List.of("nohook", "gonehook")) {
            FormValidation v = d.doCheckProject(p, project, "acme", "");
            assertEquals(FormValidation.Kind.WARNING, v.kind, project);
            assertTrue(v.getMessage().contains("has no webhook secret credential"), v.getMessage());
            assertTrue(v.getMessage().contains("will be rejected"), v.getMessage());
        }
        FormValidation noToken = d.doCheckProject(p, "notoken", "acme", "nipa");
        assertEquals(FormValidation.Kind.WARNING, noToken.kind);
        assertTrue(noToken.getMessage().contains("has no service token credential"), noToken.getMessage());
        // neither server's binding has both credentials: a secret exists, so the token is what's missing
        FormValidation split = d.doCheckProject(p, "split", "acme", "");
        assertEquals(FormValidation.Kind.WARNING, split.kind);
        assertTrue(split.getMessage().contains("has no service token credential"), split.getMessage());
        // the warning never reveals credential ids
        assertFalse(d.doCheckProject(p, "gonehook", "acme", "").getMessage().contains("deleted"));
        // once one binding is complete the form is happy
        TestSupport.addSecret("hook2", "other-secret");
        other.setProjects(List.of(TestSupport.project("acme", "split", "tok", "hook2")));
        assertEquals(FormValidation.Kind.OK, d.doCheckProject(p, "split", "acme", "").kind);
        assertEquals(FormValidation.Kind.WARNING, d.doCheckProject(p, "split", "acme", "nipa").kind);
    }
}
