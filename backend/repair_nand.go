//go:build dm520

package main

import "errors"

// NAND boxes run a single internal image without a shared multiboot kernel,
// so there is nothing for a guest image to overwrite and nothing to repair.
func sharedKernelHealth(Layout) string { return "" }

func repairSharedKernel() error {
	return errors.New("Shared-kernel repair is not available on this model")
}
