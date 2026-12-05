//go:build !dm520

package main

import "testing"

// A box without multiboot, and a multiboot box with no slot 1 on the internal
// image, must never report shared-kernel health: no banner, no repair offer.
func TestSharedKernelHealthGating(t *testing.T) {
	if got := sharedKernelHealth(Layout{Slots: []Slot{{ID: 1, Device: rootDev}}}); got != "" {
		t.Fatalf("single-image layout reported %q; want none", got)
	}
	if got := sharedKernelHealth(Layout{Multi: true, Slots: []Slot{{ID: 2, Device: dataDev, Folder: "linuxrootfs2"}}}); got != "" {
		t.Fatalf("missing slot 1 reported %q; want none", got)
	}
}
