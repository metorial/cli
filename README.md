# Metorial CLI

Metorial ships two command line tools:

- **`metorial`** — consumer / agent CLI for connecting your portal's integrations and calling MCP tools
- **`metorial-admin`** — manage your organization, configure AI Gateway routing, and make API requests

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

### Sandbox shells and files

Open a shell on a running sandbox machine or transfer files between the machine and your computer.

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

Use `metorial-admin virtual-models` to review AI Gateway routing changes in Git before making them live.
Keep a separate folder for each instance.

In your Git repository, sign in and export the current routes to an empty folder. Replace
`YOUR_INSTANCE_ID` with your instance ID, or pass `--instance` to each command. Export can
overwrite local edits, so commit the snapshot before changing any files.

```bash
metorial-admin login
export METORIAL_INSTANCE_ID=YOUR_INSTANCE_ID
metorial-admin virtual-models export routing/production
git add routing/production
git commit -m "Save current production routes"
LAST_APPLIED=$(git rev-parse HEAD)
```

Edit a model's `<slug>.yaml` file and commit your changes. Both commands below preview the
changes without saving them. `--base` lets the CLI spot edits made in the dashboard since
your last deployment.

```bash
metorial-admin virtual-models check routing/production --base "$LAST_APPLIED"
metorial-admin virtual-models apply routing/production --base "$LAST_APPLIED" --dry-run
```

Once you've reviewed the changes, apply them from a clean checkout. Each save goes live
immediately. Record the new commit as `LAST_APPLIED` only if the whole deployment succeeds.

```bash
metorial-admin virtual-models apply routing/production --base "$LAST_APPLIED" &&
  LAST_APPLIED=$(git rev-parse HEAD)
```

For an empty instance, start with the [example YAML](docs/virtual-models.md#cost-and-quality)
and omit `--base` on the first deployment. Removing a file leaves the model live.

See [Managing virtual models](docs/virtual-models.md) for quality comparisons, conflicts,
rollbacks and a GitHub Actions example.

### Infrastructure as code

Describe your setup in `metorial.yaml` and make it real. You don't have to install anything else:

```yaml
version: 1

variables:
  github_client_secret: { secret: true } # read from METORIAL_VAR_github_client_secret

resources:
  portal:
    main: { name: Acme }

  consumer_group:
    engineering:
      portal_id: ${portal.main.id}
      name: Engineering

  provider_auth_credentials:
    github:
      provider_id: github
      auth_method: oauth
      client_id: Iv1.0123456789abcdef
      client_secret: ${var.github_client_secret}
      client_secret_version: 1 # raise it to send a new secret
      scopes: [repo, 'read:org']
```

```bash
metorial-admin iac plan
metorial-admin iac apply
metorial-admin iac destroy
metorial-admin iac synth --out main.tf.json # only translate, for your own pipeline
```

- `metorial.yml`, `metorial.json` and `metorial.config.ts` (with `@metorial/iac`) work too. `--file` names another config.
- Options for OpenTofu or Terraform go behind `--`, like `iac apply -- -auto-approve`. Paths in them count from
  `.metorial`, where it runs.
- It runs on OpenTofu or Terraform, 1.11 or newer: `tofu` if it is installed, otherwise `terraform`. Without either,
  the CLI downloads OpenTofu to `~/.metorial` and keeps using it. `METORIAL_IAC_BIN` names another one.
- The state is in `metorial.tfstate` next to the config. Don't commit it. `backend` keeps it somewhere else, such as
  `backend: { s3: { bucket: my-state, key: metorial.tfstate, region: us-east-1 } }`.
- Commit `.metorial/.terraform.lock.hcl`, so everybody uses the same provider version.
- To take over something that exists already, add its ID: `imports: { consumer_group.engineering: por_…/cog_… }`.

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

`pull`, `push` and `status` work the same way in both CLIs. For single files, `metorial-admin` has the `skills files list/get/put/delete/move/batch` commands instead of `ls/cat/put -f/rm`.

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

For a shorter installation guide, visit [cli.metorial.com](https://cli.metorial.com).
