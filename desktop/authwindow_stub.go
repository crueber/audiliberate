//go:build !darwin && !(linux && gtk3)

package main

import "context"

func authWindowSupported() bool { return false }

func openAuthWindow(_ context.Context, _ authWindowConfig) (string, error) {
	return "", errAuthWindowUnsupported
}
