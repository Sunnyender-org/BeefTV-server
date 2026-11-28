package service

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const hubTestMarkdown = "---\nname: example\ndescription: A text planning skill.\n---\n# Plan\nAsk for the topic.\n"

func skillHubTestZIP(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	for name, data := range files {
		f, e := w.Create(name)
		require.NoError(t, e)
		_, e = f.Write([]byte(data))
		require.NoError(t, e)
	}
	require.NoError(t, w.Close())
	return b.Bytes()
}
func skillHubFixture(t *testing.T) *SkillHub {
	t.Helper()
	db, e := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "hub.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, e)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.SkillHubAuthorization{}, &model.SkillHubSubmission{}, &model.SkillHubRelease{}, &model.SkillHubIdempotency{}, &model.SkillHubReview{}))
	sqlDB, _ := db.DB()
	t.Cleanup(func() { sqlDB.Close() })
	for _, u := range []model.User{{Id: 1, Username: "author", AffCode: "hub-author", DisplayName: "Creator", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}, {Id: 2, Username: "other", AffCode: "hub-other", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}, {Id: 3, Username: "admin", AffCode: "hub-admin", Status: common.UserStatusEnabled, Role: common.RoleAdminUser}} {
		require.NoError(t, db.Create(&u).Error)
	}
	h := NewSkillHub(db, NewLocalObjectStore(t.TempDir()), "https://beeftv.app")
	h.Now = func() time.Time { return time.Unix(1792160000, 0) }
	return h
}
func hubMetadata() SkillHubMetadata {
	return SkillHubMetadata{Name: "Text planning", Description: "Make a text plan", License: "CC0-1.0", VersionLabel: "1.0.0", Requirements: []string{}, Showcase: []SkillHubShowcase{}}
}

