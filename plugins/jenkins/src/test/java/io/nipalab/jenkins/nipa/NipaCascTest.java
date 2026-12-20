package io.nipalab.jenkins.nipa;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertInstanceOf;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertSame;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import hudson.tools.InstallSourceProperty;
import io.jenkins.plugins.casc.ConfigurationAsCode;
import io.jenkins.plugins.casc.ConfigurationContext;
import io.jenkins.plugins.casc.ConfiguratorException;
import io.jenkins.plugins.casc.ConfiguratorRegistry;
import io.jenkins.plugins.casc.misc.Util;
import io.jenkins.plugins.casc.model.CNode;
import io.jenkins.plugins.casc.yaml.YamlSource;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.nio.charset.StandardCharsets;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.jvnet.hudson.test.JenkinsRule;
import org.jvnet.hudson.test.junit.jupiter.WithJenkins;

/** Configuration as Code: the global Nipa configuration and the Nipa CLI tool, from YAML and back. */
@WithJenkins
class NipaCascTest {
    private static final String GAME_TOKEN = "nipa_st_casc_token_value";
    private static final String GAME_HOOK = "casc-webhook-secret-value";

    @BeforeEach
    void secretsInTheEnvironment() {
        // JCasC resolves ${NAME} from the environment, then from system properties
        System.setProperty("NIPA_GAME_TOKEN", GAME_TOKEN);
        System.setProperty("NIPA_GAME_WEBHOOK_SECRET", GAME_HOOK);
    }

    @AfterEach
    void clearSecrets() {
        System.clearProperty("NIPA_GAME_TOKEN");
        System.clearProperty("NIPA_GAME_WEBHOOK_SECRET");
    }

    private static void apply(String resource) throws ConfiguratorException {
        ConfigurationAsCode.get().configure(NipaCascTest.class.getResource(resource).toExternalForm());
    }

    private static void applyYaml(String yaml) throws ConfiguratorException {
        ConfigurationAsCode.get().configureWith(
                YamlSource.of(new ByteArrayInputStream(yaml.getBytes(StandardCharsets.UTF_8))));
    }

    private static ConfigurationContext context() {
        return new ConfigurationContext(ConfiguratorRegistry.get());
    }

    @Test
    void configuresServersProjectsCredentialsAndTools(JenkinsRule j) throws Exception {
        apply("casc.yaml");

        NipaGlobalConfiguration config = NipaGlobalConfiguration.get();
        assertEquals(2, config.getServers().size());
        NipaServer nipa = config.findServer("nipa");
        assertEquals("https://nipa.example.com", nipa.getUrl(), "the trailing slash is dropped as in the form");
        assertFalse(nipa.isSkipTlsVerify());
        assertEquals(2, nipa.getProjects().size());
        NipaProject game = nipa.findProject("acme", "game");
        assertEquals("nipa-game-token", game.getCredentialsId());
        assertEquals("nipa-game-hook", game.getWebhookSecretCredentialsId());
        // the credentials block resolved the placeholders into Jenkins credentials
        assertEquals(GAME_TOKEN, game.token().getPlainText());
        assertEquals(GAME_HOOK, game.webhookSecret().getPlainText());
        assertNull(nipa.findProject("acme", "tools").getWebhookSecretCredentialsId());
        NipaServer staging = config.findServer("staging");
        assertTrue(staging.isSkipTlsVerify());
        assertTrue(staging.getProjects().isEmpty());
        // the binding the webhook endpoint and the steps use
        assertEquals("nipa/acme/game", config.resolveBinding("test", null, "acme", "game").id());

        NipaInstallation[] tools = NipaInstallation.installations();
        assertEquals(3, tools.length);
        NipaCliInstaller release = installer(tools[0]);
        assertEquals("nipa", tools[0].getName());
        assertEquals("v26.12.3", release.getVersion());
        assertEquals(NipaCliInstaller.DEFAULT_URL, release.getUrl());
        assertEquals(NipaCliInstaller.DEFAULT_CHECKSUMS_URL, release.getChecksumsUrl());
        assertFalse(release.isSkipChecksum());
        NipaCliInstaller mirror = installer(tools[1]);
        assertEquals("windows", mirror.getLabel());
        assertEquals("https://mirror.example.com/nipa/{version}/nipa-{version}-{os}-{arch}.{ext}", mirror.getUrl());
        assertEquals("https://mirror.example.com/nipa/{version}/SHA256SUMS-cli.txt", mirror.getChecksumsUrl());
        assertEquals("/opt/nipa/bin", tools[2].getHome());
        assertTrue(tools[2].getProperties().isEmpty());

        // survives a reload from disk like a UI-saved configuration
        NipaGlobalConfiguration reloaded = new NipaGlobalConfiguration();
        j.assertEqualDataBoundBeans(config.getServers(), reloaded.getServers());
    }

