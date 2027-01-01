using System;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using Nipa.Editor.Core.Daemon;
using Nipa.Editor.Core.Paths;
using Nipa.Editor.Core.Session;
using NUnit.Framework;

namespace Nipa.Core.Tests
{
    [TestFixture]
    public class SignInTests
    {
        [Test]
        public void RequiredOnlyForAServerSession()
        {
            Assert.That(SignIn.IsRequired(new DaemonException(401, "sign in to this server first")), Is.True);
            Assert.That(SignIn.IsRequired(new AggregateException(new DaemonException(401, "unable to get access token"))), Is.True);
            Assert.That(SignIn.IsRequired(new DaemonException(401, "invalid daemon token")), Is.False);
            Assert.That(SignIn.IsRequired(new DaemonException(403, "no")), Is.False);
            Assert.That(SignIn.IsRequired(new InvalidOperationException("x")), Is.False);
            Assert.That(SignIn.IsRequired(null), Is.False);
        }

        [Test]
        public void ErrorTextPointsToSignIn()
        {
            Assert.That(MaintenanceNotes.ErrorText(new DaemonException(401, "expired")), Is.EqualTo("expired\n" + SignIn.Hint));
            Assert.That(MaintenanceNotes.ErrorText(new DaemonException(403, "no")), Is.EqualTo("no"));
        }

        [TestCase("https://nipa.example:8443/acme/game", "https://nipa.example:8443")]
        [TestCase("http://localhost:7000", "http://localhost:7000")]
        [TestCase("nipa.example/acme/game", "nipa.example")]
        [TestCase(" ", null)]
        [TestCase(null, null)]
        public void ServerOfCloneUrl(string url, string expected)
        {
            Assert.That(SignIn.ServerOf(url), Is.EqualTo(expected));
        }

        [Test]
        public void AccountTexts()
        {
            var mail = new AccountStatusResponse { Host = "h", SignedIn = true, Email = "a@b.c", UserId = "u1" };
            var ssh = new AccountStatusResponse { Host = "h", SignedIn = true, Email = "", UserId = "u1" };
            var none = new AccountStatusResponse { Host = "h" };
            Assert.That(SignIn.AccountText("http://h", mail, false), Is.EqualTo("Signed in to h as a@b.c"));
            Assert.That(SignIn.AccountText("http://h", ssh, false), Is.EqualTo("Signed in to h with an SSH key (user u1)"));
            Assert.That(SignIn.AccountText("http://h", none, false), Is.EqualTo("No stored session for h"));
            Assert.That(SignIn.AccountText("http://h", null, false), Is.EqualTo("Server: http://h"));
            Assert.That(SignIn.AccountText("http://h", none, true), Is.EqualTo("You are not signed in to h."));
            Assert.That(SignIn.AccountText("http://h", mail, true), Does.Contain("expired or was rejected"));
            Assert.That(SignIn.AccountText(null, null, true), Does.Contain("the server"));
        }

        [Test]
        public void KeyPathIsAlwaysAbsolute()
        {
            var home = Path.GetFullPath(Path.GetTempPath());
            Assert.That(SignIn.KeyPath(null, home), Is.Empty);
            Assert.That(SignIn.KeyPath(" ~/.ssh/id ", home), Is.EqualTo(Path.Combine(home, ".ssh/id")));
            Assert.That(SignIn.KeyPath(Path.Combine(home, "id"), home), Is.EqualTo(Path.Combine(home, "id")));
            Assert.Throws<ArgumentException>(() => SignIn.KeyPath("id_ed25519", home));
        }
    }

    [TestFixture]
    public class SignInSessionTests
    {
        const string Locks = "{\"user_id\":\"u1\",\"branch\":\"main\"}";
        const string Denied = "{\"code\":\"Unauthenticated\",\"message\":\"sign in to this server first\"}";
        FakeDaemon fake;
        NipaSession session;
        volatile bool signedIn;

        [SetUp]
        public async Task SetUp()
        {
            signedIn = false;
            fake = new FakeDaemon();
            var root = Path.GetFullPath(Path.Combine(Path.GetTempPath(), "nipa-clone"));
            session = new NipaSession(new DaemonClient(fake.Endpoint()), new ProjectPaths(root, root));
            fake.On("WatchRepo", "{\"repo\":{\"url\":\"https://nipa.example/acme/game\",\"branch\":\"main\"}}");
            fake.On("Status", "{\"branch\":\"main\"}");
            fake.On("WatchChanges", new Reply { Lines = new string[0], Hold = true });
            fake.On("WatchEvents", new Reply { Lines = new string[0], Hold = true });
            fake.Handlers["LockStatus"] = _ => signedIn ? new Reply { Body = Locks } : new Reply { Status = 401, Body = Denied };
            fake.Handlers["AccountStatus"] = _ => new Reply
            {
                Body = "{\"host\":\"nipa.example\",\"address\":\"https://nipa.example\",\"signed_in\":" + (signedIn ? "true" : "false") + ",\"email\":\"" + (signedIn ? "a@b.c" : "") + "\",\"user_id\":\"\"}",
            };
            fake.Handlers["Login"] = _ => { signedIn = true; return new Reply { Body = "{\"mfa_required\":false,\"mfa_challenge\":\"\",\"expires_in\":0}" }; };
            fake.Handlers["LoginSSH"] = _ => { signedIn = true; return new Reply(); };
            await session.StartAsync();
        }

