//go:build !windows

package main

import "errors"

func importChiaki(dir, hostOverride string) error {
	return errors.New("import-chiaki is only supported on Windows (reads chiaki-ng registry)")
}
