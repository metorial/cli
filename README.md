# Metorial CLI

Metorial ships two command line tools:

- **`metorial`** — consumer / agent CLI for connecting your portal's integrations and calling MCP tools
- **`metorial-admin`** — generated admin CLI for Magnetar API resources, raw requests, and examples

Both are agent-first: they are meant to be used by developers and by agents.

## Install

### npm

```bash
npm install -g @metorial/cli
npm install -g @metorial/admin
```

### npx

```bash
npx @metorial/cli@latest
npx @metorial/admin@latest
```

### Bash installer

```bash
curl -fsSL https://cli.metorial.com/install.sh | bash
```

### Homebrew

```bash
brew install metorial/tap/metorial
brew install metorial/tap/metorial-admin
```

### Scoop

```powershell
scoop bucket add metorial https://github.com/metorial/scoop-bucket
scoop install metorial
scoop install metorial-admin
```

### Start from an example

```bash
npm create metorial@latest
npm create metorial@latest <identifier> [path]
```

`create-metorial` delegates to `metorial-admin example`.

## Consumer CLI (`metorial`)

`metorial` signs you in as a consumer of a Metorial portal. `metorial login` opens the browser, where you pick the portal to use. It then offers the same catalog and integrations as the portal itself.

```bash
metorial login
metorial whoami

# Browse the portal catalog and connect an integration
metorial catalog list
metorial catalog get <catalog-item-id>
metorial setup <catalog-item-id>
metorial request-access <catalog-item-id> --message "Need this for reporting"

# Use and manage your integrations
metorial list
metorial tools <integration-id>
metorial call <integration-id> <tool> -d '{"query":"..."}'
metorial update <integration-id> --name "Work GitHub"
metorial reconnect <catalog-item-id> <integration-id>
metorial remove <integration-id>

# Install into a local MCP client
metorial client list
metorial install codex <integration-id>
metorial tokens list
```

`setup` opens the portal's setup page in your browser, waits for you to finish, and then creates the integration. `reconnect` runs the same flow for an existing integration and keeps its endpoint URL. `install` creates a long-lived MCP token for the client, and `tokens revoke <token-id>` removes it.

Consumer logins are only available to users with a consumer profile on an active portal. Organization administration, `fetch`/`curl`, and `example` live in `metorial-admin`.

### Saved sign-ins

Profiles live in `~/.metorial/cli/config.json`, which Metorial Desktop shares: signing in with one signs in the other, and `metorial logout` also signs Desktop out of that account. On macOS and Windows the tokens are kept in the system keychain (service `com.metorial.credentials`, one item per profile) and the file only holds profile details. Elsewhere, or with `METORIAL_CREDENTIAL_STORAGE=file`, they stay in the file, readable only by you. Metorial Desktop honours the same `METORIAL_CREDENTIAL_STORAGE=file` setting for the shared file (its older `METORIAL_DESKTOP_CREDENTIALS=file` keeps working).

The first run of a CLI with keychain support moves existing tokens out of the file. Older CLI versions don't know about the keychain: they see those profiles as signed out and ask you to run `metorial login` again.

## Admin CLI (`metorial-admin`)

```bash
metorial-admin login
metorial-admin providers list
metorial-admin providers deployments list
metorial-admin sessions list
metorial-admin magic-mcp servers list
metorial-admin integrations setup
metorial-admin outposts credentials create <outpost-id> --name laptop
metorial-admin fetch /providers
metorial-admin example list
```

To regenerate the admin catalog and verify the virtual model schema against a running Magnetar API, run

```bash
make generate
go test ./internal/commands/virtualmodels
```

The generator reads `manifest/admin.yaml` and writes `internal/generated/admin/catalog.go`. It also records the API's virtual model fields in `internal/commands/virtualmodels/testdata/definition-fields.txt`. The test checks those fields against the CLI's JSON and YAML names.

### Sandbox shells and files

`sandbox machines shell` and `sandbox machines files` are hand-written and connect directly to a running sandbox machine.

```bash
# Interactive login shell (like ssh); dropped connections resume automatically
metorial-admin sandbox machines shell <machine-id>

# Run one command; stdout/stderr stay separate and the exit code is passed through
metorial-admin sandbox machines shell <machine-id> -- ls -la /workspace
metorial-admin sandbox machines shell <machine-id> --cwd /workspace -e DEBUG=1 -- npm test

# Browse and transfer files (remote paths are absolute)
metorial-admin sandbox machines files ls <machine-id> /workspace
metorial-admin sandbox machines files cat <machine-id> /etc/os-release
metorial-admin sandbox machines files download <machine-id> /workspace/report.pdf
metorial-admin sandbox machines files download <machine-id> /workspace ./backup -r
metorial-admin sandbox machines files upload <machine-id> ./app /workspace -r
echo hello | metorial-admin sandbox machines files upload <machine-id> - /tmp/hello.txt
metorial-admin sandbox machines files rm <machine-id> /workspace/tmp -r
```

### Uploading files

`files upload` uploads a local file to Metorial. Directories are zipped automatically, with the directory's contents at the root of the archive.

```bash
metorial-admin files upload ./report.pdf
metorial-admin files upload ./logo.png --purpose organization_image
metorial-admin files upload ./build-context --purpose sandbox_image_build_context
```

### Routing rules in Git

Use one folder per AI Gateway instance and one `<slug>.yaml` file per virtual model. Select the instance with `--instance` or `METORIAL_INSTANCE_ID`. Export into an empty folder and commit the snapshot before editing. Export replaces files that differ from the live version.

```bash
metorial-admin virtual-models export routing/production
```

