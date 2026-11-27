# Code reaches remote Worktrees by git over SSH from the Local Machine

Code is pushed from the user's laptop straight to each Machine with git over the SSH connection sirb already holds, and Agent work is fetched back as a Result Branch (`sirb/<agent>`). We rejected going through GitHub (every Machine would need forge credentials, and uncommitted work needs a commit anyway) and whole-folder file sync (copies `node_modules`, collides between Agents, no reviewable result). Uncommitted changes travel as a temporary commit. Only an opt-in, per-Workspace list of Extra Files (e.g. `.env`) is copied, and Agent Profiles with it; both travel on the ssh stdin of the Machine Helper (ADR-0004), so no rsync is needed.

## Consequences

- The Local Machine must be reachable to start a remote Agent and to collect its Result Branch; Agents keep running while it is offline.
- Cloud Machines are only deleted after all their Result Branches have been fetched.
