# Operating Parcel

## Linux user service

After [setup](README.md#setup), stop the foreground process before starting the service. These commands install the current build for the current user.

```sh
install -Dm755 parcel ~/.local/bin/pepper-parcel
install -Dm644 deploy/pepper-parcel.service ~/.config/systemd/user/pepper-parcel.service
systemctl --user daemon-reload
systemctl --user enable --now pepper-parcel.service
systemctl --user is-active pepper-parcel.service
```

Look for the authenticated mode and account count in the service log. Use `systemctl --user restart pepper-parcel.service` after replacing the executable or rotating a key. A user service runs only while the user's service manager is active. Check host policy if you need it to persist across logout.

## Other process managers

Use one unprivileged process and a private working directory (0700). Run `./parcel -state /absolute/private/state` from the checkout or install the executable at a stable path. Protect secrets and files with a 0077 umask. Persist the state directory across restarts. The worker takes an exclusive directory lock and binds its journal to the node ID, bot ID and mode.

Supply the following names through the service manager's protected environment or a private environment file. The interactive helper uses `~/.pepper-parcel/bot.env` with one literal `NAME=value` per line. Do not source it in a shell.

| Variable | Purpose |
| --- | --- |
| `PEPPER_NODE_ID` | Hosting node endpoint ID, 64 lowercase hex characters |
| `PEPPER_BOT_ID` | Registration ID, 64 lowercase hex characters |
| `PEPPER_BOT_TOKEN` | Private worker token from deployment details |
| `PEPPER_RELAY_URLS` | Optional comma-separated HTTPS relay URLs |
| `PARCEL_MODE` | Defaults to `demo`. Other modes are `test` and `live` |
| `PARCEL_API_KEY_FILE` | Only for test or live. Path to a private regular file owned by the service user, mode 0600, containing a single key |

For a static Linux x86-64 build on an Apple silicon Mac, install Fish, uv and the native build prerequisites. Run `rustup target add x86_64-unknown-linux-musl`, then `make build-linux-amd64`. The build uses Zig 0.14.1 in a local toolchain directory. Transfer only `build/parcel` to the service host and verify its SHA-256 there. Keep credentials on the host.

## Switching modes

A mode change starts a new journal. Stop all watches in the current mode first, then stop the process. Keep a private backup of the old configuration and state together. Choose a separate private service directory for the new mode. If using the interactive helper, securely move the entire old `~/.pepper-parcel` directory aside before configuring again. Review which people have access and update demo-specific profile copy deliberately. Never reuse a production key for test mode.

A real tracking number starts a ten-minute local consent request before any lookup. If the worker stops during a live creation, the request may have reached EasyPost. Check the provider's dashboard before resubmitting. A provider error can also occur after a request has left the host. Parcel never automatically retries a live creation after an uncertain result.

## Recovery and removal

- Missing capability or no accounts means the node version or access policy needs attention. Verify the registered node and bot IDs, direct messages, owner alerts and contact assignments. Leave the DM conversation accessible.
- On a network failure the worker reconnects. A rejected credential, invalid state, or storage error requires operator attention. Preserve the files and check permissions before restarting. Never run two workers for one registration.
- Stop the service before backups or upgrades. Protect backups as carefully as the original tracking data. Keep the previous executable and matching state. Avoid restoring stale pending requests or removed subscriptions.
- To uninstall the user service run `systemctl --user disable --now pepper-parcel.service`, remove the installed unit and executable, then reload the user service manager. Revoke the registration in Manage node if retiring it. Remove the private configuration, state and backups in line with your retention requirements. Chat history and provider records have separate lifetimes.
