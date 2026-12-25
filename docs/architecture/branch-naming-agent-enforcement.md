# Agent branch-name enforcement

## Purpose

The branch naming policy must be applied before an agent asks GitHub or Git to create a branch. A PR check or a GitHub `create` event happens after a ref exists and cannot prevent the original create request.

## One policy, three layers

- `docs/branch-naming-policy.md` defines the canonical format.
- `.agents/skills/branch-naming/SKILL.md` teaches the agent how to choose the right name from the linked Issue and how to resume an existing claim.
- `scripts/check_branch_name.py` is the canonical syntax validator. `scripts/agent_branch_name_hook.py` adapts its result to supported host pre-tool events; it does not define another regex.

## Installed host adapters

| Host | Installed configuration | Coverage and trust boundary |
|---|---|---|
| OpenAI Codex CLI / local IDE integration | `.codex/hooks.json` | `PreToolUse` checks supported tool calls, including MCP calls and Bash. Project hooks load only for a trusted project; users must review/trust the hook definition. |
| GitHub Copilot CLI and Copilot cloud agent | `.github/hooks/branch-name-enforcement.json` | `preToolUse` checks tool calls in the local CLI and the cloud agent sandbox. |
| Claude Code / ChatGPT hosted connector | Not installed automatically | Claude requires a native `.claude/skills/` installation and managed settings; ChatGPT hosted GitHub tools do not execute repository-local command hooks. |

The hook examines actual tool arguments for recognized branch/ref creation tools and common Git branch-creation/push commands. It blocks a recognized create operation when its name is invalid or cannot be extracted safely. Unrelated tools are left untouched.

## Important limitations

- These are agent-host controls, not GitHub server-side rules. They do not intercept every possible execution path or a user who deliberately disables/untrusts hooks.
- ChatGPT hosted conversations using connected GitHub tools do not automatically execute repository-local command hooks. Managed cloud MCP hooks require a supported managed Work/Codex configuration; personal hosted sessions do not gain local command execution merely because these files are present.
- Codex project hooks require the project layer to be trusted and the hook definition to be reviewed. Copilot hooks run only on supported CLI/cloud-agent surfaces and follow their repository trust settings.
- The hook validates branch-name syntax. The Skill and existing PR policy check remain responsible for ensuring the prefix matches the linked Issue title and that the Issue is real/open.
- If a host does not load a pre-tool hook, the agent must still follow the Skill and validate the exact name before using the GitHub connector. Do not report that a hook ran when it did not.
- The GitHub `create`-event workflow is only a last-resort post-create detector/cleanup mechanism for bypass paths. It is not immediate, atomic, or the primary enforcement mechanism.

## Denial and recovery

A denial includes the invalid name, the canonical format, allowed types, and the instruction to derive the type from the Issue title. The agent must choose a corrected name and retry the same intended operation. It must not repeat the invalid call, bypass the hook through another transport, delete a branch as a substitute for correction, or create a recovery branch merely to evade a naming conflict.
