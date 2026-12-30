# Managing virtual models

With `metorial-admin virtual-models`, you can review routing changes in Git, check them
against a live AI Gateway instance and deploy them from your terminal or CI.

- **Already have live models?** [Export them and commit the snapshot](../README.md#routing-rules-in-git)
  before editing.
- **Starting with an empty instance?** Save the [example below](#cost-and-quality) as
  `routing/production/assistant.yaml`, choose models you can access and commit the file.
  Run `check`, then `apply --dry-run` and `apply` without `--base` the first time.

## Files and targets

Keep one folder per instance. Put each model directly in that folder, using its slug as the
filename. For example, `slug: assistant` belongs in `assistant.yaml`. Use lowercase `.yaml`
and avoid names that differ only by case. If `Assistant.YAML` blocks an export, rename it
or move it outside the folder.

The gateway uses the first matching rule, or `definition.default` if no rule matches.
Choose catalog or custom models as targets. If a new virtual model would take the name
of a target in another route, choose a different slug or update the target in the same
deployment to include its provider, such as `openai/gpt-4o-mini`.

Keep credentials out of Git. Use a rule's `description` for notes you want to keep.
Export preserves identical files but drops YAML comments when it rewrites a file.

## Cost and quality

This example picks the cheapest eligible model. It allows an estimated $0.015 per attempt
and $0.025 for the entire request, including retries. Replace the targets with models
available in your instance.

```yaml
slug: assistant
name: Assistant
definition:
  max_estimated_request_cost_usd: 0.025
  rules: []
  default:
    models:
      - model: openai/gpt-4o-mini
      - model: anthropic/claude-sonnet-4
    overrides:
      max_output_tokens: 512
    optimization:
      priority: lowest_cost
      max_estimated_cost_usd: 0.015
```

You can set `overrides` and `optimization` on any rule or on the default route.

- **Choose a model.** The default priority is `weighted`. With `lowest_cost` or
  `highest_quality`, weights break ties.
- **Limit each attempt.** `max_estimated_cost_usd` caps the estimate for one attempt.
  Both this limit and `lowest_cost` exclude models without an estimate. Estimates need text
  pricing and a positive output token limit from the request or `overrides.max_output_tokens`.
  Requests with images, audio or files have no estimate.
- **Limit the whole request.** `definition.max_estimated_request_cost_usd` covers the gateway
  fee, decision calls, generation attempts, fallbacks and safeguard reviews. The gateway skips
  attempts with no estimate or an estimate above the remaining budget. Actual charges can differ.
- **Filter by quality.** `min_quality` accepts an integer from 0 to 100. Both this setting
  and `highest_quality` require a current score from an approved comparison.

Use finite, nonnegative USD amounts for both cost limits. Zero allows only a zero estimate.
Remove a setting by deleting the field. Blank values, `null` and `~` are invalid.

If no model qualifies, the request fails. An active cost or quality policy disables
stickiness and response caching for this virtual model.

### Enabling quality filters

New and recreated virtual models have no scores. Start without quality filters so the
route can serve requests while you compare models.

1. Apply the route without `min_quality` or `priority: highest_quality`. Record the deployed
   commit as `LAST_APPLIED`.
2. In the dashboard, add your intended quality settings to an **unpublished draft**.
   Keep the route condition, models and overrides the same.
3. Open **Compare Models** for the draft route. Before starting a paid run, check that the
   form shows passing requirements and says approval saves the results and a suite key.
   Otherwise, check the draft first. You could pay for a run you cannot approve.
4. Include every target that needs a score, including fallbacks. Run and grade the cases,
   select **Approve Comparison** and leave the draft unpublished.
5. Commit the same quality settings in Git. Run `check` and `apply` with the commit from
   step 1 as `--base`. Refresh the comparison before the scores expire.

If you change parameter overrides, the comparison still runs the baseline model with its
live settings. Its score won't qualify it under different overrides. If it's the only
target, keep its current overrides or add another eligible model before paying for a run.

## Recover a deployment

Run one deployment at a time per instance. Set `LAST_APPLIED` to the last commit you
successfully deployed to that instance. Keep that commit available in your checkout.

| Exit code | What to do                                                                               |
| --------- | ---------------------------------------------------------------------------------------- |
| `0`       | The command succeeded. Update `LAST_APPLIED` only after a real deployment.               |
| `1`       | Fix the reported file or operation error and retry.                                      |
| `2`       | Complete the required comparison in an unpublished draft, approve it and retry from Git. |
| `3`       | Review the conflict with the live model or the last deployed commit before applying.     |

If a save fails, earlier saves stay live. The CLI updates existing models before creating
new ones. Keep the same files and base commit, fix the problem and rerun `check`, then
`apply`. The CLI skips models that already match.

If a deleted model's slug triggers a comparison, use a fresh slug or restore the original
targets without quality filters first. Then [compare the proposed changes](#enabling-quality-filters).

### Resolve a conflict

Check the instance, folder and commit. A blank `--base` is invalid. If that folder had no
model files at the specified commit, the CLI blocks new models too. This can happen after
renaming a folder.

Export the live model into a separate folder so you can compare it with your edits.

```bash
metorial-admin virtual-models export routing/review assistant
git diff --no-index routing/review/assistant.yaml routing/production/assistant.yaml
```

Merge the changes you want to keep. To confirm that you intend to replace or recreate
`assistant`, preview the result first.

```bash
metorial-admin virtual-models apply routing/production --base "$LAST_APPLIED" --overwrite assistant --dry-run
```

After reviewing **all** proposed changes, repeat the command without `--dry-run`.
`--overwrite` confirms only the named conflict. The CLI still applies the full folder
and enforces required comparisons.

## Roll back

Restore the previous files in a new commit and apply it against the last deployed commit.
Removing a file leaves the model live. Delete unwanted models in the dashboard.

If the rollback exits with code 2, compare the earlier version with the live version
and approve it, or ask a gateway administrator to restore it in the dashboard.
**Restore Without Comparison** requires a reason and is unavailable if a test suite is
pinned or required quality scores are missing. After a dashboard restore, export the
live files and update Git before recording a new deployment commit.

## Upgrade a self-hosted instance

If `check` says your server doesn't support a change, ask your administrator to finish
upgrading the gateway first and the API second. Then update `metorial-admin` and rerun
`check`. The CLI checks both the live route and your file, even when removing a setting.

| Change                                                 | What the server needs to support                 |
| ------------------------------------------------------ | ------------------------------------------------ |
| Edit a name or description                             | Detect simultaneous edits to those fields.       |
| Add, change or remove `optimization`                   | Cost and quality optimization.                   |
| Add, change or remove `max_estimated_request_cost_usd` | Both optimization and whole-request cost limits. |

On older servers, you may still be able to change routing rules. If the CLI warns that
someone could edit the model during a save, pause dashboard edits until deployment finishes.
Older servers may also report a missing comparison only when you run `apply`.

## Move to another instance

An export contains only current virtual model definitions. Save any history, comparison
results, settings and logs you want to keep separately. Set up connections and custom
models on the destination, update `definition.decision.connection_id` and target names,
then select the new API host, instance and credentials. Run `check` and `apply --dry-run`
before applying. Recreate comparisons and verify routing before switching clients.

## Check routing files in GitHub Actions

Use a trusted Linux x64 job with full Git history (`fetch-depth: 0`). Set these GitHub
Actions variables for the instance you're checking.

| Variable               | Value                                                            |
| ---------------------- | ---------------------------------------------------------------- |
| `CLI_VERSION`          | A release with `virtual-models`, without the leading `v`         |
| `CLI_SHA256`           | The SHA-256 digest of that release's Linux x64 admin CLI archive |
| `METORIAL_API_HOST`    | Your Metorial API URL, including `/v1`                           |
| `METORIAL_INSTANCE_ID` | The instance to check                                            |
| `LAST_APPLIED`         | The commit last deployed to that instance                        |

Install the pinned CLI outside the checkout before signing in. Use a check account
with only `instance.ai_gateway:read`.

```yaml
- name: Install the pinned admin CLI
  working-directory: ${{ runner.temp }}
  env:
    VERSION: ${{ vars.CLI_VERSION }}
    SHA256: ${{ vars.CLI_SHA256 }}
  run: |
    archive="metorial-admin_${VERSION:?}_linux_amd64.tar.gz"
    curl -fsSL "https://cli.metorial.com/metorial-cli/v$VERSION/$archive" -o "$archive"
    printf '%s  %s\n' "${SHA256:?}" "$archive" | sha256sum --check
    tar -xzf "$archive" metorial-admin
```

After your sign-in step, pass its masked, short-lived `token` output only to the check step.
This example uses `sign-in` as the step ID. The CLI prefers `METORIAL_API_KEY` over
`METORIAL_TOKEN`, so clear any API key inherited from the runner.

```yaml
- name: Check routing files
  working-directory: ${{ runner.temp }}
  env:
    LAST_APPLIED: ${{ vars.LAST_APPLIED }}
    METORIAL_TOKEN: ${{ steps.sign-in.outputs.token }}
    METORIAL_API_HOST: ${{ vars.METORIAL_API_HOST }}
    METORIAL_INSTANCE_ID: ${{ vars.METORIAL_INSTANCE_ID }}
  run: |
    unset METORIAL_API_KEY
    : "${METORIAL_TOKEN:?}" "${METORIAL_API_HOST:?}" "${METORIAL_INSTANCE_ID:?}"
    "$RUNNER_TEMP/metorial-admin" virtual-models check "$GITHUB_WORKSPACE/routing/production" --base "$LAST_APPLIED"
```

Keep credentials out of untrusted workflows and scripts. Never process pull request
files with a token in [`pull_request_target`](https://docs.github.com/en/actions/reference/security/secure-use#mitigating-the-risks-of-untrusted-code-checkout).

For `apply`, use a separate account with both `instance.ai_gateway:read` and
`instance.ai_gateway:write`. Store its client secret in a [GitHub environment](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments)
restricted to the default branch with required reviewers. Only the approved deployment
job should exchange that secret for a short-lived token.
