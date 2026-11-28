package common

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestLoadConfiguredSecretFromFile(t *testing.T) {
	secretPath := filepath.Join(t.TempDir(), "session_secret")
	secret := strings.Repeat("a", minimumConfiguredSecretLength)
	require.NoError(t, os.WriteFile(secretPath, []byte(secret+"\n"), 0o600))
	t.Setenv("TEST_SESSION_SECRET", "")
	t.Setenv("TEST_SESSION_SECRET_FILE", secretPath)

	got, configured, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

	require.NoError(t, err)
	require.True(t, configured)
	require.Equal(t, secret, got)
}

func TestLoadConfiguredSecretFromEnvironment(t *testing.T) {
	secret := strings.Repeat("b", minimumConfiguredSecretLength)
	t.Setenv("TEST_CRYPTO_SECRET", secret)
	t.Setenv("TEST_CRYPTO_SECRET_FILE", "")

	got, configured, err := loadConfiguredSecret("TEST_CRYPTO_SECRET", "TEST_CRYPTO_SECRET_FILE")

	require.NoError(t, err)
	require.True(t, configured)
	require.Equal(t, secret, got)
}

func TestLoadConfiguredSecretRejectsAmbiguousSources(t *testing.T) {
	secretPath := filepath.Join(t.TempDir(), "session_secret")
	require.NoError(t, os.WriteFile(secretPath, []byte(strings.Repeat("c", minimumConfiguredSecretLength)), 0o600))
	t.Setenv("TEST_SESSION_SECRET", strings.Repeat("d", minimumConfiguredSecretLength))
	t.Setenv("TEST_SESSION_SECRET_FILE", secretPath)

	_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

	require.ErrorContains(t, err, "cannot both be set")
}

func TestLoadConfiguredSecretRejectsMissingOrWeakFile(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		t.Setenv("TEST_SESSION_SECRET", "")
		t.Setenv("TEST_SESSION_SECRET_FILE", filepath.Join(t.TempDir(), "missing"))

		_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

		require.ErrorContains(t, err, "inspect TEST_SESSION_SECRET_FILE")
	})

	t.Run("weak", func(t *testing.T) {
		secretPath := filepath.Join(t.TempDir(), "session_secret")
		require.NoError(t, os.WriteFile(secretPath, []byte("too-short\n"), 0o600))
		t.Setenv("TEST_SESSION_SECRET", "")
		t.Setenv("TEST_SESSION_SECRET_FILE", secretPath)

		_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

		require.ErrorContains(t, err, "at least 32 bytes")
	})
}

func TestLoadConfiguredSecretRejectsUnsafeFilePaths(t *testing.T) {
	t.Run("relative path", func(t *testing.T) {
		t.Setenv("TEST_SESSION_SECRET", "")
		t.Setenv("TEST_SESSION_SECRET_FILE", "relative/session_secret")

		_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

		require.ErrorContains(t, err, "absolute path")
	})

	t.Run("symbolic link", func(t *testing.T) {
		secretDir := t.TempDir()
		secretPath := filepath.Join(secretDir, "session_secret")
		linkPath := filepath.Join(secretDir, "session_secret_link")
		require.NoError(t, os.WriteFile(secretPath, []byte(strings.Repeat("f", minimumConfiguredSecretLength)), 0o600))
		require.NoError(t, os.Symlink(secretPath, linkPath))
		t.Setenv("TEST_SESSION_SECRET", "")
		t.Setenv("TEST_SESSION_SECRET_FILE", linkPath)

		_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

		require.ErrorContains(t, err, "symbolic link")
	})

	t.Run("group readable", func(t *testing.T) {
		secretPath := filepath.Join(t.TempDir(), "session_secret")
		require.NoError(t, os.WriteFile(secretPath, []byte(strings.Repeat("f", minimumConfiguredSecretLength)), 0o640))
		require.NoError(t, os.Chmod(secretPath, 0o640))
		t.Setenv("TEST_SESSION_SECRET", "")
		t.Setenv("TEST_SESSION_SECRET_FILE", secretPath)

		_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

		require.ErrorContains(t, err, "group or other users")
	})
}

