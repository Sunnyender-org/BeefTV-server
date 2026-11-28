package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func writeRestrictedSecret(t *testing.T, name, value string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte(value+"\n"), 0o600))
	return path
}

func clearObjectStorageEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{
		"OBJECT_STORAGE_BACKEND",
		"IMAGE_DELIVERY_MODE",
		"R2_ACCOUNT_ID",
		"R2_BUCKET_NAME",
		"R2_ENDPOINT",
		"R2_DELIVERY_BASE_URL",
		"COS_DOMESTIC_TRANSFER_URL",
		"R2_TRANSIENT_RETENTION_DAYS",
		"R2_WORKER_TOKEN_TTL_SECONDS",
		"R2_ACCESS_KEY_ID",
		"R2_SECRET_ACCESS_KEY",
		"R2_DELIVERY_SIGNING_KEY",
		"R2_ACCESS_KEY_ID_FILE",
		"R2_SECRET_ACCESS_KEY_FILE",
		"R2_DELIVERY_SIGNING_KEY_FILE",
	} {
		t.Setenv(name, "")
	}
}

func TestLoadObjectStorageSettingsDefaultsToLocalLegacy(t *testing.T) {
	clearObjectStorageEnv(t)

	settings, err := LoadObjectStorageSettings()
	require.NoError(t, err)
	require.Equal(t, ObjectStorageBackendLocal, settings.Backend)
	require.Equal(t, ImageDeliveryModeLegacy, settings.ImageDeliveryMode)
	require.False(t, settings.ClientNeeded)
	require.False(t, settings.ArtifactRedirectEnabled)
	require.Nil(t, settings.Keyring)
	require.Empty(t, settings.AccessKeyID)
	require.Empty(t, settings.SecretAccessKey)

	require.NoError(t, InitObjectStorage())
	t.Cleanup(ResetObjectStorageForTest)
	require.Equal(t, ObjectStorageBackendLocal, ObjectStorageBackendName())
	require.Equal(t, ImageDeliveryModeLegacy, ImageDeliveryMode())
	require.False(t, ArtifactRedirectEnabled())
}

func TestLoadObjectStorageSettingsFailClosedWithoutSecrets(t *testing.T) {
	secret := strings.Repeat("s", 32)
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{
			name: "r2 backend missing files",
			env: map[string]string{
				"OBJECT_STORAGE_BACKEND": "r2",
				"IMAGE_DELIVERY_MODE":    "legacy",
				"R2_ACCOUNT_ID":          "testaccountid001",
				"R2_BUCKET_NAME":         "example-objects",
				"R2_DELIVERY_BASE_URL":   "https://images.example.invalid",
			},
			want: "R2_ACCESS_KEY_ID_FILE is required",
		},
		{
			name: "redirect mode missing files",
			env: map[string]string{
				"IMAGE_DELIVERY_MODE":  "r2_redirect",
				"R2_ACCOUNT_ID":        "testaccountid001",
				"R2_BUCKET_NAME":       "example-objects",
				"R2_DELIVERY_BASE_URL": "https://images.example.invalid",
			},
			want: "R2_ACCESS_KEY_ID_FILE is required",
		},
		{
			name: "plain env secrets rejected",
			env: map[string]string{
				"IMAGE_DELIVERY_MODE": "r2_redirect",
				"R2_ACCESS_KEY_ID":    secret,
			},
			want: "R2_ACCESS_KEY_ID must not be set",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearObjectStorageEnv(t)
			for key, value := range tc.env {
				t.Setenv(key, value)
			}
			_, err := LoadObjectStorageSettings()
			require.ErrorContains(t, err, tc.want)
			require.NotContains(t, err.Error(), secret)
		})
	}
}

func TestLoadObjectStorageSettingsReadsSecretFilesOnly(t *testing.T) {
	clearObjectStorageEnv(t)
	access := strings.Repeat("a", 32)
	secret := strings.Repeat("b", 32)
	signing := strings.Repeat("c", 32)
	t.Setenv("OBJECT_STORAGE_BACKEND", "r2")
	t.Setenv("IMAGE_DELIVERY_MODE", "r2_redirect")
	t.Setenv("R2_ACCOUNT_ID", "testaccountid001")
	t.Setenv("R2_BUCKET_NAME", "example-objects")
	t.Setenv("R2_DELIVERY_BASE_URL", "https://images.example.invalid")
	t.Setenv("R2_ACCESS_KEY_ID_FILE", writeRestrictedSecret(t, "access", access))
	t.Setenv("R2_SECRET_ACCESS_KEY_FILE", writeRestrictedSecret(t, "secret", secret))
	t.Setenv("R2_DELIVERY_SIGNING_KEY_FILE", writeRestrictedSecret(t, "signing", signing))

	settings, err := LoadObjectStorageSettings()
	require.NoError(t, err)
	require.True(t, settings.ClientNeeded)
	require.True(t, settings.ArtifactRedirectEnabled)
	require.Equal(t, access, settings.AccessKeyID)
	require.Equal(t, secret, settings.SecretAccessKey)
	require.NotNil(t, settings.Keyring)
	require.Equal(t, "k1", settings.Keyring.CurrentID())
	require.NotContains(t, settings.String(), access)
	require.NotContains(t, settings.String(), secret)
	require.NotContains(t, settings.String(), signing)
	require.Equal(t, CanonicalR2Endpoint("testaccountid001"), settings.Endpoint)
}