        [TearDown]
        public void TearDown()
        {
            session.Dispose();
            fake.Dispose();
        }

        string LastBody(string method) => fake.Requests.Last(r => r.Method == method).Body;

        [Test]
        public void ConnectsSignedOut()
        {
            Assert.That(session.SignInRequired, Is.True);
            Assert.That(session.AccountText, Is.EqualTo("You are not signed in to nipa.example."));
            Assert.That(LastBody("AccountStatus"), Is.EqualTo("{\"server\":\"https://nipa.example\"}"));
        }

        [Test]
        public async Task PasswordSignInRefreshesTheSession()
        {
            var changed = 0;
            session.AccountChanged += () => changed++;
            var flow = new SignInFlow();
            Assert.That(await flow.PasswordAsync(session, " a@b.c ", "p w"), Is.True);
            Assert.That(LastBody("Login"), Is.EqualTo("{\"host\":\"https://nipa.example\",\"username\":\"a@b.c\",\"password\":\"p w\"}"));
            Assert.That(session.SignInRequired, Is.False);
            Assert.That(session.AccountText, Is.EqualTo("Signed in to nipa.example as a@b.c"));
            Assert.That(session.Locks.Branch, Is.EqualTo("main"));
            Assert.That(changed, Is.GreaterThan(0));
        }

