using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Threading.Tasks;
using Nipa.Editor.Core.Daemon;
using Nipa.Editor.Core.Merge;
using Nipa.Editor.Core.Paths;
using Nipa.Editor.Core.Session;
using Nipa.Editor.Core.Status;
using NUnit.Framework;

namespace Nipa.Core.Tests
{
    [TestFixture]
    public class HeadNamesTests
    {
        [Test]
        public void DescribesEveryKind()
        {
            Assert.That(HeadNames.Describe((StatusHead)null), Is.Null);
            Assert.That(HeadNames.Describe(new StatusHead { Kind = "tag", Name = "v1" }), Is.EqualTo("tag v1"));
            Assert.That(HeadNames.Describe(new StatusHead { Kind = "", Name = "v1" }), Is.EqualTo("tag v1"));
            Assert.That(HeadNames.Describe(new StatusHead { Kind = "commit", Name = "4fz1" }), Is.EqualTo("commit 4fz1"));
            Assert.That(HeadNames.Describe(new StatusHead { Kind = "stream", Name = "x" }), Is.EqualTo("stream x"));
        }

        [Test]
        public void OnlyATagHeadIsATag()
        {
            Assert.That(HeadNames.IsTag(new StatusHead { Kind = "tag", Name = "v1" }, "v1"), Is.True);
            Assert.That(HeadNames.IsTag(new StatusHead { Name = "v1" }, "v1"), Is.True);
            Assert.That(HeadNames.IsTag(new StatusHead { Kind = "tag", Name = "v1" }, "v2"), Is.False);
            Assert.That(HeadNames.IsTag(new StatusHead { Kind = "commit", Name = "v1" }, "v1"), Is.False);
            Assert.That(HeadNames.IsTag(null, "v1"), Is.False);
        }

        [Test]
        public void DescribesTheCheckout()
        {
            var cache = new StatusCache();
            Assert.That(HeadNames.Describe(cache), Is.Null);
            cache.Apply(new StatusResponse { Branch = "main" });
            Assert.That(HeadNames.Describe(cache), Is.EqualTo("main"));
            cache.Apply(new StatusResponse { Branch = "main", Head = new StatusHead { Kind = "commit", Name = "c9" } });
            Assert.That(HeadNames.Describe(cache), Is.EqualTo("commit c9"));
        }
    }

    [TestFixture]
    public class DetachedHeadTests
    {
        FakeDaemon fake;
        NipaSession session;
        string root;

        [SetUp]
        public void SetUp()
        {
            fake = new FakeDaemon();
            root = Path.Combine(Path.GetFullPath(Path.GetTempPath()), "nipa-head-" + Guid.NewGuid().ToString("N"));
            Directory.CreateDirectory(Path.Combine(root, "Assets"));
            session = new NipaSession(new DaemonClient(fake.Endpoint()), new ProjectPaths(root, root));
            fake.On("ProxyBranchCreate", "{\"response\":{\"branch\":{\"name\":\"new\"}}}");
            fake.On("ProxyCommitLog", "{}");
            fake.On("ResolveConflict", "{\"branch\":\"main\"}");
        }

        [TearDown]
        public void TearDown()
        {
            session.Dispose();
            fake.Dispose();
            Directory.Delete(root, true);
        }

        async Task Head(string kind, string name)
        {
            fake.On("Status", "{\"branch\":\"main\",\"head\":{\"kind\":\"" + kind + "\",\"name\":\"" + name + "\"}}");
            await session.RefreshAsync();
        }

        [Test]
        public async Task CommitHeadBranchesAndLogsFromTheCommit()
        {
            await Head("commit", "4fz1k9q2ab");
            await session.CreateBranchAsync("new");
            Assert.That(fake.Requests.Last().Body, Does.Contain("\"from_commit_id\":\"4fz1k9q2ab\"").And.Not.Contain("from_branch"));
            await session.HistoryAsync(null);
            Assert.That(fake.Requests.Last().Body, Does.Contain("\"start_commit_id\":\"4fz1k9q2ab\""));
            Assert.That(fake.Requests.Any(r => r.Method == "ProxyTagList"), Is.False);
            await session.HistoryPageAsync(null, "older");
            Assert.That(fake.Requests.Last().Body, Does.Contain("\"start_commit_id\":\"older\""));
        }

        [Test]
        public async Task HeadWithoutAKindIsATag()
        {
            fake.On("ProxyTagList", "{\"response\":{\"tags\":[{\"name\":\"v1\",\"commit_id\":\"c1\"}]}}");
            await Head("", "v1");
            await session.CreateBranchAsync("new");
            Assert.That(fake.Requests.Last().Body, Does.Contain("\"from_commit_id\":\"c1\""));
            fake.On("ProxyTagList", "{}");
            Assert.That(Assert.ThrowsAsync<DaemonException>(() => session.CreateBranchAsync("x")).Code, Is.EqualTo(404));
        }

        [TestCase("stream", "x")]
        [TestCase("commit", "")]
        public async Task UnknownHeadFailsInsteadOfUsingTheBranch(string kind, string name)
        {
            await Head(kind, name);
            var ex = Assert.ThrowsAsync<InvalidOperationException>(() => session.CreateBranchAsync("new"));
            Assert.That(ex.Message, Does.Contain("detached at " + kind).And.Contain("Switch to a branch"));
            Assert.ThrowsAsync<InvalidOperationException>(() => session.HistoryAsync(null));
            Assert.That(fake.Requests.Any(r => r.Method != "Status"), Is.False);
        }

        string Write(string text)
        {
            File.WriteAllText(Path.Combine(root, "Assets", "a.prefab"), text);
            return "Assets/a.prefab";
        }

