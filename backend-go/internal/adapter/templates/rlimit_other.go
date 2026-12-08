//go:build !linux

package templates

func applyChildResourceLimits() error { return nil }
