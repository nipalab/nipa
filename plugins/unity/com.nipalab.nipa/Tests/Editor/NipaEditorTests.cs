using System.Linq;
using NUnit.Framework;
using UnityEditor;
using UnityEditor.VersionControl;
using UnityEngine;

namespace Nipa.Editor.Tests
{
    public class NipaEditorTests
    {
        [Test]
        public void ProviderIsRegistered()
        {
            var attrs = typeof(NipaVersionControl).GetCustomAttributes(typeof(VersionControlAttribute), false);
            Assert.That(attrs, Is.Not.Empty);
            Assert.That(typeof(VersionControlObject).IsAssignableFrom(typeof(NipaVersionControl)));
        }

        [Test]
        public void NotConnectedWithoutDaemon()
        {
            var vc = ScriptableObject.CreateInstance<NipaVersionControl>();
            try
            {
                Assert.That(vc.isConnected, Is.False);
                Assert.DoesNotThrow(vc.Refresh);
            }
            finally
            {
                Object.DestroyImmediate(vc);
            }
        }

        [Test]
        public void ExposesExtensions()
        {
            var vc = ScriptableObject.CreateInstance<NipaVersionControl>();
            try
            {
                Assert.That(vc.GetExtension<IIconOverlayExtension>(), Is.Not.Null);
                Assert.That(vc.GetExtension<IPopupMenuExtension>(), Is.Not.Null);
                Assert.That(vc.GetExtension<ISettingsInspectorExtension>(), Is.Not.Null);
            }
            finally
            {
                Object.DestroyImmediate(vc);
            }
        }

        [Test]
        public void MenusAreDisabledWithoutSession()
        {
            Assert.That(Menu.GetEnabled("Assets/Nipa/Stage"), Is.False);
            Assert.That(Menu.GetEnabled("Assets/Nipa/Restore"), Is.False);
            Assert.That(Menu.GetEnabled("Assets/Nipa/Refresh"), Is.False);
            Assert.That(Menu.GetEnabled("Assets/Nipa/Ask to Release..."), Is.False);
            Assert.That(Menu.GetEnabled("Assets/Nipa/Notify When Free"), Is.False);
            Assert.That(Menu.GetEnabled("Assets/Nipa/Compare with Last Pushed"), Is.False);
        }

        [Test]
        public void WindowOpens()
        {
            var w = EditorWindow.GetWindow<NipaWindow>();
            Assert.That(w, Is.Not.Null);
            w.Close();
        }

        [Test]
        public void WindowOpensOnShelvesTab()
        {
            NipaWindow.OpenTab(NipaWindow.ShelvesTab);
            var w = EditorWindow.GetWindow<NipaWindow>();
            Assert.That(w, Is.Not.Null);
            w.Close();
        }

        static System.Type EditorType(string name) => typeof(NipaWindow).Assembly.GetType("Nipa.Editor." + name);

        [Test]
        public void CompareWindowOpensWithoutSession()
        {
            var open = EditorType("NipaImageCompare").GetMethod("Open", System.Reflection.BindingFlags.Public | System.Reflection.BindingFlags.Static);
            open.Invoke(null, new object[] { "Assets/a.png", null, "Mine", new Nipa.Editor.Core.Daemon.BlobRef { Source = "working", Path = "Assets/a.png" }, "Theirs" });
            var w = Resources.FindObjectsOfTypeAll(EditorType("NipaImageCompare")).OfType<EditorWindow>().FirstOrDefault();
            Assert.That(w, Is.Not.Null);
            w.Close();
        }

        [Test]
        public void SignInWindowKeepsNothingTyped()
        {
            var type = EditorType("NipaSignIn");
            var flags = System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Instance;
            foreach (var name in new[] { "email", "password", "code", "keyPath", "passphrase", "flow" })
                Assert.That(type.GetField(name, flags).IsNotSerialized, Is.True, name);
            var w = (EditorWindow)ScriptableObject.CreateInstance(type);
            type.GetField("password", flags).SetValue(w, "x");
            type.GetMethod("OnDisable", flags).Invoke(w, null);
            Assert.That(type.GetField("password", flags).GetValue(w), Is.Empty);
            Object.DestroyImmediate(w);
        }

        [Test]
        public void MaintenanceGateAllowsWithoutSession()
        {
            var host = EditorType("NipaHost");
            Assert.That(host.GetProperty("Maintenance").GetValue(null), Is.Null);
            Assert.That((bool)host.GetMethod("Allowed").Invoke(null, new object[] { "Push", false }), Is.True);
        }

        static object Call(string method, params object[] args)
        {
            var m = typeof(NipaAssetProcessor).GetMethods(System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Static)
                .FirstOrDefault(x => x.Name == method && x.GetParameters().Length == args.Length);
            Assert.That(m, Is.Not.Null, method);
            return m.Invoke(null, args);
        }

        // Unity looks the callbacks up like this and drops one that is overloaded
        // or has other parameters.
        [TestCase("IsOpenForEdit", typeof(string), typeof(string))]
        [TestCase("MakeEditable", typeof(string[]), typeof(string), typeof(System.Collections.Generic.List<string>))]
        [TestCase("CanOpenForEdit", typeof(string[]), typeof(System.Collections.Generic.List<string>), typeof(StatusQueryOptions))]
        public void UnityFindsAssetProcessorCallback(string method, params System.Type[] parameters)
        {
            var m = typeof(NipaAssetProcessor).GetMethod(method, System.Reflection.BindingFlags.NonPublic | System.Reflection.BindingFlags.Public | System.Reflection.BindingFlags.Static);
            Assert.That(m, Is.Not.Null);
            Assert.That(m.ReturnType, Is.EqualTo(typeof(bool)));
            Assert.That(m.GetParameters().Select(p => p.ParameterType.IsByRef ? p.ParameterType.GetElementType() : p.ParameterType), Is.EqualTo(parameters));
        }

        [Test]
        public void AssetProcessorAllowsEverythingWithoutSession()
        {
            var args = new object[] { "Assets/a.prefab", null };
            Assert.That((bool)Call("IsOpenForEdit", args), Is.True);
            var notEditable = new System.Collections.Generic.List<string>();
            Assert.That((bool)Call("MakeEditable", new object[] { new[] { "Assets/a.prefab" }, "", notEditable }), Is.True);
            Assert.That((bool)Call("CanOpenForEdit", new object[] { new[] { "Assets/a.prefab" }, notEditable, StatusQueryOptions.UseCachedIfPossible }), Is.True);
            Assert.That(notEditable, Is.Empty);
            var paths = new[] { "Assets/a.prefab" };
            Assert.That((string[])Call("OnWillSaveAssets", new object[] { paths }), Is.EqualTo(paths));
            Assert.That(Call("OnWillMoveAsset", "Assets/a", "Assets/b"), Is.EqualTo(AssetMoveResult.DidNotMove));
            Assert.That(Call("OnWillDeleteAsset", "Assets/a", RemoveAssetOptions.MoveAssetToTrash), Is.EqualTo(AssetDeleteResult.DidNotDelete));
        }
    }
}
