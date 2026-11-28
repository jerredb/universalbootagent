//go:build !linux && !windows

package boot

func detect() (Info, error) {
	return Info{FirmwareMode: "unknown", SecureBoot: "unknown", Note: "unsupported OS"}, nil
}