func TestLoadObjectStorageSettingsRejectsNonCloudflareEndpoints(t *testing.T) {
	account := "testaccountid001"
	secret := strings.Repeat("s", 32)
	var hits atomic.Int32
	evil := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(evil.Close)

	cases := []string{
		evil.URL,
		"https://example.invalid",
		"https://user:pass@" + r2S3Hostname(account),
		"https://" + r2S3Hostname(account) + "/bucket",
		"https://" + r2S3Hostname(account) + "?x=1",
		"https://" + r2S3Hostname(account) + "#frag",
		"https://" + r2S3Hostname(account) + ":8443",
		"http://" + r2S3Hostname(account),
		"https://evil-" + r2S3Hostname(account),
	}
	for _, endpoint := range cases {
		t.Run(strings.ReplaceAll(endpoint, "/", "_"), func(t *testing.T) {
			clearObjectStorageEnv(t)
			t.Setenv("OBJECT_STORAGE_BACKEND", "r2")
			t.Setenv("R2_ACCOUNT_ID", account)
			t.Setenv("R2_BUCKET_NAME", "example-objects")
			t.Setenv("R2_ENDPOINT", endpoint)
			t.Setenv("R2_DELIVERY_BASE_URL", "https://images.example.invalid")
			_, err := LoadObjectStorageSettings()
			require.ErrorContains(t, err, "Cloudflare R2 S3 endpoint")
			require.NotContains(t, err.Error(), secret)
		})
	}
	require.EqualValues(t, 0, hits.Load())

	_, err := NewR2ObjectStore(context.Background(), ObjectStorageSettings{
		AccountID:       account,
		Bucket:          "example-objects",
		Endpoint:        evil.URL,
		AccessKeyID:     secret,
		SecretAccessKey: secret,
	})
	require.ErrorContains(t, err, "Cloudflare R2 S3 endpoint")
	require.EqualValues(t, 0, hits.Load())

	clearObjectStorageEnv(t)
	t.Setenv("OBJECT_STORAGE_BACKEND", "r2")
	t.Setenv("R2_ACCOUNT_ID", account)
	t.Setenv("R2_BUCKET_NAME", "example-objects")
	t.Setenv("R2_ENDPOINT", CanonicalR2Endpoint(account))
	t.Setenv("R2_DELIVERY_BASE_URL", "https://images.example.invalid")
	t.Setenv("R2_ACCESS_KEY_ID_FILE", writeRestrictedSecret(t, "access", strings.Repeat("a", 32)))
	t.Setenv("R2_SECRET_ACCESS_KEY_FILE", writeRestrictedSecret(t, "secret", strings.Repeat("b", 32)))
	t.Setenv("R2_DELIVERY_SIGNING_KEY_FILE", writeRestrictedSecret(t, "signing", strings.Repeat("c", 32)))
	settings, err := LoadObjectStorageSettings()
	require.NoError(t, err)
	require.Equal(t, CanonicalR2Endpoint(account), settings.Endpoint)
}

func TestLoadObjectStorageSettingsValidatesCOSDomesticTransferURL(t *testing.T) {
	clearObjectStorageEnv(t)
	t.Setenv("COS_DOMESTIC_TRANSFER_URL", "https://scf-gz.example.invalid/")
	settings, err := LoadObjectStorageSettings()
	require.NoError(t, err)
	require.Equal(t, "https://scf-gz.example.invalid", settings.COSDomesticTransferURL)

	for _, invalid := range []string{
		"http://scf-gz.example.invalid",
		"http://127.0.0.1:18903",
		"https://user:pass@scf-gz.example.invalid",
		"https://scf-gz.example.invalid?token=1",
		"https://scf-gz.example.invalid#frag",
	} {
		t.Run(invalid, func(t *testing.T) {
			clearObjectStorageEnv(t)
			t.Setenv("COS_DOMESTIC_TRANSFER_URL", invalid)
			_, err := LoadObjectStorageSettings()
			require.ErrorContains(t, err, "COS_DOMESTIC_TRANSFER_URL")
		})
	}

	clearObjectStorageEnv(t)
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	t.Setenv("COS_DOMESTIC_TRANSFER_URL", "http://127.0.0.1:18903/")
	previewSettings, err := LoadObjectStorageSettings()
	require.NoError(t, err)
	require.Equal(t, "http://127.0.0.1:18903", previewSettings.COSDomesticTransferURL)

	clearObjectStorageEnv(t)
	t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
	t.Setenv("COS_DOMESTIC_TRANSFER_URL", "http://scf-gz.example.invalid")
	_, err = LoadObjectStorageSettings()
	require.ErrorContains(t, err, "COS_DOMESTIC_TRANSFER_URL")
}
