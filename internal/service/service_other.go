//go:build !linux && !windows

package service

import "errors"

var errUnsupported = errors.New("service management not supported on this OS")

func install(string, string) error { return errUnsupported }
func uninstall() error             { return errUnsupported }
func status() (string, error)      { return "unsupported", nil }