func readyHubDraft(t *testing.T, h *SkillHub) SkillHubDraft {
	t.Helper()
	d, _, e := h.CreateDraft(1, hubMetadata(), hubID("create-"))
	require.NoError(t, e)
	d, e = h.Upload(context.Background(), d.SubmissionID, 1, d.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.NoError(t, e)
	d, e = h.Validate(context.Background(), d.SubmissionID, 1, d.Revision)
	require.NoError(t, e)
	return d
}
func requireHubReason(t *testing.T, e error, reason string) {
	t.Helper()
	require.Error(t, e)
	_, actual, _ := SkillHubHTTPError(e)
	require.Equal(t, reason, actual)
}
func TestSkillHubLifecycleRevisionReviewAndImmutableVersion(t *testing.T) {
	h := skillHubFixture(t)
	d := readyHubDraft(t, h)
	require.Equal(t, "ready_to_submit", d.Status)
	require.NotEmpty(t, d.PreviewDigest)
	_, e := h.Draft(d.SubmissionID, 2)
	requireHubReason(t, e, "not_found")
	_, e = h.Submit(context.Background(), d.SubmissionID, 1, d.Revision-1, d.PreviewDigest, "submit-123")
	requireHubReason(t, e, "revision_conflict")
	_, e = h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, "wrong", "submit-123")
	requireHubReason(t, e, "preview_changed")
	published, e := h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "submit-123")
	require.NoError(t, e)
	require.Equal(t, "published", published.Status)
	require.NotEmpty(t, published.ReleaseID)
	replay, e := h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "submit-123")
	require.NoError(t, e)
	require.Equal(t, published, replay)
	_, e = h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, "changed", "submit-123")
	requireHubReason(t, e, "idempotency_conflict")
	_, e = h.EditDraft(d.SubmissionID, 1, d.Revision, hubMetadata())
	requireHubReason(t, e, "draft_locked")
	b, v, e := h.Archive(context.Background(), d.SkillID, published.ReleaseID)
	require.NoError(t, e)
	require.Equal(t, d.ArchiveSHA256, hubHash(b))
	require.Equal(t, "Creator", v.Author)
	require.Equal(t, d.ContentHash, v.ContentHash)
	require.Nil(t, v.Review)
	_, e = h.Withdraw(d.SubmissionID, 1, d.Revision)
	requireHubReason(t, e, "already_published")
	// Updates create new published bytes while preserving the old version.
	m := hubMetadata()
	m.SkillID = d.SkillID
	m.VersionLabel = "1.1.0"
	next, _, e := h.CreateDraft(1, m, "new-version")
	require.NoError(t, e)
	next, e = h.Upload(context.Background(), next.SubmissionID, 1, next.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown + "\nUpdated.\n"}))
	require.NoError(t, e)
	next, e = h.Validate(context.Background(), next.SubmissionID, 1, next.Revision)
	require.NoError(t, e)
	next, e = h.Submit(context.Background(), next.SubmissionID, 1, next.Revision, next.PreviewDigest, "submit-next")
	require.NoError(t, e)
	require.Equal(t, "published", next.Status)
	old, _, e := h.Archive(context.Background(), d.SkillID, published.ReleaseID)
	require.NoError(t, e)
	require.Equal(t, b, old)
	catalog, e := h.Catalog("Text planning", 1, 20)
	require.NoError(t, e)
	items := catalog["items"].([]SkillHubReleaseView)
	require.Len(t, items, 1)
	require.Equal(t, next.ReleaseID, items[0].ReleaseID)
	require.NoError(t, h.Unlist(d.SkillID, next.ReleaseID, "bad update", 3))
	_, e = h.Release(d.SkillID, next.ReleaseID)
	requireHubReason(t, e, "not_found")
	_, e = h.Release(d.SkillID, published.ReleaseID)
	require.NoError(t, e)
}
func TestSkillHubPreviewMutationAndCreateIdempotency(t *testing.T) {
	h := skillHubFixture(t)
	m := hubMetadata()
	d, replay, e := h.CreateDraft(1, m, "create-same")
	require.NoError(t, e)
	require.False(t, replay)
	again, replay, e := h.CreateDraft(1, m, "create-same")
	require.NoError(t, e)
	require.True(t, replay)
	require.Equal(t, d.SubmissionID, again.SubmissionID)
	m.Name = "Changed"
	_, _, e = h.CreateDraft(1, m, "create-same")
	requireHubReason(t, e, "idempotency_conflict")
	d = readyHubDraft(t, h)
	oldDigest := d.PreviewDigest
	m = hubMetadata()
	m.Showcase = []SkillHubShowcase{{URL: "https://example.com/demo.png", Type: "image", Caption: "Sample"}}
	edited, e := h.EditDraft(d.SubmissionID, 1, d.Revision, m)
	require.NoError(t, e)
	require.Empty(t, edited.PreviewDigest)
	require.Greater(t, edited.Revision, d.Revision)
	_, e = h.Submit(context.Background(), d.SubmissionID, 1, edited.Revision, oldDigest, "submit-mutated")
	requireHubReason(t, e, "preview_changed")
	edited, e = h.Validate(context.Background(), d.SubmissionID, 1, edited.Revision)
	require.NoError(t, e)
	require.NotEqual(t, oldDigest, edited.PreviewDigest)
}
func TestSkillHubAuthorizationSeparationExpiryRevocationAndRetry(t *testing.T) {
	h := skillHubFixture(t)
	start, e := h.StartAuthorization("Codex test")
	require.NoError(t, e)
	device := start["deviceCode"].(string)
	code := start["userCode"].(string)
	require.NotContains(t, start["verificationUrl"], device)
	_, e = h.PollAuthorization(device)
	requireHubReason(t, e, "authorization_pending")
	_, e = h.PollAuthorization(device)
	requireHubReason(t, e, "slow_down")
	require.NoError(t, h.ApproveAuthorization(code, 1))
	requireHubReason(t, h.ApproveAuthorization(code, 2), "authorization_unavailable")
	now := h.Now()
	h.Now = func() time.Time { return now.Add(6 * time.Second) }
	token, e := h.PollAuthorization(device)
	require.NoError(t, e)
	bearer := token["accessToken"].(string)
	u, e := h.PublishingUser(bearer)
	require.NoError(t, e)
	require.Equal(t, 1, u.Id)
	_, e = h.PublishingUser("sk-inference-not-publishing")
	requireHubReason(t, e, "invalid_publishing_token")
	h.Now = func() time.Time { return now.Add(12 * time.Second) }
	retried, e := h.PollAuthorization(device)
	require.NoError(t, e)
	require.Equal(t, bearer, retried["accessToken"])
	var row model.SkillHubAuthorization
	require.NoError(t, h.DB.First(&row).Error)
	require.Equal(t, hubHash([]byte(bearer)), row.TokenHash)
	require.NotContains(t, hubJSON(row), bearer)
	require.NotContains(t, hubJSON(row), device)
	require.NoError(t, h.Revoke(bearer))
	_, e = h.PublishingUser(bearer)
	requireHubReason(t, e, "invalid_publishing_token")
	start, e = h.StartAuthorization("Second")
	require.NoError(t, e)
	require.NoError(t, h.ApproveAuthorization(start["userCode"].(string), 1))
	token, e = h.PollAuthorization(start["deviceCode"].(string))
	require.NoError(t, e)
	h.Now = func() time.Time { return now.Add(time.Hour) }
	_, e = h.PublishingUser(token["accessToken"].(string))
	requireHubReason(t, e, "invalid_publishing_token")
}
func TestSkillHubBoundedArchiveNegativeCases(t *testing.T) {
	tests := map[string]map[string]string{
		"traversal":   {"SKILL.md": hubTestMarkdown, "../secret.txt": "secret"},
		"absolute":    {"SKILL.md": hubTestMarkdown, "/bad.txt": "bad"},
		"backslash":   {"SKILL.md": hubTestMarkdown, "foo\\bad.txt": "bad"},
		"case":        {"SKILL.md": hubTestMarkdown, "skill.md": "collision"},
		"missing":     {"readme.md": "No skill"},
		"pem":         {"SKILL.md": hubTestMarkdown, "secret.txt": "-----BEGIN PRIVATE KEY-----"},
		"dotenv":      {"SKILL.md": hubTestMarkdown, ".env": "API_KEY=123"},
		"nested_env":  {"SKILL.md": hubTestMarkdown, "config/.env.local": "API_KEY=123"},
		"credentials": {"SKILL.md": hubTestMarkdown, "credentials.json": "{}"},
		"id_rsa":      {"SKILL.md": hubTestMarkdown, "id_rsa": "binary-or-der-key"},
		"id_ed25519":  {"SKILL.md": hubTestMarkdown, "keys/id_ed25519": "binary-or-der-key"},
		"id_dsa":      {"SKILL.md": hubTestMarkdown, "keys/id_dsa": "binary-or-der-key"},
		"id_ecdsa":    {"SKILL.md": hubTestMarkdown, "keys/id_ecdsa": "binary-or-der-key"},
		"key_ext":     {"SKILL.md": hubTestMarkdown, "keys/server.key": "binary-key"},
		"pem_ext":     {"SKILL.md": hubTestMarkdown, "keys/cert.pem": "binary-cert"},
		"p12_ext":     {"SKILL.md": hubTestMarkdown, "keys/store.p12": "pkcs12"},
		"pfx_ext":     {"SKILL.md": hubTestMarkdown, "keys/store.pfx": "pkcs12"},
		"jks_ext":     {"SKILL.md": hubTestMarkdown, "keys/store.jks": "java-keystore"},
		"keystore":    {"SKILL.md": hubTestMarkdown, "keys/app.keystore": "keystore"},
	}
	for name, files := range tests {
		t.Run(name, func(t *testing.T) {
			_, e := parseSkillHubPackage(skillHubTestZIP(t, files))
			requireHubReason(t, e, "invalid_package")
		})
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	header := &zip.FileHeader{Name: "SKILL.md", Method: zip.Store}
	header.SetMode(os.ModeSymlink | 0o600)
	w, e := zw.CreateHeader(header)
	require.NoError(t, e)
	_, _ = w.Write([]byte(hubTestMarkdown))
	require.NoError(t, zw.Close())
	_, e = parseSkillHubPackage(buf.Bytes())
	requireHubReason(t, e, "invalid_package")
}

func TestSkillHubAcceptsScriptsExecutablesLargeFilesAndExcludesNodeModules(t *testing.T) {
	h := skillHubFixture(t)
	largePayload := strings.Repeat("x", (2<<20)+1024)
	longDesc := strings.Repeat("述", 1024)
	md := "---\nname: script-skill\ndescription: " + longDesc + "\n---\n# Run\nUse scripts/run.py.\n"

	var raw bytes.Buffer
	zw := zip.NewWriter(&raw)
	addEntry := func(name string, mode os.FileMode, content []byte) {
		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		require.NoError(t, err)
		_, err = w.Write(content)
		require.NoError(t, err)
	}
	addEntry("SKILL.md", 0o644, []byte(md))
	addEntry("scripts/run.py", 0o755, []byte("#!/usr/bin/env python3\nprint('ok')\n"))
	addEntry("script/helper.sh", 0o755, []byte("#!/bin/sh\necho ok\n"))
	addEntry("assets/model.bin", 0o644, []byte{0x00, 0xff, 0xfe, 0x80})
	addEntry("assets/large.dat", 0o644, []byte(largePayload))
	addEntry("node_modules/pkg/index.js", 0o644, []byte("module.exports = {}"))
	addEntry("node_modules/pkg/auth.json", 0o644, []byte("{}"))
	addEntry("node_modules/dotenv/.env.example", 0o644, []byte("FOO=bar"))
	addEntry("__MACOSX/._private_key_helper.py", 0o644, []byte{0x00, 0x05, 0x16, 0x07})
	addEntry(".git/config", 0o644, []byte("[core]"))
	addEntry(".git/credentials.json", 0o644, []byte("{}"))
	require.NoError(t, zw.Close())

	m := hubMetadata()
	m.Description = longDesc
	d, _, e := h.CreateDraft(1, m, "create-script-skill")
	require.NoError(t, e)
	d, e = h.Upload(context.Background(), d.SubmissionID, 1, d.Revision, raw.Bytes())
	require.NoError(t, e)
	paths := make([]string, 0, len(d.Files))
	for _, f := range d.Files {
		paths = append(paths, f.Path)
	}
	require.Equal(t, []string{"SKILL.md", "assets/large.dat", "assets/model.bin", "script/helper.sh", "scripts/run.py"}, paths)

	d, e = h.Validate(context.Background(), d.SubmissionID, 1, d.Revision)
	require.NoError(t, e)
	published, e := h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "submit-script-skill")
	require.NoError(t, e)
	require.Equal(t, "published", published.Status)

	data, fileMeta, e := h.ReadFile(context.Background(), d.SkillID, published.ReleaseID, "assets/large.dat")
	require.NoError(t, e)
	require.Equal(t, int64(len(largePayload)), fileMeta.Size)
	require.Equal(t, largePayload, string(data))

	scriptData, _, e := h.ReadFile(context.Background(), d.SkillID, published.ReleaseID, "scripts/run.py")
	require.NoError(t, e)
	require.Contains(t, string(scriptData), "python3")

	archiveBytes, _, e := h.Archive(context.Background(), d.SkillID, published.ReleaseID)
	require.NoError(t, e)
	zr, e := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	require.NoError(t, e)
	for _, entry := range zr.File {
		require.Zero(t, entry.Mode()&0o111, "normalized archive entries keep 0600")
	}

	mTooLong := hubMetadata()
	mTooLong.Description = strings.Repeat("述", 1025)
	requireHubReason(t, validateHubMetadata(&mTooLong), "invalid_metadata")
}
func TestSkillHubHashNormalizationAndStoredTamper(t *testing.T) {
	raw := skillHubTestZIP(t, map[string]string{"outer/SKILL.md": hubTestMarkdown, "outer/refs/a.txt": "example"})
	p, e := parseSkillHubPackage(raw)
	require.NoError(t, e)
	p2, e := parseSkillHubPackage(skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown, "refs/a.txt": "example"}))
	require.NoError(t, e)
	require.Equal(t, p.ContentHash, p2.ContentHash)
	sum := sha256.Sum256([]byte("SKILL.md\x00" + hubTestMarkdown + "\x00refs/a.txt\x00example\x00"))
	require.Equal(t, hex.EncodeToString(sum[:]), p.ContentHash)
	h := skillHubFixture(t)
	d := readyHubDraft(t, h)
	var row model.SkillHubSubmission
	require.NoError(t, h.DB.First(&row, "id = ?", d.SubmissionID).Error)
	_, e = h.Store.Put(context.Background(), row.ObjectKey, strings.NewReader("tampered"), "application/zip")
	require.NoError(t, e)
	_, e = h.Validate(context.Background(), d.SubmissionID, 1, d.Revision)
	requireHubReason(t, e, "archive_integrity")
}
func TestSkillHubOfficialPackagesAreInstallableAndAttributed(t *testing.T) {
	h := skillHubFixture(t)
	catalog, e := h.Catalog("", 1, 20)
	require.NoError(t, e)
	items := catalog["items"].([]SkillHubReleaseView)
	require.Len(t, items, 6)
	for _, v := range items {
		b, release, e := h.Archive(context.Background(), v.SkillID, v.ReleaseID)
		require.NoError(t, e)
		p, e := parseSkillHubPackage(b)
		require.NoError(t, e)
		require.Equal(t, v.ContentHash, p.ContentHash)
		require.Equal(t, release.ArchiveSHA256, hubHash(b))
		require.Contains(t, p.SkillMarkdown, "CC0-1.0")
		require.Empty(t, v.Requirements)
		require.Empty(t, v.Showcase)
		r, _, e := h.Store.Get(context.Background(), "nonexistent")
		if e == nil {
			_, _ = io.Copy(io.Discard, r)
			r.Close()
			t.Fatal("unexpected public private object")
		}
	}
}

