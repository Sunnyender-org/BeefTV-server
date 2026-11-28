package service

import (
	"archive/zip"
	"bytes"
	"fmt"
	"hash/crc32"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillHubPackageRejectsContradictoryZIP64Metadata(t *testing.T) {
	for _, tc := range []struct {
		name string
		size uint64
	}{
		{"max_int64", 1<<63 - 1},
		{"above_int64", 1 << 63},
		{"max_uint64", ^uint64(0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var raw bytes.Buffer
			writer := zip.NewWriter(&raw)
			file, err := writer.Create("SKILL.md")
			require.NoError(t, err)
			_, err = file.Write([]byte(hubTestMarkdown))
			require.NoError(t, err)
			payload := []byte("x")
			header := &zip.FileHeader{
				Name: "data.txt", Method: zip.Store,
				CompressedSize64: uint64(len(payload)), UncompressedSize64: tc.size,
				CRC32: crc32.ChecksumIEEE(payload),
			}
			header.SetMode(0o600)
			file, err = writer.CreateRaw(header)
			require.NoError(t, err)
			_, err = file.Write(payload)
			require.NoError(t, err)
			require.NoError(t, writer.Close())

			// Ensure the fixture exercises ZIP64 metadata rather than failing ZIP parsing.
			archive, err := zip.NewReader(bytes.NewReader(raw.Bytes()), int64(raw.Len()))
			require.NoError(t, err)
			require.Equal(t, tc.size, archive.File[1].UncompressedSize64)
			_, err = parseSkillHubPackage(raw.Bytes())
			requireHubReason(t, err, "invalid_package")
		})
	}
}

func TestSkillHubPackageDecompressedTotalBoundary(t *testing.T) {
	chunk := bytes.Repeat([]byte("x"), 20<<20)
	buildZIP := func(extraByte bool) []byte {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.Create("SKILL.md")
		require.NoError(t, err)
		_, err = w.Write([]byte(hubTestMarkdown))
		require.NoError(t, err)
		for i := 0; i < 9; i++ {
			w, err = zw.Create(fmt.Sprintf("part-%d.txt", i))
			require.NoError(t, err)
			_, err = w.Write(chunk)
			require.NoError(t, err)
		}
		w, err = zw.Create("last.txt")
		require.NoError(t, err)
		lastLen := len(chunk) - len(hubTestMarkdown)
		if extraByte {
			lastLen++
		}
		_, err = w.Write(chunk[:lastLen])
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		return buf.Bytes()
	}

	_, err := parseSkillHubPackage(buildZIP(false))
	require.NoError(t, err, "exactly 200 MiB of decompressed content is allowed")
	_, err = parseSkillHubPackage(buildZIP(true))
	requireHubReason(t, err, "invalid_package")
	_, _, message := SkillHubHTTPError(err)
	require.Equal(t, "解压后超过200 MiB", message)
}

func TestSkillHubPackageRejectsControlCharactersInPaths(t *testing.T) {
	for _, name := range []string{"scripts/run\n.py", "scripts/run\x1b.py", "notes\x7f.md"} {
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		w, err := zw.Create("SKILL.md")
		require.NoError(t, err)
		_, err = w.Write([]byte(hubTestMarkdown))
		require.NoError(t, err)
		w, err = zw.Create(name)
		require.NoError(t, err)
		_, err = w.Write([]byte("x"))
		require.NoError(t, err)
		require.NoError(t, zw.Close())
		_, err = parseSkillHubPackage(buf.Bytes())
		require.Error(t, err, "%q must be rejected", name)
	}
}
