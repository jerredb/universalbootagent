# universalbootagent

Cross-platform (Windows/Linux) utility to analyse, manage, fix, recover, discover and create anything related to booting from disk and network.

## Build

    go build -o bin/ubagent ./cmd/ubagent

## Commands

- `ubagent disks [--json]` - disks, partitions, ESP detection
- `ubagent boot` - firmware mode, Secure Boot, boot entries

Add a capability by registering a `command.Command` in `cmd/ubagent/main.go`; keep OS-specific code in `*_linux.go` / `*_windows.go` files.
