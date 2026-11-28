package service

import (
	"context"
	"fmt"
	"os"
	"strings"
)

// SkillHub uses a private namespace with no static-file or delivery-worker URL.
// Reads always pass through release ownership and moderation checks.
func NewConfiguredSkillHubStore(ctx context.Context) (ObjectStore, error) {
	if strings.EqualFold(os.Getenv("BEEFTV_SKILLHUB_STORAGE"), "cos") {
		if cosObjectStore == nil {
			return nil, fmt.Errorf("SkillHub COS is not configured")
		}
		var legacy ObjectStore
		switch strings.ToLower(strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_LEGACY_STORAGE"))) {
		case "", "local":
			dir := strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_STORAGE_DIR"))
			if dir == "" {
				return nil, fmt.Errorf("BEEFTV_SKILLHUB_STORAGE_DIR is required for historical packages")
			}
			legacy = NewLocalObjectStore(dir)
		case "r2":
			if transientObjectStore == nil {
				return nil, fmt.Errorf("historical SkillHub R2 storage unavailable")
			}
			legacy = transientObjectStore
		default:
			return nil, fmt.Errorf("BEEFTV_SKILLHUB_LEGACY_STORAGE must be local or r2")
		}
		return &HybridObjectStore{legacyOpaque: legacy, cos: cosObjectStore}, nil
	}
	if strings.EqualFold(os.Getenv("BEEFTV_SKILLHUB_STORAGE"), "r2") {
		s, e := LoadObjectStorageSettings()
		if e != nil {
			return nil, e
		}
		if !s.ClientNeeded {
			return nil, fmt.Errorf("skillhub r2 requires configured R2 storage")
		}
		return NewR2ObjectStore(ctx, s)
	}
	dir := strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_STORAGE_DIR"))
	if dir == "" {
		return nil, fmt.Errorf("BEEFTV_SKILLHUB_STORAGE_DIR is required")
	}
	if e := os.MkdirAll(dir, 0o700); e != nil { // #nosec G703 -- Storage root is deployment-only configuration, never a request path; object keys are confined by LocalObjectStore.fullPath.
		return nil, e
	}
	if e := os.Chmod(dir, 0o700); e != nil { // #nosec G703 G302 -- Deployment-only storage directory; 0700 keeps it private and retains the owner search permission required for directories.
		return nil, e
	}
	return NewLocalObjectStore(dir), nil
}
