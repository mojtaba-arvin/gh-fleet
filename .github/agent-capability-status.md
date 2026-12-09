# Gateway capability status

Target: `mojtaba-arvin/gh-fleet`
Default branch: `main`
Installed Gateway repository: `mojtaba-arvin/github-agent-gateway`
Pinned Gateway source: `f0a74d0aa000696c2f3c0ccd228e5e228f104890`
Installation mode: `INSTALL`

## Source qualification

- `GATEWAY_SOURCE_QUALIFIED`: VERIFIED for the pinned source revision. Exact commit checks include successful `Policy tests` and `PR gate` jobs in Gateway workflow run [48217264097](https://github.com/mojtaba-arvin/github-agent-gateway/actions/runs/48217264097).
- Canonical manifest: `templates/target-installation-manifest.json` at the pinned source revision.
- Task contract: exactly `inspect`, `test`, and `build`; target workflow permissions are `contents: read`; no secrets or privileged target-local workflows.

## Target installation state

- `GATEWAY_REF_PINNED`: PENDING PR merge.
- `TARGET_POLICY_PRESENT`: PENDING PR merge.
- `TARGET_WORKFLOW_PRESENT`: PENDING PR merge.
- `TARGET_TASK_SCRIPTS_PRESENT`: PENDING PR merge.
- `TARGET_ACTIONS_ENABLED`: VERIFIED; the current target HEAD has a successful CI run [48222378872](https://github.com/mojtaba-arvin/gh-fleet/actions/runs/48222378872).
- `TARGET_ISSUES_ENABLED`: VERIFIED; Issues are enabled.
- `END_TO_END_VERIFIED`: PENDING post-merge task-v1 smoke test.

## Central Gateway authorization

The target is public and the configured Gateway repository is public. Before each privileged operation, verify the live operation registry, trusted requester allowlist, App installation on this exact target, and operation-specific permissions. This installation does not itself prove those grants or any privileged operation's availability.

No Gateway App private key, JWT, installation token, PAT, or other credential is stored in this target repository.
