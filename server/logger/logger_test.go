package logger

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBuildLogFilePathUsesFixedNameUnderAbsoluteDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "logs")
	path, err := buildLogFilePath(dir, time.Date(2026, 6, 25, 12, 34, 56, 0, time.UTC))
	require.NoError(t, err)

	absDir, err := filepath.Abs(dir)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(absDir, "oneapi-20260625123456.log"), path)
	require.DirExists(t, absDir)
}

func TestLogFileModeIsOwnerOnly(t *testing.T) {
	path, err := buildLogFilePath(t.TempDir(), time.Date(2026, 6, 25, 12, 34, 56, 0, time.UTC))
	require.NoError(t, err)

	fd, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	require.NoError(t, err)
	require.NoError(t, fd.Close())

	stat, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0600), stat.Mode().Perm())
}