        [Test]
        public async Task PasswordFailuresStayOnTheFirstStep()
        {
            var flow = new SignInFlow();
            Assert.That(await flow.PasswordAsync(session, "", "x"), Is.False);
            Assert.That(await flow.PasswordAsync(session, "a", ""), Is.False);
            Assert.That(flow.Error, Does.Contain("Enter your email"));
            Assert.That(fake.Requests.Any(r => r.Method == "Login"), Is.False);
            fake.On("Login", new Reply { Status = 400, Body = "{\"code\":\"InvalidArgument\",\"message\":\"invalid email or password\"}" });
            Assert.That(await flow.PasswordAsync(session, "a", "secret"), Is.False);
            Assert.That(flow.Error, Is.EqualTo("invalid email or password"));
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Credentials));
            Assert.That(session.SignInRequired, Is.True);
        }

        void RequireCode(int expiresIn = 300)
        {
            fake.Handlers["Login"] = r =>
            {
                if (!r.Body.Contains("\"mfa_challenge\""))
                    return new Reply { Body = "{\"mfa_required\":true,\"mfa_challenge\":\"ch1\",\"expires_in\":" + expiresIn + "}" };
                if (!r.Body.Contains("\"otp\":\"123456\""))
                    return new Reply { Status = 400, Body = "{\"code\":\"InvalidArgument\",\"message\":\"invalid code\"}" };
                signedIn = true;
                return new Reply();
            };
        }

        [Test]
        public async Task TwoFactorCodeFinishesTheSignIn()
        {
            RequireCode();
            var flow = new SignInFlow();
            Assert.That(await flow.CodeAsync(session, "123456"), Is.False, "no challenge yet");
            Assert.That(await flow.PasswordAsync(session, "a@b.c", "pw"), Is.False);
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Code));
            Assert.That(flow.Error, Is.Null);
            Assert.That(session.SignInRequired, Is.True, "the challenge is not a session");
            Assert.That(await flow.CodeAsync(session, " "), Is.False);
            Assert.That(flow.Error, Does.Contain("authenticator"));
            Assert.That(await flow.CodeAsync(session, "000000"), Is.False);
            Assert.That(flow.Error, Is.EqualTo("invalid code"));
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Code));
            Assert.That(await flow.CodeAsync(session, " 123456 "), Is.True);
            Assert.That(LastBody("Login"), Is.EqualTo("{\"host\":\"https://nipa.example\",\"username\":\"a@b.c\",\"otp\":\"123456\",\"mfa_challenge\":\"ch1\"}"));
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Credentials));
            Assert.That(session.SignInRequired, Is.False);
        }

        [Test]
        public async Task CodeStepGoesBackAfterTooManyOrTooLate()
        {
            RequireCode();
            var now = new DateTime(2026, 1, 1, 0, 0, 0, DateTimeKind.Utc);
            var flow = new SignInFlow(() => now);
            await flow.PasswordAsync(session, "a", "pw");
            for (var i = 0; i < SignInFlow.MaxCodes; i++)
            {
                Assert.That(flow.Step, Is.EqualTo(SignInStep.Code));
                await flow.CodeAsync(session, "000000");
            }
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Credentials));
            Assert.That(flow.Error, Is.EqualTo("invalid code. Enter your password again."));

            await flow.PasswordAsync(session, "a", "pw");
            now = now.AddSeconds(301);
            Assert.That(await flow.CodeAsync(session, "123456"), Is.False);
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Credentials));
            Assert.That(flow.Error, Does.Contain("ran out"));
        }

        [Test]
        public async Task TwoFactorWithoutAChallengeNamesTheAlternatives()
        {
            fake.On("Login", "{\"mfa_required\":true}");
            var flow = new SignInFlow();
            Assert.That(await flow.PasswordAsync(session, "a", "pw"), Is.False);
            Assert.That(flow.Step, Is.EqualTo(SignInStep.Credentials));
            Assert.That(flow.Error, Does.Contain("nipa login").And.Contain("Nipa Desktop"));
        }

        [Test]
        public async Task SshSignIn()
        {
            var flow = new SignInFlow();
            var key = Path.Combine(Path.GetFullPath(Path.GetTempPath()), "id");
            Assert.That(await flow.SshAsync(session, "", "", "phrase"), Is.False);
            Assert.That(flow.Error, Does.Contain("needs the path"));
            Assert.That(await flow.SshAsync(session, "", "id", ""), Is.False);
            Assert.That(flow.Error, Does.Contain("full path"));
            Assert.That(fake.Requests.Any(r => r.Method == "LoginSSH"), Is.False);
            Assert.That(await flow.SshAsync(session, " a@b.c ", key, "phrase"), Is.True);
            var body = LastBody("LoginSSH");
            Assert.That(body, Does.StartWith("{\"server\":\"https://nipa.example\",\"email\":\"a@b.c\",\"key_path\":"));
            Assert.That(body, Does.EndWith("\"passphrase\":\"phrase\"}"));
            Assert.That(session.SignInRequired, Is.False);
            fake.On("LoginSSH", new Reply { Status = 400, Body = "{\"message\":\"invalid email or SSH key\"}" });
            Assert.That(await flow.SshAsync(session, null, null, null), Is.False);
            Assert.That(flow.Error, Is.EqualTo("invalid email or SSH key"));
        }

        [Test]
        public async Task ExpiredSessionIsNoticedAndClearedBySigningInElsewhere()
        {
            signedIn = true;
            await session.RefreshLocksAsync();
            Assert.That(session.SignInRequired, Is.False);
            Assert.That(session.Account.Email, Is.EqualTo("a@b.c"));
            fake.On("Update", new Reply { Lines = new[] { "{\"failure\":{\"code\":401,\"message\":\"sign in to this server first\"}}" } });
            Assert.ThrowsAsync<DaemonException>(() => session.UpdateAsync(null));
            Assert.That(session.SignInRequired, Is.True);
            Assert.That(session.AccountText, Does.Contain("expired"));
            await session.RefreshAsync();
            Assert.That(session.SignInRequired, Is.True, "a local status call proves nothing");
            await session.RefreshLocksAsync();
            Assert.That(session.SignInRequired, Is.False);
        }

        [Test]
        public void StreamsNoticeAMissingSession()
        {
            var before = 0;
            session.AccountChanged += () => before++;
            fake.On("ReadBlob", new Reply { Lines = new[] { "{\"failure\":{\"code\":401,\"message\":\"x\"}}" } });
            fake.On("Preview", new Reply { Lines = new[] { "{\"failure\":{\"code\":401,\"message\":\"x\"}}" } });
            Assert.ThrowsAsync<DaemonException>(() => session.ReadRevisionAsync("r", "a"));
            Assert.ThrowsAsync<DaemonException>(() => session.PreviewAsync(null, null));
            Assert.That(session.SignInRequired, Is.True);
            Assert.That(before, Is.EqualTo(0), "no event without a change");
        }

        [Test]
        public void LockingWithoutASessionThrowsInsteadOfListingFailures()
        {
            fake.On("ProxyLockFile", new Reply { Status = 401, Body = Denied });
            var ex = Assert.ThrowsAsync<DaemonException>(() => session.LockAsync(new[] { "Assets/a.png" }));
            Assert.That(SignIn.IsRequired(ex), Is.True);
        }

        [Test]
        public async Task OlderDaemonLeavesTheAccountUnknown()
        {
            fake.On("AccountStatus", new Reply { Status = 404, Body = "{\"message\":\"unknown method\"}" });
            signedIn = true;
            await session.RefreshLocksAsync();
            Assert.That(session.Account, Is.Null);
            Assert.That(session.AccountText, Is.EqualTo("Server: https://nipa.example"));
        }

        [Test]
        public async Task SignInNeedsAServer()
        {
            using var bare = new NipaSession(new DaemonClient(fake.Endpoint()), session.Paths);
            var flow = new SignInFlow();
            Assert.That(await flow.PasswordAsync(bare, "a", "b"), Is.False);
            Assert.That(flow.Error, Does.Contain("no server URL"));
        }
    }
}
