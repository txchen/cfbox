# cfbox

[![MITNC-1.0](https://img.shields.io/badge/license-MITNC--1.0-blue)](https://github.com/the-shop/mitnc)
[![declauded](https://raw.githubusercontent.com/delip/declauded/main/svg/declauded.svg)](https://github.com/delip/declauded)

Update one URL prefix of a Cloudflare Worker's Static Assets while keeping only that prefix's files on disk. A small JSON ledger holds the paths, hashes and sizes for the entire Worker.

**Use a dedicated Worker and one complete ledger per Worker.** Each deployment replaces the entire asset manifest and Worker script. Paths absent from the ledger and the current sync disappear from the deployment. Start with an empty Worker or reconstruct every prefix before switching to cfbox. Serialize deployments and keep the ledger outside the directories you publish.

## Build and authenticate

Build with Go 1.24 or later.

```sh
go build -o cfbox ./cmd/cfbox
```

Set `CLOUDFLARE_API_TOKEN` with access to edit Workers scripts, or sign in with the Cloudflare CLI. An API token always takes priority over OAuth credentials.

### Choose a profile and account

Use `cf auth login` for the default profile. To create a named profile and bind it to the current directory and its descendants, run these commands.

```sh
cf auth create publishing
cf auth activate publishing .
```

- **OAuth profile** — `--profile` > `CLOUDFLARE_AUTH_PROFILE` > config `profile` > nearest directory binding > `default`. Use `--profile default` to bypass a binding.
- **Account** — `--account-id` > `CLOUDFLARE_ACCOUNT_ID` > config `accountId` > automatic discovery. Discovery requires exactly one accessible account. A profile can have access to several accounts.
- Named profiles accept ASCII letters, digits, hyphens and underscores. The names `default` and `staging` are reserved, ignoring case. Only lowercase `default` selects the fallback profile explicitly.

cfbox reads plaintext OAuth files from `cloudflare/config/<name>.json` and directory bindings from `cloudflare/profiles/directory-bindings.json` under `XDG_CONFIG_HOME`. If that variable is unset, the base directory depends on the platform.

| Platform | Default base directory |
| --- | --- |
| macOS | `~/Library/Preferences` |
| Windows | `%APPDATA%\xdg.config` (falls back to `%USERPROFILE%\AppData\Roaming\xdg.config`) |
| Other | `~/.config` |

To renew expired credentials, repeat `cf auth login` or `cf auth create <name>`. For keyring-encrypted profiles, set `CLOUDFLARE_API_TOKEN` to keep keyring storage enabled.

To switch to plaintext storage, run `cf auth login --no-use-keyring`. **This removes encrypted credentials for all profiles.** Re-authenticate each named profile with `cf auth create <name>`.

## Project settings

Place an optional `cfbox.json` in the working directory or pass `--config <path>` to any command. An explicit file must exist and replaces automatic discovery. Use only trusted project files because they select the deployment target and script. Keep credentials out of JSON. Unknown fields and trailing JSON values are rejected.

```json
{
  "worker": "demo",
  "ledger": "state",
  "profile": "publishing",
  "script": "worker.mjs",
  "compatibilityDate": "2025-04-01",
  "htmlHandling": "none",
  "notFoundHandling": "none",
  "runWorkerFirst": true,
  "noWorkersDev": true
}
```

```sh
./cfbox sync --prefix /g/app/ --dir ./dist
./cfbox check
./cfbox check --config settings.json --profile default
```

All fields are optional. Add `accountId` as a string to select one account. Supply `worker` and `ledger` in the file or on the command line. For assets-only deployments, omit `script` and `runWorkerFirst`.

Explicit flags override environment variables, then file settings, then built-in defaults. For example, `--no-workers-dev=false` overrides `true` in the file and leaves the current subdomain settings alone. Configured `ledger` and `script` paths are relative to the file's directory. Command-line paths and directory bindings use the working directory. `check` accepts the same file and ignores deployment settings.

## Publish two prefixes

```sh
./cfbox sync --worker demo --ledger state --prefix a --dir build-a --dry-run
./cfbox sync --worker demo --ledger state --prefix a --dir build-a
./cfbox sync --worker demo --ledger state --prefix b --dir build-b
./cfbox check --worker demo --ledger state
```

The second publish only needs `state` and `build-b`. Each sync replaces all files under its prefix. The diff counts added, changed and removed paths. Dry runs require no credentials and make no network or ledger changes.

- Use a directory containing only public files. Hidden files are included. Symlinks and files larger than 25 MiB are rejected.
- Prefixes such as `g/app` become `/g/app/`. Prefixes cannot overlap. The root prefix owns all paths.
- Each version 1 ledger entry records `prefix`, `updatedAt` and sorted `files`. For example, `state/a.json` owns `/a/` and `state/g%2Fapp.json` owns `/g/app/`.
- cfbox sends the complete manifest to [Cloudflare Direct Upload](https://developers.cloudflare.com/workers/static-assets/direct-upload/). It prints the requested buckets and uploads only those hashes. If any requested content is unavailable, it lists the affected prefixes and paths and stops before uploading.
- `check` opens an upload session and exits successfully when no uploads are needed. It cannot verify which version is live or whether routing works.

### Update part of a prefix

Pass `--overlay` to `sync` to add or update files under an existing prefix without deleting unmentioned paths in that prefix's ledger.

```sh
./cfbox sync --worker demo --ledger state --prefix a --dir patch-a --overlay
```

The prefix must already exist in the ledger. Like a full sync, `--overlay` works with `--dry-run` and stops before uploading or changing the ledger if Cloudflare requests a retained hash that is not present in `--dir`.

## Roll back or remove a prefix

Keep ledger history in version control and retain a separate backup of the original assets. To restore one prefix from a known revision, restore its JSON file and apply the complete ledger.

```sh
git restore --source="$revision" -- state/a.json
./cfbox apply --worker demo --ledger state
./cfbox remove --worker demo --ledger state --prefix a
```

Both commands rely on Cloudflare retaining the referenced bytes. If content is missing, restore the original files and sync the indicated prefix. Removing the last prefix deploys an empty manifest. Applying an empty ledger also clears all assets.

## Worker settings

Set deployment options in the project file or pass them to each `sync`, `apply` and `remove`. To run a single bundled ES module before serving assets, save this example as `worker.mjs`.

```js
export default {
  fetch(request, env) {
    return env.ASSETS.fetch(request)
  }
}
```

```sh
./cfbox apply --worker demo --ledger state --script worker.mjs \
  --run-worker-first --html-handling none --not-found-handling none \
  --compatibility-date 2025-04-01 --no-workers-dev
```

The default compatibility date is `2025-04-01`. Cloudflare supplies routing defaults for omitted options. Use `--html-handling none` to request literal HTML filenames. Unless `noWorkersDev` is enabled, cfbox leaves subdomain settings alone. Enable the subdomain separately if needed.

A successful deployment triggers an atomic ledger rename or deletion. Disabling workers.dev and preview URLs is a separate API call after deployment. If it fails, the new deployment remains live. Check routing immediately. A process interruption, lost deployment response or local filesystem failure can also leave the ledger behind the live version. Reconcile the ledger before the next deployment.

## Development

```sh
go test ./...
go vet ./...
```

Tests use temporary directories and local HTTP servers. See [LICENSE](LICENSE) for MITNC-1.0 terms.