        int Resolves => fake.Requests.Count(r => r.Method == "ResolveConflict");

        [Test]
        public async Task ResolveWorkingKeepsAFixedFile()
        {
            var path = Write("a: 1\n=======\nb: 2\n<<<<<<<<< not a marker\n");
            Assert.That(await session.ResolveWorkingAsync(path, false), Is.EqualTo(WorkingState.Ready));
            Assert.That(fake.Requests.Last().Body, Does.Contain("\"path\":\"Assets/a.prefab\"").And.Contain("\"choice\":\"working\"").And.Not.Contain("\"content\""));
        }

        [TestCase("a\n<<<<<<< ours\nb\n")]
        [TestCase("a\r\n>>>>>>> theirs\r\n")]
        [TestCase("<<<<<<<")]
        public async Task ResolveWorkingRefusesMarkersInText(string text)
        {
            var path = Write(text);
            Assert.That(await session.ResolveWorkingAsync(path, false), Is.EqualTo(WorkingState.Markers));
            Assert.That(Resolves, Is.EqualTo(0));
            Assert.That(await session.ResolveWorkingAsync(path, true), Is.EqualTo(WorkingState.Ready), "binary content is not scanned");
            Assert.That(Resolves, Is.EqualTo(1));
        }

        [Test]
        public async Task ResolveWorkingAsksBeforeResolvingAMissingFile()
        {
            Assert.That(await session.ResolveWorkingAsync("Assets/gone.png", true), Is.EqualTo(WorkingState.Missing));
            Assert.That(Resolves, Is.EqualTo(0));
            Assert.That(await session.ResolveWorkingAsync("Assets/gone.png", true, true), Is.EqualTo(WorkingState.Missing));
            Assert.That(Resolves, Is.EqualTo(1));
        }

        [Test]
        public void ResolveWorkingReportsTheDaemonsRefusal()
        {
            fake.On("ResolveConflict", new Reply { Status = 400, Body = "{\"message\":\"has no conflict to resolve\"}" });
            var path = Write("ok\n");
            Assert.ThrowsAsync<DaemonException>(() => session.ResolveWorkingAsync(path, false));
        }

        [Test]
        public async Task SyncResultsCarryExternals()
        {
            fake.On("Status", "{\"branch\":\"main\"}");
            var line = "{\"result\":{\"sync\":{\"branch\":\"main\",\"commit_id\":\"c1\",\"externals\":{\"results\":["
                + "{\"path\":\"lib\",\"action\":\"failed\",\"commit\":\"\",\"detail\":\"\",\"error\":\"no permission\",\"message\":\"\"},"
                + "{\"path\":\"ui\",\"action\":\"updated\",\"commit\":\"c2\",\"detail\":\"\",\"error\":\"\",\"message\":\"\"}],"
                + "\"warnings\":[\"local changes kept\"],\"failed\":1,\"error\":\"1 external not synced: lib: no permission\"}},\"skipped\":[]}}";
            fake.On("Update", new Reply { Lines = new[] { line } });
            fake.On("Switch", new Reply { Lines = new[] { line } });
            foreach (var result in new[] { await session.UpdateAsync(null), await session.SwitchAsync("main", null, null) })
            {
                var notice = OpSummary.Externals(result);
                Assert.That(notice.Warning, Is.EqualTo("1 external(s) not synced:\n• lib: no permission"));
                Assert.That(notice.Log, Is.EqualTo(new[] { "local changes kept", "1 external not synced: lib: no permission", "lib: no permission" }));
            }
        }
    }

    [TestFixture]
    public class ExternalsNoticeTests
    {
        static OpResult Result(ExternalsOutcome outcome) => new OpResult { Sync = new SyncResult { Externals = outcome } };

        [Test]
        public void NothingToReport()
        {
            Assert.That(OpSummary.Externals(null), Is.Null);
            Assert.That(OpSummary.Externals(new OpResult()), Is.Null);
            Assert.That(OpSummary.Externals(Result(null)), Is.Null);
            var ok = OpSummary.Externals(Result(new ExternalsOutcome { Results = new List<ExternalResult> { new ExternalResult { Path = "a", Error = "" } } }));
            Assert.That(ok.Warning, Is.Null);
            Assert.That(ok.Log, Is.Empty);
        }

        [Test]
        public void WarningsAloneAreOnlyLogged()
        {
            var n = OpSummary.Externals(Result(new ExternalsOutcome { Warnings = new List<string> { "w" }, Error = "" }));
            Assert.That(n.Warning, Is.Null);
            Assert.That(n.Log, Is.EqualTo(new[] { "w" }));
        }

        [Test]
        public void AStepThatCouldNotRunShowsItsError()
        {
            var n = OpSummary.Externals(Result(new ExternalsOutcome { Error = "bad .nipaexternals" }));
            Assert.That(n.Warning, Is.EqualTo("The externals were not synced:\nbad .nipaexternals"));
            Assert.That(n.Log, Is.EqualTo(new[] { "bad .nipaexternals" }));
            Assert.That(OpSummary.Externals(Result(new ExternalsOutcome { Failed = 2 })).Warning, Does.Contain("2 failed"));
        }

        [Test]
        public void LongListsAreCutInTheDialogOnly()
        {
            var many = Enumerable.Range(0, 25).Select(i => new ExternalResult { Path = "e" + i, Error = "x" }).ToList();
            var n = OpSummary.Externals(Result(new ExternalsOutcome { Results = many, Failed = 25 }));
            Assert.That(n.Warning, Does.Contain("e19: x").And.Not.Contain("e20: x").And.Contain("and 5 more"));
            Assert.That(n.Log.Count, Is.EqualTo(25));
        }
    }
}
