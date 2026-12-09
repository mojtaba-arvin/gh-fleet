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

- `GATEWAY_REF_PINNED`: VERIFIED in `.github/agent-policy.json`.
- `TARGET_POLICY_PRESENT`: VERIFIED.
- `TARGET_WORKFLOW_PRESENT`: VERIFIED.
- `TARGET_TASK_SCRIPTS_PRESENT`: VERIFIED; all three scripts match their pinned source blobs.
- `TARGET_CAPABILITY_DOCUMENT_PRESENT`: VERIFIED; the capability document matches its pinned source blob.
- `TARGET_GATEWAY_LOCATOR_PRESENT`: VERIFIED; `.github/agent-gateway.json` points to `mojtaba-arvin/github-agent-gateway`.
- `TARGET_ACTIONS_ENABLED`: VERIFIED; the current target HEAD has a successful CI run [48222378872](https://github.com/mojtaba-arvin/gh-fleet/actions/runs/48222378872).
- `TARGET_ISSUES_ENABLED`: VERIFIED; Issues are enabled.
- `TARGET_WORKFLOW_RUN`: VERIFIED; task request `task-20261209-000081` ran as [workflow 48226201740](https://github.com/mojtaba-arvin/gh-fleet/actions/runs/48226201740).
- `END_TO_END_VERIFIED`: VERIFIED for the read-only task-v1 `inspect` path. Validation and execution jobs succeeded; execution checked out exact SHA `3849781416c9ed77baedeefe2e3e43464d60a3e2` and completed the repository-owned inspect script. The execution log confirms the task request ID and the runner's `contents: read` / `metadata: read` permissions.

## Central Gateway authorization

- Target visibility: public.
- Gateway visibility: public.
- Gateway trusted actor allowlist: actor ID `6056661` is present in the Gateway control-plane policy.
- **Gateway App installation and operation-specific permission grants on this exact target are not yet independently verified.** Verify them before the first privileged Issue Inbox request; do not infer them from task-v1 success.
- This installation does not prove that any privileged central API operation is available for this target. Check the live capability registry, App installation, and exact permissions for each requested operation.

No Gateway App private key, JWT, installation token, PAT, or other credential is stored in this target repository.
