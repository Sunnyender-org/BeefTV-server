package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const SkillHubPrefix = "/api/beeftv/skillhub/v1"
const SkillHubMaxArchiveBytes int64 = 100 << 20
const SkillHubMaxExpandedBytes int64 = 200 << 20
const SkillHubMaxDescriptionRunes = 1024
const skillHubScope = "draft:write submission:read submission:submit"

type SkillHubError struct {
	Status          int
	Reason, Message string
}

func (e *SkillHubError) Error() string { return e.Message }
func hubError(status int, reason, message string) error {
	return &SkillHubError{status, reason, message}
}
func hubConflict() error {
	return hubError(409, "revision_conflict", "稿件已变更，请重新读取后操作")
}
func hubNotFound() error { return hubError(404, "not_found", "内容不存在") }
func hubID(prefix string) string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(b)
}
func hubHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func hubJSON(v any) string {
	b, err := common.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}
func hubTime(v int64) string { return time.Unix(v, 0).UTC().Format(time.RFC3339) }
func hubDBError(err error) error {
	if err == gorm.ErrRecordNotFound {
		return hubNotFound()
	}
	return err
}

type SkillHubFile struct {
	Path     string `json:"path"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
	MIMEType string `json:"mimeType"`
}
type SkillHubShowcase struct {
	URL     string `json:"url"`
	Type    string `json:"type"`
	Caption string `json:"caption"`
}
type SkillHubMetadata struct {
	SkillID          string             `json:"skillId,omitempty"`
	Name             string             `json:"name"`
	Description      string             `json:"description"`
	License          string             `json:"license"`
	SourceURL        string             `json:"sourceUrl"`
	VersionLabel     string             `json:"versionLabel"`
	Requirements     []string           `json:"requirements"`
	RequirementNotes string             `json:"requirementNotes,omitempty"`
	Showcase         []SkillHubShowcase `json:"showcase"`
	MinClientVersion string             `json:"minClientVersion"`
	Tags             []string           `json:"tags,omitempty"`
	Aliases          []string           `json:"aliases,omitempty"`
}
type SkillHubDraft struct {
	Author        string           `json:"author"`
	SubmissionID  string           `json:"submissionId"`
	SkillID       string           `json:"skillId"`
	Revision      int              `json:"revision"`
	Status        string           `json:"status"`
	Metadata      SkillHubMetadata `json:"metadata"`
	Files         []SkillHubFile   `json:"files"`
	Warnings      []string         `json:"warnings"`
	ContentHash   string           `json:"contentHash"`
	ArchiveSHA256 string           `json:"archiveSha256"`
	ArchiveBytes  int64            `json:"archiveBytes"`
	PreviewDigest string           `json:"previewDigest"`
	ReleaseID     string           `json:"releaseId,omitempty"`
	ReviewReason  string           `json:"reviewReason,omitempty"`
	CreatedAt     string           `json:"createdAt"`
	UpdatedAt     string           `json:"updatedAt"`
}
type SkillHubTrialSummary struct {
	Scenario       string `json:"scenario"`
	Target         string `json:"target"`
	RuntimeVersion string `json:"runtimeVersion"`
	Model          string `json:"model"`
	Conclusion     string `json:"conclusion"`
	TestedAt       string `json:"testedAt"`
}
type SkillHubPublicReview struct {
	ReviewedAt    string                 `json:"reviewedAt"`
	Revision      int                    `json:"revision"`
	ContentHash   string                 `json:"contentHash"`
	ArchiveSHA256 string                 `json:"archiveSha256"`
	PreviewDigest string                 `json:"previewDigest"`
	Trials        []SkillHubTrialSummary `json:"trials"`
}
func skillHubVerification(_ SkillHubReleaseView, _ string) string {
	return "unverified"
}

type SkillHubReleaseView struct {
	Attestation      *SkillHubAttestation  `json:"attestation,omitempty"`
	SkillID          string                `json:"skillId"`
	ReleaseID        string                `json:"releaseId"`
	VersionLabel     string                `json:"versionLabel"`
	Name             string                `json:"name"`
	Description      string                `json:"description"`
	Author           string                `json:"author"`
	License          string                `json:"license"`
	SourceURL        string                `json:"sourceUrl"`
	ContentHash      string                `json:"contentHash"`
	ArchiveSHA256    string                `json:"archiveSha256"`
	ArchiveBytes     int64                 `json:"archiveBytes"`
	Files            []SkillHubFile        `json:"files"`
	Requirements     []string              `json:"requirements"`
	RequirementNotes string                `json:"requirementNotes,omitempty"`
	Showcase         []SkillHubShowcase    `json:"showcase"`
	MinClientVersion string                `json:"minClientVersion"`
	DownloadURL      string                `json:"downloadUrl"`
	PublishedAt      string                `json:"publishedAt"`
	Tags             []string              `json:"tags,omitempty"`
	Aliases          []string              `json:"aliases,omitempty"`
	Review           *SkillHubPublicReview `json:"review,omitempty"`
}
type SkillHub struct {
	DB     *gorm.DB
	Store  ObjectStore
	Now    func() time.Time
	WebURL string
}

func NewSkillHub(db *gorm.DB, store ObjectStore, webURL string) *SkillHub {
	return &SkillHub{db, store, time.Now, webURL}
}
func (h *SkillHub) now() int64 { return h.Now().Unix() }
func SkillHubHTTPError(err error) (int, string, string) {
	if e, ok := err.(*SkillHubError); ok {
		return e.Status, e.Reason, e.Message
	}
	return http.StatusInternalServerError, "internal_error", "服务暂时不可用，请稍后重试"
}