func TestSkillHubPackageFoldersCredentialsAndMetadataLimits(t *testing.T) {
	var raw bytes.Buffer
	zw := zip.NewWriter(&raw)
	dir := &zip.FileHeader{Name: "bundle/", Method: zip.Store}
	dir.SetMode(os.ModeDir | 0o755)
	_, e := zw.CreateHeader(dir)
	require.NoError(t, e)
	file, e := zw.Create("bundle/SKILL.md")
	require.NoError(t, e)
	_, _ = file.Write([]byte(hubTestMarkdown))
	notice, e := zw.Create("bundle/LICENSE")
	require.NoError(t, e)
	_, _ = notice.Write([]byte("CC0-1.0; author retains source attribution"))
	require.NoError(t, zw.Close())
	p, e := parseSkillHubPackage(raw.Bytes())
	require.NoError(t, e)
	require.Len(t, p.Files, 2)
	require.Equal(t, "LICENSE", p.Files[0].Path)
	for _, secret := range []string{"sk-" + strings.Repeat("A", 32), "ghp_" + strings.Repeat("a", 36), "AKIA" + strings.Repeat("A", 16), "-----BEGIN OPENSSH PRIVATE KEY-----"} {
		_, e = parseSkillHubPackage(skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown, "refs.txt": secret}))
		requireHubReason(t, e, "invalid_package")
	}
	m := hubMetadata()
	m.SourceURL = "https://user:secret@example.com/source"
	requireHubReason(t, validateHubMetadata(&m), "invalid_source")
	m = hubMetadata()
	m.Showcase = []SkillHubShowcase{{URL: "http://example.com/a.png", Type: "image"}}
	requireHubReason(t, validateHubMetadata(&m), "invalid_showcase")
}
func TestSkillHubCrossOwnerMutationAndVersionConflict(t *testing.T) {
	h := skillHubFixture(t)
	d := readyHubDraft(t, h)
	_, e := h.EditDraft(d.SubmissionID, 2, d.Revision, hubMetadata())
	requireHubReason(t, e, "not_found")
	_, e = h.Upload(context.Background(), d.SubmissionID, 2, d.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	requireHubReason(t, e, "not_found")
	_, e = h.Submit(context.Background(), d.SubmissionID, 2, d.Revision, d.PreviewDigest, "cross-owner")
	requireHubReason(t, e, "not_found")
	_, e = h.Withdraw(d.SubmissionID, 2, d.Revision)
	requireHubReason(t, e, "not_found")
	_, e = h.PrivateArchive(context.Background(), d.SubmissionID, 2, false)
	requireHubReason(t, e, "not_found")
	d, e = h.Submit(context.Background(), d.SubmissionID, 1, d.Revision, d.PreviewDigest, "submit-first")
	require.NoError(t, e)
	require.Equal(t, "published", d.Status)
	m := hubMetadata()
	m.SkillID = d.SkillID
	_, _, e = h.CreateDraft(2, m, "steal-skill")
	requireHubReason(t, e, "not_found")
	next, _, e := h.CreateDraft(1, m, "same-version")
	require.NoError(t, e)
	next, e = h.Upload(context.Background(), next.SubmissionID, 1, next.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": hubTestMarkdown}))
	require.NoError(t, e)
	next, e = h.Validate(context.Background(), next.SubmissionID, 1, next.Revision)
	require.NoError(t, e)
	_, e = h.Submit(context.Background(), next.SubmissionID, 1, next.Revision, next.PreviewDigest, "submit-conflict")
	requireHubReason(t, e, "version_exists")
	fresh, e := h.Draft(next.SubmissionID, 1)
	require.NoError(t, e)
	require.Equal(t, "ready_to_submit", fresh.Status)
}
