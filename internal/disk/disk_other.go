//go:build !linux && !windows

package disk

import "errors"

func list() ([]Disk, error) { return nil, errors.New("disk discovery not supported on this OS") }
