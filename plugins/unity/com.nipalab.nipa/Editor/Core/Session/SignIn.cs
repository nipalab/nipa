using System;
using System.IO;
using System.Threading.Tasks;
using Nipa.Editor.Core.Daemon;

namespace Nipa.Editor.Core.Session
{
    public static class SignIn
    {
        // The daemon refuses a stale daemon.json token with the same code as a
        // missing server session; signing in does not help there.
        const string DaemonTokenMessage = "invalid daemon token";

        public const string Hint = "Sign in from Window > Nipa > Pending Changes.";

        public static bool IsRequired(Exception e)
        {
            if (e is AggregateException agg)
                e = agg.GetBaseException();
            return e is DaemonException d && d.Code == 401 && d.Message != DaemonTokenMessage;
        }

        // The scheme and host of a clone URL, as the account RPCs take it.
        public static string ServerOf(string repoUrl)
        {
            if (string.IsNullOrWhiteSpace(repoUrl))
                return null;
            var url = repoUrl.Trim();
            var cut = url.IndexOf("://", StringComparison.Ordinal);
            var start = cut >= 0 ? cut + 3 : 0;
            var slash = url.IndexOf('/', start);
            return slash >= 0 ? url.Substring(0, slash) : url;
        }

        public static string AccountText(string server, AccountStatusResponse account, bool required)
        {
            var host = !string.IsNullOrEmpty(account?.Host) ? account.Host : server ?? "the server";
            var stored = account?.SignedIn == true;
            if (required)
                return stored
                    ? "Your session on " + host + " expired or was rejected. Sign in again."
                    : "You are not signed in to " + host + ".";
            if (stored)
                return "Signed in to " + host + (string.IsNullOrEmpty(account.Email)
                    ? " with an SSH key (user " + account.UserId + ")"
                    : " as " + account.Email);
            return account == null ? "Server: " + host : "No stored session for " + host;
        }

        // The daemon reads the key itself: it does not expand ~ and has its own
        // working directory, so only a full path is safe to send.
        public static string KeyPath(string raw, string home)
        {
            var path = (raw ?? string.Empty).Trim();
            if (path.Length == 0)
                return string.Empty;
            if (path.StartsWith("~/", StringComparison.Ordinal) || path.StartsWith("~\\", StringComparison.Ordinal))
                path = Path.Combine(home, path.Substring(2));
            if (!Path.IsPathRooted(path))
                throw new ArgumentException("Use the full path of the SSH key file.");
            return path;
        }
    }

    public enum SignInStep
    {
        Credentials,
        Code,
    }

    // Drives one sign-in. It keeps the two-factor challenge between the steps
    // and never the password, passphrase or code. The methods return true once
    // the session exists; otherwise Error or Step says what comes next.
    public sealed class SignInFlow
    {
        public const int MaxCodes = 5;

        readonly Func<DateTime> now;
        string challenge;
        string email;
        DateTime expires;
        int rejected;

        public SignInStep Step => challenge == null ? SignInStep.Credentials : SignInStep.Code;
        public string Error { get; private set; }

        public SignInFlow(Func<DateTime> now = null)
        {
            this.now = now ?? (() => DateTime.UtcNow);
        }

        public void Restart(string error = null)
        {
            challenge = null;
            email = null;
            rejected = 0;
            Error = error;
        }

        public async Task<bool> PasswordAsync(NipaSession session, string user, string password)
        {
            Restart();
            user = (user ?? string.Empty).Trim();
            if (user.Length == 0 || string.IsNullOrEmpty(password))
                return Fail("Enter your email and password.");
            try
            {
                var res = await session.LoginAsync(user, password).ConfigureAwait(false);
                if (res?.MfaRequired != true)
                    return true;
                if (string.IsNullOrEmpty(res.MfaChallenge))
                    return Fail("This account uses two-factor authentication, which this nipa version cannot finish here. Run `nipa login` or sign in from Nipa Desktop.");
                email = user;
                expires = res.ExpiresIn > 0 ? now().AddSeconds(res.ExpiresIn) : DateTime.MaxValue;
                challenge = res.MfaChallenge;
                return false;
            }
            catch (Exception e)
            {
                return Fail(MaintenanceNotes.MessageOf(e));
            }
        }

        public async Task<bool> CodeAsync(NipaSession session, string code)
        {
            Error = null;
            code = (code ?? string.Empty).Trim();
            if (challenge == null)
                return Fail("Enter your email and password.");
            if (code.Length == 0)
                return Fail("Enter the code from your authenticator app, or a recovery code.");
            if (now() >= expires)
            {
                Restart("The time to enter a code ran out. Enter your password again.");
                return false;
            }
            try
            {
                await session.LoginCodeAsync(email, challenge, code).ConfigureAwait(false);
                Restart();
                return true;
            }
            catch (Exception e)
            {
                var text = MaintenanceNotes.MessageOf(e);
                // The server drops the challenge after the fifth wrong code.
                if (e is DaemonException d && d.Code == 400 && ++rejected >= MaxCodes)
                    Restart(text + ". Enter your password again.");
                else
                    Error = text;
                return false;
            }
        }

        public async Task<bool> SshAsync(NipaSession session, string user, string keyPath, string passphrase)
        {
            Restart();
            try
            {
                var key = SignIn.KeyPath(keyPath, Environment.GetFolderPath(Environment.SpecialFolder.UserProfile));
                if (key.Length == 0 && !string.IsNullOrEmpty(passphrase))
                    return Fail("A passphrase needs the path of its key.");
                await session.LoginSshAsync((user ?? string.Empty).Trim(), key, passphrase).ConfigureAwait(false);
                return true;
            }
            catch (Exception e)
            {
                return Fail(MaintenanceNotes.MessageOf(e));
            }
        }

        bool Fail(string error)
        {
            Error = error;
            return false;
        }
    }
}
