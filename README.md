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
- The **Preferences** tab fully manages the client: toggle `web.enabled`, install/remove the background service and change the listen address. The last chosen background image/folder and resolution are remembered (`background.*`, `login.*`). State-changing requests require same-origin JSON with an `X-UBAgent` header.
- Loopback-only by default. There is no built-in authentication: if you bind another address, put it behind a reverse proxy that authenticates (e.g. Pangolin).

## Controlling the boot setup

All changing commands are **dry runs** unless `--apply` is given (needs root/Administrator).
A backup of the firmware/BCD config (or `/etc/default/grub`) is saved under the config dir `backups/` first.

| Command | Purpose |
|---|---|
| `ubagent order 0001,0003` | Set firmware boot order |
| `ubagent default 0003` | Make an entry the default |
| `ubagent bootonce 0003 [--reboot]` | Boot an entry once (BootNext / bootsequence), optionally reboot now |
| `ubagent grub default\|once <entry> [--reboot]`, `grub regen` | GRUB menu default / one-time entry (enables `GRUB_DEFAULT=saved` in an `ubagent managed` block) |
| `ubagent repair [--safe \| --fix N,M]` | Detect dangling/missing/orphaned entries and missing grub.cfg; preview or apply fixes |
| `ubagent background --dir D [--resolution WxH]` | Pick the best-suited image (aspect, size, low busyness), scale it to the display, derive readable GRUB colours and set `GRUB_GFXMODE` |
| `ubagent loginbackground --dir D [--resolution WxH]` | Same image selection, applied to the SDDM / LightDM login screen (the web UI Background tab has a card for each) |

The web UI exposes the same operations (reorder buttons, Make default, Boot once, Repair and Background tabs), each with a preview and explicit Apply.
Linux/GRUB/efibootmgr paths are tested; Windows (bcdedit) paths and automatic repair are not yet verified/implemented.

## Rotation, self-healing and GRUB settings

- **Theme**: system/light/dark selector at the top right of the web UI.
- **Rotate backgrounds**: tick *Rotate* on the Background tab (folder path required, apply once first). When the service starts, a different image of the same light/dark tone is installed; `ubagent rotate background|login [--apply]` does it by hand.
- **Self-healing**: Preferences → *Re-apply safe repairs at every boot* re-runs safe repairs when the service starts, for firmware that forgets its boot entries. Repairs now re-scan to verify.
- **GRUB tab**: timeout, style, kernel options, resolution, colours, font (.pf2 or converted TTF/OTF), theme; written to the managed block of `/etc/default/grub`, then grub.cfg is regenerated.

## Network boot (PXE / HTTP)

On the Boot sequence tab, *Network boot once / + reboot / default* point the firmware at its PXE/HTTP entry (e.g. to boot into an iVentoy or other PXE server on your LAN). CLI: `ubagent netboot [--default] [--reboot] [--apply]`. The firmware must already have a network entry; the agent does not run a PXE server itself.

## Check entries

*Check entries* on the Boot sequence tab (or `ubagent check [id ...]`) inspects the ticked firmware entries, or all when none are ticked: missing partitions/loaders, inactive or duplicate entries, shim without GRUB, and GRUB stubs whose `grub.cfg` is missing or names a filesystem UUID that no longer exists (the cause of "ends up in the GRUB command line"). Needs root to read unmounted EFI partitions. Where a matching Linux install is found, a one-click fix repoints/creates the stub (backup first).

## Fleet manager

Enable **Preferences → Act as fleet manager** (or `ubagent prefs set fleet.manager true`) to get a **Fleet** tab:

- **Scan subnet** (private IPv4 CIDR, /20 or smaller) finds agents (port 8742) and SSH-reachable hosts.
- **Health** per host: healthy / outdated / unhealthy / offline / auth-failed.
- **Deploy…** copies this binary over SSH to a Linux host and installs it as a service on `0.0.0.0:8742` with a generated fleet key. Needs SSH key login and root or passwordless sudo; for other architectures place `ubagent-linux-<arch>` beside the binary. CLI: `ubagent fleet deploy <host> --user U [--apply]`.
- **Open UI** proxies the host's full web UI at `/h/<id>/` (the manager adds the key).
- **Run on selected hosts** previews/applies any action on several hosts at once.

Security: an agent with `fleet.key` rejects non-loopback requests lacking the `X-UBAgent-Key` header (except `/api/hello`), so browse it through the manager. Windows targets are not supported yet.

### Zero-config adoption
Run `setup-host.sh` on any Linux host (no key needed). An agent without a fleet key refuses all remote
requests except `/api/hello` and a one-time `/api/enroll`. In the manager's Fleet tab, **Scan -> Adopt**
(or `ubagent fleet adopt <host>`) generates a random key, installs it on the agent and stores it in the
inventory; nobody handles secrets or loopback bindings. Trust-on-first-use: adopt only hosts you control,
and adopt promptly after install - the first manager to reach an unclaimed agent claims it.

### Becoming the only fleet manager
At the end, `setup-host.sh` asks whether this host will be the new and only fleet manager (`--manager` answers
yes, `--no-manager` skips the question). Yes runs `ubagent fleet takeover --apply` (dry run without
`--apply`): other managers found on the subnet are reached over SSH, their inventories (hosts and keys) are
merged into this one, they are demoted (`fleet retire`: inventory moved to `fleet.json.migrated`, manager
flag and key cleared) and re-adopted as ordinary agents.

## Removing entries for good

On the Boot sequence page, **Remove entry** deletes ticked firmware entries, and the GRUB menu card has its own Remove button. Removals are remembered (`removed.json`, list with `ubagent removed`, drop with `ubagent removed forget <n>`) and re-applied by `ubagent enforce`: at service start and stop (before the next boot's GRUB), and after every GRUB regeneration done through ubagent. Menu entries that os-prober re-detects are stripped from `grub.cfg` again; a plain `update-grub` run outside ubagent is corrected at the next shutdown. Re-run `ubagent service enable` once to add the stop hook to an existing service.

When a deploy falls back to a password, ubagent also creates `~/.ssh/id_ed25519` if no key exists and runs `ssh-copy-id` so later logins are passwordless.

A password entered once is reused for every other host with the same SSH user, until the service stops.

Credentials file: `/root/ubagent.sec` (chmod 600, created as a template on first deploy; ignored if group/other-readable) holds `root-pw=`, `user=` and `user-pw=`. If key login fails, deploy tries root with `root-pw`, then `user` with `user-pw` and runs the remote steps through sudo.
