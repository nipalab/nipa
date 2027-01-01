using Nipa.Editor.Core.Daemon;

namespace Nipa.Editor.Core.Status
{
    // Names a detached checkout. A missing kind comes from an older clone and
    // means a tag; a commit's name is its id.
    public static class HeadNames
    {
        public const string Tag = "tag";
        public const string Commit = "commit";

        public static string Kind(StatusHead head)
        {
            if (head == null)
                return null;
            return string.IsNullOrEmpty(head.Kind) ? Tag : head.Kind;
        }

        public static bool IsTag(StatusHead head, string name)
        {
            return Kind(head) == Tag && head.Name == name;
        }

        public static string Describe(StatusHead head)
        {
            return head == null ? null : Kind(head) + " " + head.Name;
        }

        public static string Describe(StatusCache cache)
        {
            return Describe(cache?.Head) ?? cache?.Branch;
        }
    }
}
