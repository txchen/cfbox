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

Set `CLOUDFLARE_API_TOKEN` with access to edit Workers scripts and set `CLOUDFLARE_ACCOUNT_ID`. The `--account-id` flag takes precedence.

Without an API token, cfbox reads the default Cloudflare CLI OAuth profile at `cloudflare/config/default.json` under `XDG_CONFIG_HOME`. If that variable is unset, the base directory depends on the platform.

| Platform | Default base directory |
| --- | --- |
| macOS | `~/Library/Preferences` |
| Windows | `%APPDATA%\xdg.config` (falls back to `%USERPROFILE%\AppData\Roaming\xdg.config`) |
| Other | `~/.config` |

Run `cf auth login` if the profile is missing or expired. If neither `--account-id` nor `CLOUDFLARE_ACCOUNT_ID` is set, cfbox queries Cloudflare and requires exactly one accessible account.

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

## Roll back or remove a prefix

Keep ledger history in version control and retain a separate backup of the original assets. To restore one prefix from a known revision, restore its JSON file and apply the complete ledger.

```sh
git restore --source="$revision" -- state/a.json
./cfbox apply --worker demo --ledger state
./cfbox remove --worker demo --ledger state --prefix a
```

Both commands rely on Cloudflare retaining the referenced bytes. If content is missing, restore the original files and sync the indicated prefix. Removing the last prefix deploys an empty manifest. Applying an empty ledger also clears all assets.

## Worker settings

Repeat the desired deployment flags on every `sync`, `apply` and `remove`. Omit `--script` for assets-only deployments. To run a single bundled ES module before serving assets, save this example as `worker.mjs`.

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

The default compatibility date is `2025-04-01`. Cloudflare supplies routing defaults for omitted options. Use `--html-handling none` to request literal HTML filenames. Without `--no-workers-dev`, cfbox leaves subdomain settings alone. Enable the subdomain separately if needed.

A successful deployment triggers an atomic ledger rename or deletion. Disabling workers.dev and preview URLs is a separate API call after deployment. If it fails, the new deployment remains live. Check routing immediately. A process interruption, lost deployment response or local filesystem failure can also leave the ledger behind the live version. Reconcile the ledger before the next deployment.

## Development

```sh
go test ./...
go vet ./...
```

Tests use temporary directories and local HTTP servers. See [LICENSE](LICENSE) for MITNC-1.0 terms.
