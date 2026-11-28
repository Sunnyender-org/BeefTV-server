package common

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiskCachePathValidation(t *testing.T) {
	oldConfig := GetDiskCacheConfig()
	t.Cleanup(func() {
		SetDiskCacheConfig(oldConfig)
	})

	cacheRoot := t.TempDir()
	SetDiskCacheConfig(DiskCacheConfig{Path: cacheRoot})

	path, err := WriteDiskCacheFileString(DiskCacheTypeBody, "safe")
	if err != nil {
		t.Fatalf("WriteDiskCacheFileString returned error: %v", err)
	}
	data, err := ReadDiskCacheFile(path)
	if err != nil {
		t.Fatalf("ReadDiskCacheFile returned error: %v", err)
	}
	if string(data) != "safe" {
		t.Fatalf("ReadDiskCacheFile = %q, want safe", string(data))
	}

	outside := filepath.Join(t.TempDir(), "outside.tmp")
	if err := os.WriteFile(outside, []byte("escape"), 0600); err != nil {
		t.Fatalf("WriteFile outside cache returned error: %v", err)
	}
	if _, err := ReadDiskCacheFile(outside); err == nil {
		t.Fatal("ReadDiskCacheFile should reject paths outside the cache directory")
	}
	if err := RemoveDiskCacheFile(outside); err == nil {
		t.Fatal("RemoveDiskCacheFile should reject paths outside the cache directory")
	}
}
