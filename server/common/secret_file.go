package common

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func inspectRestrictedSecretFile(fileEnvName string, filePath string) (string, error) {
	if !filepath.IsAbs(filePath) {
		return "", fmt.Errorf("%s must be an absolute path", fileEnvName)
	}
	cleanedPath := filepath.Clean(filePath)
	if cleanedPath != filePath {
		return "", fmt.Errorf("%s must be a clean path", fileEnvName)
	}
	// #nosec G703 -- administrator-provided absolute, clean path; Lstat is the
	// trust-boundary check that rejects symlinks and non-files.
	fileInfo, err := os.Lstat(cleanedPath)
	if err != nil {
		return "", fmt.Errorf("inspect %s: %w", fileEnvName, err)
	}
	if fileInfo.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%s must not point to a symbolic link", fileEnvName)
	}
	if !fileInfo.Mode().IsRegular() {
		return "", fmt.Errorf("%s must point to a regular file", fileEnvName)
	}
	if fileInfo.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("%s must not be accessible by group or other users", fileEnvName)
	}
	return cleanedPath, nil
}

// ReadRestrictedSecretFile reads secret bytes exclusively from the absolute
// path in fileEnvName. The matching value environment variable must be unset.
// The returned string is not logged by this helper; callers must keep it out
// of logs, panics, config APIs, and test snapshots.
func ReadRestrictedSecretFile(valueEnvName string, fileEnvName string) (string, error) {
	if strings.TrimSpace(os.Getenv(valueEnvName)) != "" {
		return "", fmt.Errorf("%s must not be set; provide %s instead", valueEnvName, fileEnvName)
	}
	filePath := strings.TrimSpace(os.Getenv(fileEnvName))
	if filePath == "" {
		return "", fmt.Errorf("%s is required", fileEnvName)
	}
	cleanedPath, err := inspectRestrictedSecretFile(fileEnvName, filePath)
	if err != nil {
		return "", err
	}
	// #nosec G304,G703 -- path is cleaned, lstat-checked as a non-symlink
	// regular file, and owner-only before reading.
	contents, err := os.ReadFile(cleanedPath)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", fileEnvName, err)
	}
	secret := strings.TrimSpace(string(contents))
	if secret == "" {
		return "", fmt.Errorf("%s must not be empty", fileEnvName)
	}
	return secret, nil
}

// ReadRestrictedSingleLineSecretFile is ReadRestrictedSecretFile plus the
// one-line, minimum-length checks used for R2 access credentials.
func ReadRestrictedSingleLineSecretFile(valueEnvName string, fileEnvName string) (string, error) {
	secret, err := ReadRestrictedSecretFile(valueEnvName, fileEnvName)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(secret, "\r\n") {
		return "", fmt.Errorf("%s must contain exactly one line", fileEnvName)
	}
	if len(secret) < minimumConfiguredSecretLength {
		return "", fmt.Errorf("%s must be at least %d bytes", fileEnvName, minimumConfiguredSecretLength)
	}
	return secret, nil
}