Set `LAST_APPLIED` to the commit last deployed to this instance. Start with the snapshot commit. Both `check` and `apply --dry-run` are read-only.

```bash
metorial-admin virtual-models check routing/production --base "$LAST_APPLIED"
metorial-admin virtual-models apply routing/production --base "$LAST_APPLIED" --dry-run
metorial-admin virtual-models apply routing/production --base "$LAST_APPLIED"
```

A blank `--base` is an error. If the folder had no model files at that commit, the CLI treats each proposed creation as a conflict. For a first deployment to an empty instance, omit the flag. After reviewing a conflict, use `apply --overwrite <slug>` only for the specific model you intend to replace or recreate. Required comparisons still apply.

Each save takes effect immediately. Advance `LAST_APPLIED` only after a successful deployment. Removing a file leaves the model live. The CLI exits with 0 on success, 1 for invalid input or a failed operation, 2 for a missing comparison, and 3 for a conflict with the live model or the Git baseline.

For a new virtual model, apply the route without quality filters first. Add the intended filters to an unpublished dashboard draft before opening **Compare Models**. Approve the comparison, then apply the same settings from Git. [Managing virtual models](docs/virtual-models.md#enabling-quality-filters) covers the steps to check before a paid run.

#### Checking routing files in GitHub Actions

Use a trusted job with full history (`fetch-depth: 0`). Install outside the checkout before signing in, since [npx can use local dependencies](https://docs.npmjs.com/cli/v11/commands/npm-exec/#description). Pin a release that includes `virtual-models` (`CLI_VERSION` without the leading `v`) and its Linux x64 archive digest (`CLI_SHA256`).

Use trusted variables for the API host, instance ID and last deployed commit. Have your `sign-in` step issue a short-lived, masked token with only `instance.ai_gateway:read`. Leave `METORIAL_API_KEY` unset because it takes precedence over `METORIAL_TOKEN`.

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

# Insert your trusted sign-in step here, with id: sign-in and output: token.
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

Never use [`pull_request_target`](https://docs.github.com/en/actions/reference/security/secure-use#mitigating-the-risks-of-untrusted-code-checkout) to process pull request files with a token. Keep untrusted workflows and scripts away from credentials.

Deploy reviewed commits with a separate account that also has `instance.ai_gateway:write`. Store its client secret only in a [GitHub environment](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments) restricted to the default branch with required reviewers. Only the approved deployment job should reference that environment and exchange the secret for a short-lived token for `apply`.

### Personal integrations

A signed-in member of a claimed organization can connect an existing integration
and use its Magic MCP tools as their own consumer:

```sh
metorial-admin integrations personal setup <integration-id>
metorial-admin integrations personal status <catalog-item-id> <setup-session-id>
metorial-admin integrations personal wait <catalog-item-id> <setup-session-id>
metorial-admin integrations personal finish <catalog-item-id> <setup-session-id>
metorial-admin integrations personal tools <server-id>
```

Setup opens the browser and returns the IDs for resuming. Finish deploys and
verifies the connection. The CLI uses its existing sign-in and keeps the
short-lived consumer credential in memory.


## Skills

Both CLIs can edit Metorial skills. `metorial` works with the skills you can access in your portal; `metorial-admin skills` works with every skill in the instance.

```bash
# Work on a skill as a local folder
metorial skills list
metorial skills pull release-notes ./release-notes
metorial skills status ./release-notes
metorial skills push ./release-notes            # --dry-run to preview, --force to overwrite remote changes

# Edit single files
metorial skills files ls release-notes
metorial skills files cat release-notes /SKILL.md
metorial skills files put release-notes /references/api.md -f ./api.md
metorial skills files rm release-notes /references/old.md
```

`pull`, `push` and `status` work the same way in both CLIs. For single files, `metorial-admin` has the generated `skills files list/get/put/delete/move/batch` commands instead of `ls/cat/put -f/rm`.

`pull` records the version of every file in `.metorial/skill.json`. Before each batch of up to 100 changes, `push` checks that none of the files it touches changed remotely, and every change also carries the recorded version as a precondition, so edits someone made in the dashboard in the meantime are not overwritten. Batches are not atomic: if the server rejects a change, the changes before it stay applied and are recorded locally, so `status` shows what is left. `push` never deletes `/SKILL.md`. Markdown files become collaboratively editable documents; other files are uploaded as-is.

These paths are never pushed or pulled: `.git`, `.metorial`, `.DS_Store`, `node_modules`, `.idea`, `.vscode`, `.env`, `.env.*`, `*.swp`, `*~` and `.metorial-*` temporary files. Add up to 30 more patterns to a `.metorialignore` file in the skill folder, one per line; a pattern without `/` matches any file or folder name, one with `/` (including a leading `/`, as in `/drafts`) is matched from the skill root, and a matching folder ignores everything under it (`path.Match` syntax, no `**` or negation; a trailing `/` is ignored). A file with more patterns makes `pull`, `push` and `status` fail until you trim it. `.metorialignore` itself is synced like any other file, so everyone who pulls the skill gets the same rules; you can create it in an empty folder before the first `pull`.

## Help

```bash
metorial --help
metorial-admin --help
metorial <command> --help
metorial-admin <command> --help
```

## Learn More

- [Metorial docs](https://metorial.com/docs)
- [Providers](https://metorial.com/docs/concepts-providers)
- [Server deployments](https://metorial.com/docs/concepts-server-deployments)
- [Sessions](https://metorial.com/docs/concepts-sessions)
- [Projects and organizations](https://metorial.com/docs/concepts-projects-organizations)

For a shorter install-first guide, see `cli.metorial.com/cli.md` in this repository or visit [cli.metorial.com](https://cli.metorial.com).
