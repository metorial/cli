# Managing virtual models

[Start with an export and a Git baseline](../README.md#routing-rules-in-git). Keep deployments to each instance separate and run one at a time.

## Files and targets

Use a regular file named after the slug, such as `assistant.yaml`, directly in the instance folder. Export stops before writing if a skipped name such as `Assistant.YAML` differs from an output name only in case. Use a rule’s `description` for notes. Export drops YAML comments when rewriting a file.

The first matching rule picks the models. The default route handles everything else. Targets must resolve to catalog or custom models. A new virtual model slug can hide a target used by another route. Choose a different slug or switch the affected route to a provider-qualified name in the same deployment.

## Cost and quality

Each rule and `definition.default` can set `overrides` and `optimization` alongside `models`. This example picks the cheapest eligible model and limits estimates to $0.015 per attempt and $0.025 for the whole request. Replace the targets with models available in your instance.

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

Set `definition.max_estimated_request_cost_usd` to a finite, nonnegative amount in USD. Zero allows only a zero estimate. The estimate includes any gateway fee, decision model calls, generation attempts, fallbacks and safeguard reviews. The gateway skips attempts that exceed the remaining amount or lack an estimate. Actual charges can differ.

To remove a cost limit or quality setting, omit the field. The CLI rejects blank values, `null` and `~` for these settings.

- `priority` defaults to `weighted`. The other priorities use weights to break ties.
- Either `lowest_cost` or `max_estimated_cost_usd` excludes models without an estimate. The estimate needs text pricing and a positive output token limit from the request or `overrides.max_output_tokens`. Requests with images, audio or files lack an estimate. The ceiling is a finite, nonnegative amount in USD per attempt.
- Either `highest_quality` or `min_quality` excludes models without a current score from an approved comparison. The minimum is an integer from 0 to 100.

If every candidate is excluded, the request fails. An active cost or quality policy disables stickiness and response caching for this virtual model.

### Enabling quality filters

A new or recreated virtual model starts without scores. If comparisons are optional, starting a run before adding the quality policy can incur charges without producing scores you can approve.

1. Apply the route from Git without `min_quality` or `priority: highest_quality`. Record this commit as `LAST_APPLIED`.
2. In the dashboard, add the intended quality settings to an **unpublished draft**. Keep the route condition, models and overrides the same.
3. Open **Compare Models** for the draft route. Before starting a paid run, check that the form shows the passing requirements and says approval saves the results and a suite key. If either is missing, return to the editor and check the draft.
4. Run and grade the cases, then select **Approve Comparison**. Leave the draft unpublished.
5. Add the same quality settings to Git. Run `check` and `apply` against the first deployment’s commit. Refresh the comparison before the scores expire.

If you later change parameter overrides, the baseline still runs with its live settings. Its score cannot qualify that model under different overrides. If it is the only target and needs a score, keep its current overrides or add an eligible alternative to the proposed route before paying for a comparison. Include every target that needs a score in the same comparison, including fallbacks.

## Recover a deployment

The CLI saves updates before creates. If a save fails, earlier saves stay live. Keep the same files and `LAST_APPLIED`, run `check`, fix the problem and retry. Matching models are skipped.

- **Exit 2.** Prepare an unpublished dashboard draft that matches the proposed route, including quality settings. Open **Compare Models**, complete and approve the required comparison, then retry from Git. Reusing a deleted model’s slug can require a comparison with its old targets. If that blocks creation, use a fresh slug or restore the original targets without quality filters first.
- **Exit 3.** Check the instance, base commit and folder path. Export into a separate folder and review live changes before merging them into Git or using `--overwrite`. A renamed folder can leave the baseline empty. Do a dry run with each reviewed `--overwrite <slug>` before applying.

## Roll back

Restore the previous files in a new commit and apply against the last deployed commit. Review any newly created models separately for deletion in the dashboard.

If rollback stops at exit 2, the earlier version needs a passing comparison against the live version. Complete that comparison and retry, or have a gateway administrator restore the version in the dashboard. When policy permits **Restore Without Comparison**, the administrator must enter a reason. A pinned test suite or missing required quality scores prevents that override. After a dashboard restore, export and reconcile the live state with Git before advancing the baseline.

## Upgrade a self-hosted instance

Finish upgrading all gateway replicas, then all API replicas, before deploying the new admin CLI. During a rolling upgrade, an older replica can miss a precondition that a newer replica accepted.

- Changing a name or description requires the server to report `supports_metadata_precondition`.
- If either the live or proposed definition includes `optimization`, the server must report `supports_optimization`.
- If either definition includes `max_estimated_request_cost_usd`, the server must report both `supports_optimization` and `supports_request_cost_limit`, even when removing the limit.
- Rules-only changes can still run on older servers. Without `current_version_id`, the CLI warns and reads the model again just before updating. An edit between that read and the save can still be lost. Without `model_changes`, a required comparison may surface only during `apply`.

## Move to another instance

An export contains current definitions only. Archive history, comparison evidence, settings and logs separately as needed. Keep credentials outside Git. On the destination, provision connections and custom models, update `decision.connection_id` and model names, and select the new host, instance and token. Run `check` and `apply --dry-run` before applying. Recreate comparisons and verify routing before switching clients.