    private static NipaCliInstaller installer(NipaInstallation tool) {
        InstallSourceProperty p = tool.getProperties().get(InstallSourceProperty.class);
        assertEquals(1, p.installers.size());
        return assertInstanceOf(NipaCliInstaller.class, p.installers.get(0));
    }

    @Test
    void exportsCredentialIdsOnlyAndRoundTrips(JenkinsRule j) throws Exception {
        apply("casc.yaml");
        ConfigurationContext ctx = context();

        CNode nipa = Util.getUnclassifiedRoot(ctx).get("nipa");
        String exported = Util.toYamlString(nipa);
        assertEquals("""
                servers:
                - id: "nipa"
                  projects:
                  - credentialsId: "nipa-game-token"
                    org: "acme"
                    project: "game"
                    webhookSecretCredentialsId: "nipa-game-hook"
                  - credentialsId: "nipa-game-token"
                    org: "acme"
                    project: "tools"
                  url: "https://nipa.example.com"
                - id: "staging"
                  skipTlsVerify: true
                  url: "https://staging.example.com"
                """, exported);

        String tool = Util.toYamlString(Util.getToolRoot(ctx).get("nipa"));
        assertTrue(tool.contains("nipaCli:"), tool);
        assertTrue(tool.contains("version: \"v26.12.3\""), tool);
        assertTrue(tool.contains("https://mirror.example.com/nipa/{version}/SHA256SUMS-cli.txt"), tool);
        assertTrue(tool.contains("home: \"/opt/nipa/bin\""), tool);

        // the whole export never carries a secret in plain text
        ByteArrayOutputStream all = new ByteArrayOutputStream();
        ConfigurationAsCode.get().export(all);
        String full = all.toString(StandardCharsets.UTF_8);
        assertTrue(full.contains("webhookSecretCredentialsId: \"nipa-game-hook\""), full);
        assertFalse(full.contains(GAME_TOKEN), "the service token must not be exported in plain text");
        assertFalse(full.contains(GAME_HOOK), "the webhook secret must not be exported in plain text");

        // what was exported configures the same beans again
        List<NipaServer> before = NipaGlobalConfiguration.get().getServers();
        NipaInstallation[] toolsBefore = NipaInstallation.installations();
        NipaGlobalConfiguration.get().setServers(List.of());
        applyYaml("unclassified:\n  nipa:\n" + indent(exported, 4) + "tool:\n  nipa:\n" + indent(tool, 4));
        j.assertEqualDataBoundBeans(before, NipaGlobalConfiguration.get().getServers());
        NipaInstallation[] toolsAfter = NipaInstallation.installations();
        assertEquals(toolsBefore.length, toolsAfter.length);
        for (int i = 0; i < toolsBefore.length; i++) {
            assertEquals(toolsBefore[i].getName(), toolsAfter[i].getName());
            assertEquals(toolsBefore[i].getHome(), toolsAfter[i].getHome());
        }
        j.assertEqualDataBoundBeans(installer(toolsBefore[1]), installer(toolsAfter[1]));
    }

    private static String indent(String yaml, int spaces) {
        String pad = " ".repeat(spaces);
        StringBuilder out = new StringBuilder();
        for (String line : yaml.split("\n")) {
            out.append(pad).append(line).append('\n');
        }
        return out.toString();
    }

    @Test
    void duplicatesAreRefusedLikeInTheForm(JenkinsRule j) throws Exception {
        apply("casc.yaml");
        List<NipaServer> before = NipaGlobalConfiguration.get().getServers();

        ConfiguratorException server = assertThrows(ConfiguratorException.class, () -> apply("casc-duplicate-server.yaml"));
        assertTrue(messages(server).contains("Duplicate Nipa server ID: nipa"), messages(server));
        ConfiguratorException project = assertThrows(ConfiguratorException.class,
                () -> apply("casc-duplicate-project.yaml"));
        assertTrue(messages(project).contains("Duplicate Nipa project acme/game on server nipa"), messages(project));
        ConfiguratorException badId = assertThrows(ConfiguratorException.class,
                () -> applyYaml("unclassified:\n  nipa:\n    servers:\n      - id: \"bad id\"\n        url: https://x\n"));
        assertTrue(messages(badId).contains("Every Nipa server needs a valid ID"), messages(badId));
        ConfiguratorException unknown = assertThrows(ConfiguratorException.class,
                () -> applyYaml("unclassified:\n  nipa:\n    servers:\n      - id: nipa\n        url: https://x\n"
                        + "        token: nipa_st_literal\n"));
        assertTrue(messages(unknown).contains("token"), messages(unknown));

        // a refused configuration leaves the previous one in place
        assertSame(before.get(0), NipaGlobalConfiguration.get().getServers().get(0));
        assertEquals(2, NipaGlobalConfiguration.get().getServers().size());
    }

    private static String messages(Throwable t) {
        StringBuilder all = new StringBuilder();
        for (Throwable c = t; c != null; c = c.getCause()) {
            all.append(c.getMessage()).append(" | ");
        }
        return all.toString();
    }
}
