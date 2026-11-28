# universalbootagent

Cross-platform (Windows/Linux) utility to analyse, manage, fix, recover, discover and create anything related to booting from disk and network.

## Build

    go build -o bin/ubagent ./cmd/ubagent

## Commands

- `ubagent disks [--json]` - disks, partitions, ESP detection
- `ubagent boot` - firmware mode, Secure Boot, boot entries

Add a capability by registering a `command.Command` in `cmd/ubagent/main.go`; keep OS-specific code in `*_linux.go` / `*_windows.go` files.

## Boot sequence

`ubagent chain` shows the whole boot order: UEFI `BootOrder` entries (shim/GRUB, Windows Boot Manager, fallback loaders…) with the partition each lives on, missing/unmounted warnings, and GRUB menu entries (default starred, submenus nested). On Windows it follows the BCD `displayorder`/`default`. On legacy BIOS it inspects each disk's MBR boot code. Run as root/admin for full detail.

## Web UI

- `ubagent ui` - serves the web UI while the client runs and opens the browser (default `http://127.0.0.1:8742/`).
- `ubagent prefs set web.service true` (or `ubagent service enable`) - installs it as a background service (systemd on Linux, startup scheduled task on Windows; needs root/admin). `false` removes it.
- `ubagent prefs` lists preferences: `web.enabled`, `web.addr`, `web.service`.
- The **Preferences** tab fully manages the client: toggle `web.enabled`, install/remove the background service, change the listen address and rotate the access token (address/token changes apply after a restart; service install needs root/admin). State-changing requests require same-origin JSON with an `X-UBAgent` header, and loopback listeners reject non-loopback `Host` headers.
- Loopback-only by default. Binding another address requires the generated token (printed in the URL).
