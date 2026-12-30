package mcp

// instructions is sent to every client in the initialize result, so an agent
// knows the basics even without the nipa skill (plugins/agent/skills/nipa).
// Keep it short: clients put it in the model's context for the whole session.
const instructions = `Nipa is a centralized version control system for projects with large binary files. A folder with .nipa/config, here or in a parent folder, is a Nipa working copy; use these tools or the nipa CLI there, not git.

- Start with nipa_status, then nipa_describe_changes for a summary that also covers scenes, images, models and audio.
- A push is the commit: it uploads the staged files and creates the commit on the server. There are no local commits. Push only when the user asked for it.
- Paths are relative to the working copy root.
- Lock a tracked binary file before editing it and release the lock when done. If someone else holds it, stop and tell the user. Text files need no lock.
- Ask the user before discarding work: restore, force, and aborting a merge can lose changes.
- If a push fails because the branch has moved, update and push again.
- Tools that change something are listed only when enabled with nipa mcp --allow. If one is missing, use the nipa CLI only for a change the user asked for, or tell the user which command to run.
- These tools never prompt for a login. If one is needed, ask the user to run nipa login in a terminal.

The command "nipa skill show" prints the full guide.`
