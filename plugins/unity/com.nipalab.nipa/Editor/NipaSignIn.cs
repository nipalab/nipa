using System;
using System.IO;
using System.Threading.Tasks;
using Nipa.Editor.Core.Session;
using UnityEditor;
using UnityEngine;

namespace Nipa.Editor
{
    // Unity serializes the private fields of an open window across a domain
    // reload, so everything typed here is NonSerialized, and secrets are
    // dropped as soon as they are sent.
    internal sealed class NipaSignIn : EditorWindow
    {
        static readonly string[] Methods = { "Email and password", "SSH key" };

        [NonSerialized] SignInFlow flow = new SignInFlow();
        [NonSerialized] string email = string.Empty;
        [NonSerialized] string password = string.Empty;
        [NonSerialized] string code = string.Empty;
        [NonSerialized] string keyPath = string.Empty;
        [NonSerialized] string passphrase = string.Empty;
        [NonSerialized] string resumeTitle;
        [NonSerialized] Action resume;
        [NonSerialized] NipaSession resumeSession;
        // What the flow said last, copied on the main thread: it changes in the background.
        [NonSerialized] SignInStep step;
        [NonSerialized] string error;
        [NonSerialized] bool busy;
        [NonSerialized] bool prefilled;
        int method;

        // Opens the one sign-in window. resume runs once after a successful
        // sign-in, as long as the same clone is still connected.
        public static void Open(string resumeTitle = null, Action resume = null)
        {
            if (UnityEngine.Application.isBatchMode)
            {
                Debug.LogWarning("[Nipa] " + (resumeTitle ?? "Nipa") + ": not signed in. Run nipa login first.");
                return;
            }
            var w = GetWindow<NipaSignIn>(true, "Nipa: Sign in", true);
            w.minSize = new Vector2(380, 220);
            if (resume != null)
            {
                w.resumeTitle = resumeTitle;
                w.resume = resume;
                w.resumeSession = NipaHost.Session;
            }
            w.Repaint();
        }

        void OnEnable()
        {
            NipaHost.Changed += Repaint;
        }

        void OnDisable()
        {
            NipaHost.Changed -= Repaint;
            ClearSecrets();
            flow.Restart();
            resume = null;
            resumeTitle = null;
            resumeSession = null;
        }

        void ClearSecrets()
        {
            password = string.Empty;
            code = string.Empty;
            passphrase = string.Empty;
        }

        void OnGUI()
        {
            var session = NipaHost.Session;
            if (session == null)
            {
                EditorGUILayout.HelpBox(NipaHost.Connecting ? "Connecting to the nipa daemon..." : "Not connected to the nipa daemon.", MessageType.Info);
                return;
            }
            if (!prefilled && session.Account != null)
            {
                prefilled = true;
                if (email.Length == 0)
                    email = session.Account.Email ?? string.Empty;
            }
            var e = Event.current;
            var submit = !busy && e.type == EventType.KeyDown && (e.keyCode == KeyCode.Return || e.keyCode == KeyCode.KeypadEnter);
            EditorGUILayout.LabelField("Server", session.Server ?? "?");
            EditorGUILayout.HelpBox(session.AccountText, session.SignInRequired ? MessageType.Warning : MessageType.None);
            if (resume != null)
                EditorGUILayout.HelpBox("\"" + resumeTitle + "\" runs again after you sign in. Close this window to drop it.", MessageType.None);
            using (new EditorGUI.DisabledScope(busy))
            {
                if (step == SignInStep.Code)
                    DrawCode(session, submit);
                else
                    DrawCredentials(session, submit);
            }
            if (busy)
                EditorGUILayout.HelpBox("Signing in...", MessageType.None);
            else if (error != null)
                EditorGUILayout.HelpBox(error, MessageType.Error);
        }

        void DrawCredentials(NipaSession session, bool submit)
        {
            var next = GUILayout.Toolbar(method, Methods);
            if (next != method)
            {
                method = next;
                StartOver();
            }
            if (method == 0)
            {
                email = EditorGUILayout.TextField("Email", email);
                password = EditorGUILayout.PasswordField("Password", password);
                if (GUILayout.Button("Sign in") || submit)
                {
                    string user = email, secret = password;
                    Send(session, () => flow.PasswordAsync(session, user, secret));
                }
                return;
            }
            email = EditorGUILayout.TextField(new GUIContent("Email", "Optional: the account that must own the key"), email);
            using (new EditorGUILayout.HorizontalScope())
            {
                keyPath = EditorGUILayout.TextField(new GUIContent("Key file", "Optional: empty tries the configured key, the SSH agent and ~/.ssh"), keyPath);
                if (GUILayout.Button("Browse...", GUILayout.Width(72)))
                {
                    var picked = EditorUtility.OpenFilePanel("Private SSH key", Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), ".ssh"), string.Empty);
                    if (!string.IsNullOrEmpty(picked))
                    {
                        keyPath = picked;
                        GUI.FocusControl(null);
                    }
                    GUIUtility.ExitGUI();
                }
            }
            passphrase = EditorGUILayout.PasswordField(new GUIContent("Passphrase", "Optional: unlocks the key file"), passphrase);
            if (GUILayout.Button("Sign in with SSH key") || submit)
            {
                string user = email, key = keyPath, secret = passphrase;
                Send(session, () => flow.SshAsync(session, user, key, secret));
            }
        }

        void DrawCode(NipaSession session, bool submit)
        {
            EditorGUILayout.LabelField("This account uses two-factor authentication.", EditorStyles.wordWrappedLabel);
            code = EditorGUILayout.TextField(new GUIContent("Code", "From your authenticator app, or a recovery code"), code);
            using (new EditorGUILayout.HorizontalScope())
            {
                if (GUILayout.Button("Start over"))
                    StartOver();
                if (GUILayout.Button("Verify") || submit)
                {
                    var value = code;
                    Send(session, () => flow.CodeAsync(session, value));
                }
            }
        }

        // Both change which controls are drawn, so the current GUI event ends here.
        void StartOver()
        {
            ClearSecrets();
            flow.Restart();
            step = flow.Step;
            error = null;
            GUI.FocusControl(null);
            GUIUtility.ExitGUI();
        }

        void Send(NipaSession session, Func<Task<bool>> call)
        {
            busy = true;
            ClearSecrets();
            GUI.FocusControl(null);
            Task.Run(async () =>
            {
                var ok = await call().ConfigureAwait(false);
                MainThread.Post(() => Finish(session, ok));
            });
            GUIUtility.ExitGUI();
        }

        void Finish(NipaSession session, bool ok)
        {
            if (ok && ReferenceEquals(session, NipaHost.Session))
                NipaHost.SignedIn();
            // Closed while the request was running: nothing is resumed.
            if (this == null)
                return;
            busy = false;
            step = flow.Step;
            error = flow.Error;
            if (!ok)
            {
                Repaint();
                return;
            }
            var next = ReferenceEquals(resumeSession, NipaHost.Session) ? resume : null;
            Close();
            next?.Invoke();
        }
    }
}
