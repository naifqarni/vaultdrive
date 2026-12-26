package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBlocksSync(t *testing.T) {
	data := t.TempDir()
	testDB(t)
	t.Setenv("VAULTDRIVE_BLOCKS_MIRROR", "")
	if err := blocksSync([]string{"-data", data}); err == nil || !strings.Contains(err.Error(), "-blocks-mirror") {
		t.Fatalf("without a mirror: %v", err)
	}
	if err := blocksSync([]string{"-data", data, "-blocks-mirror", filepath.Join(data, "blocks")}); err == nil {
		t.Fatal("a mirror in the same place as the blocks was accepted")
	}
	// An empty server: nothing to copy, nothing lost.
	if err := blocksSync([]string{"-data", data, "-blocks-mirror", filepath.Join(data, "mirror"), "-verify"}); err != nil {
		t.Fatal(err)
	}
}
