//go:build !linux && !windows

package bootchain

import "errors"

func collect() (Chain, error) { return Chain{}, errors.New("boot chain not supported on this OS") }