func TestLoadConfiguredSecretRejectsInvalidContents(t *testing.T) {
	tests := map[string]string{
		"empty":          " \n",
		"default":        "random_string\n",
		"multiple lines": strings.Repeat("e", minimumConfiguredSecretLength) + "\n" + strings.Repeat("f", minimumConfiguredSecretLength),
	}
	for name, contents := range tests {
		t.Run(name, func(t *testing.T) {
			secretPath := filepath.Join(t.TempDir(), "session_secret")
			require.NoError(t, os.WriteFile(secretPath, []byte(contents), 0o600))
			t.Setenv("TEST_SESSION_SECRET", "")
			t.Setenv("TEST_SESSION_SECRET_FILE", secretPath)

			_, _, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

			require.Error(t, err)
		})
	}
}

func TestValidateProductionSecrets(t *testing.T) {
	sessionSecret := strings.Repeat("1a", 32)
	cryptoSecret := strings.Repeat("2b", 32)

	require.NoError(t, validateProductionSecrets(sessionSecret, true, cryptoSecret, true))
	require.ErrorContains(t, validateProductionSecrets(sessionSecret, false, cryptoSecret, true), "SESSION_SECRET")
	require.ErrorContains(t, validateProductionSecrets(sessionSecret, true, cryptoSecret, false), "CRYPTO_SECRET")
	require.ErrorContains(t, validateProductionSecrets("not-hex", true, cryptoSecret, true), "64 lowercase hexadecimal")
	require.ErrorContains(t, validateProductionSecrets(sessionSecret, true, sessionSecret, true), "must be different")
}

func TestRequireConfiguredSecrets(t *testing.T) {
	t.Run("default development mode", func(t *testing.T) {
		t.Setenv("REQUIRE_CONFIGURED_SECRETS", "")
		required, err := requireConfiguredSecrets()
		require.NoError(t, err)
		require.False(t, required)
	})

	t.Run("production enabled", func(t *testing.T) {
		t.Setenv("REQUIRE_CONFIGURED_SECRETS", "true")
		required, err := requireConfiguredSecrets()
		require.NoError(t, err)
		require.True(t, required)
	})

	t.Run("invalid is rejected", func(t *testing.T) {
		t.Setenv("REQUIRE_CONFIGURED_SECRETS", "sometimes")
		_, err := requireConfiguredSecrets()
		require.ErrorContains(t, err, "must be true or false")
	})
}

func TestLoadConfiguredSecretAllowsUnconfiguredDevelopment(t *testing.T) {
	t.Setenv("TEST_SESSION_SECRET", "")
	t.Setenv("TEST_SESSION_SECRET_FILE", "")

	got, configured, err := loadConfiguredSecret("TEST_SESSION_SECRET", "TEST_SESSION_SECRET_FILE")

	require.NoError(t, err)
	require.False(t, configured)
	require.Empty(t, got)
}

func TestReadRestrictedSecretFileRejectsValueEnvAndMissingFile(t *testing.T) {
	secret := strings.Repeat("e", minimumConfiguredSecretLength)

	t.Run("value env is rejected", func(t *testing.T) {
		t.Setenv("TEST_R2_ACCESS_KEY_ID", secret)
		t.Setenv("TEST_R2_ACCESS_KEY_ID_FILE", "")

		_, err := ReadRestrictedSecretFile("TEST_R2_ACCESS_KEY_ID", "TEST_R2_ACCESS_KEY_ID_FILE")
		require.ErrorContains(t, err, "must not be set")
		require.NotContains(t, err.Error(), secret)
	})

	t.Run("missing file env is rejected", func(t *testing.T) {
		t.Setenv("TEST_R2_ACCESS_KEY_ID", "")
		t.Setenv("TEST_R2_ACCESS_KEY_ID_FILE", "")

		_, err := ReadRestrictedSecretFile("TEST_R2_ACCESS_KEY_ID", "TEST_R2_ACCESS_KEY_ID_FILE")
		require.ErrorContains(t, err, "TEST_R2_ACCESS_KEY_ID_FILE is required")
	})

	t.Run("file only succeeds", func(t *testing.T) {
		secretPath := filepath.Join(t.TempDir(), "r2_access_key_id")
		require.NoError(t, os.WriteFile(secretPath, []byte(secret+"\n"), 0o600))
		t.Setenv("TEST_R2_ACCESS_KEY_ID", "")
		t.Setenv("TEST_R2_ACCESS_KEY_ID_FILE", secretPath)

		got, err := ReadRestrictedSingleLineSecretFile("TEST_R2_ACCESS_KEY_ID", "TEST_R2_ACCESS_KEY_ID_FILE")
		require.NoError(t, err)
		require.Equal(t, secret, got)
	})
}
