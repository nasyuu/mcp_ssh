//go:build !unix

package app_test

import "errors"

func killSignal0(_ int) error {
	return errors.New("not supported on this platform")
}
