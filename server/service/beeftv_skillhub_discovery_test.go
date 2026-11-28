package service

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSkillHubDiscoveryCreatorQueriesAndTargets(t *testing.T) {
	h := skillHubFixture(t)
	queries := []struct{ query, skill string }{
		{"分镜", "official-storyboard-text"}, {"storyboard", "official-storyboard-text"},
		{"镜头规划", "official-storyboard-text"}, {"采访", "official-interview-outline"},
		{"访谈", "official-interview-outline"}, {"interview", "official-interview-outline"},
		{"素材盘点", "official-material-inventory"}, {"asset inventory", "official-material-inventory"},
		{"漫剧", "novel-to-manju-agent"}, {"参考图", "ai-drama-reference-art"},
		{"Seedance", "seedance-clip-writer"}, {"lucky加一", "novel-to-manju-agent"},
		{"不存在的Python自动剪辑", ""}, {"%_", ""},
	}
	for _, tc := range queries {
		t.Run(tc.query, func(t *testing.T) {
			result, err := h.Search(tc.query, 1, 3, SkillHubTarget{Target: "codex"})
			require.NoError(t, err)
			if tc.skill == "" {
				require.Empty(t, result.Items)
				return
			}
			require.NotEmpty(t, result.Items)
			require.Equal(t, tc.skill, result.Items[0].SkillID)
			require.NotEmpty(t, result.Items[0].ReleaseID)
			require.Equal(t, "supported", result.Items[0].Compatibility.Status)
			require.Equal(t, "unverified", result.Items[0].Verification)
		})
	}
	_, err := h.Search("", 1, 3, SkillHubTarget{Target: "guessed-host"})
	requireHubReason(t, err, "invalid_target")
	_, err = h.Search(strings.Repeat("x", 201), 1, 3, SkillHubTarget{})
	requireHubReason(t, err, "query_too_long")
}

func publishHubDiscoveryFixture(t *testing.T, h *SkillHub, metadata SkillHubMetadata, text string) SkillHubDraft {
	t.Helper()
	draft, _, err := h.CreateDraft(1, metadata, hubID("create-"))
	require.NoError(t, err)
	draft, err = h.Upload(context.Background(), draft.SubmissionID, 1, draft.Revision, skillHubTestZIP(t, map[string]string{"SKILL.md": text, "references/example.txt": "Example reference"}))
	require.NoError(t, err)
	draft, err = h.Validate(context.Background(), draft.SubmissionID, 1, draft.Revision)
	require.NoError(t, err)
	draft, err = h.Submit(context.Background(), draft.SubmissionID, 1, draft.Revision, draft.PreviewDigest, hubID("submit-"))
	require.NoError(t, err)
	return draft
}

func TestSkillHubDiscoveryReviewedAliasesCapabilitiesAndPinnedFiles(t *testing.T) {
	h := skillHubFixture(t)
	metadata := hubMetadata()
	metadata.Tags = []string{"分镜工具"}
	metadata.Aliases = []string{"镜头接入", "shot integration"}
	metadata.Requirements = []string{"beeftv.canvas"}
	v1 := publishHubDiscoveryFixture(t, h, metadata, hubTestMarkdown)
	result, err := h.Search("镜头接入", 1, 10, SkillHubTarget{Target: "codex"})
	require.NoError(t, err)
	require.Len(t, result.Items, 1)
	require.Equal(t, "unsupported", result.Items[0].Compatibility.Status)
	require.Contains(t, result.Items[0].Compatibility.Reasons, "missing_capability:beeftv.canvas")
	available, err := h.DiscoverRelease(v1.SkillID, v1.ReleaseID, SkillHubTarget{Target: "beeftv", Capabilities: []string{"beeftv.canvas"}})
	require.NoError(t, err)
	require.Equal(t, "supported", available.Compatibility.Status)
	require.Equal(t, "unverified", available.Verification)
	require.Equal(t, metadata.Aliases, available.Release.Aliases)
	metadata.SkillID = v1.SkillID
	metadata.VersionLabel = "2.0.0"
	v2 := publishHubDiscoveryFixture(t, h, metadata, strings.ReplaceAll(hubTestMarkdown, "Ask for the topic.", "Version two."))
	latest, err := h.Search("镜头接入", 1, 10, SkillHubTarget{})
	require.NoError(t, err)
	require.Equal(t, v2.ReleaseID, latest.Items[0].ReleaseID)
	old, file, err := h.ReadFile(context.Background(), v1.SkillID, v1.ReleaseID, "SKILL.md")
	require.NoError(t, err)
	require.Equal(t, hubTestMarkdown, string(old))
	require.Equal(t, hubHash(old), file.SHA256)
	_, _, err = h.ReadFile(context.Background(), v1.SkillID, "unknown", "SKILL.md")
	requireHubReason(t, err, "not_found")
	for _, name := range []string{"../SKILL.md", "/SKILL.md", "references/../SKILL.md", "references\\example.txt", "SKILL.md\x00"} {
		_, _, err = h.ReadFile(context.Background(), v1.SkillID, v1.ReleaseID, name)
		requireHubReason(t, err, "invalid_file_path")
	}
	_, _, err = h.ReadFile(context.Background(), v1.SkillID, v1.ReleaseID, "not-in-manifest.txt")
	requireHubReason(t, err, "not_found")
	require.NoError(t, h.Unlist(v1.SkillID, v1.ReleaseID, "Withdraw distribution", 3))
	_, _, err = h.ReadFile(context.Background(), v1.SkillID, v1.ReleaseID, "SKILL.md")
	requireHubReason(t, err, "not_found")
}

func TestSkillHubDiscoveryUnpublishedAndUnknownClientVersion(t *testing.T) {
	h := skillHubFixture(t)
	draft := readyHubDraft(t, h)
	result, err := h.Search("Text planning", 1, 20, SkillHubTarget{})
	require.NoError(t, err)
	require.Empty(t, result.Items)
	_, _, err = h.ReadFile(context.Background(), draft.SkillID, draft.SubmissionID, "SKILL.md")
	requireHubReason(t, err, "not_found")
	require.Equal(t, "unverified", SkillHubCheckCompatibility(SkillHubReleaseView{MinClientVersion: "9.0.0"}, SkillHubTarget{Target: "beeftv"}).Status)
	metadata := hubMetadata()
	metadata.Aliases = []string{strings.Repeat("x", 81)}
	requireHubReason(t, validateHubMetadata(&metadata), "invalid_search_metadata")
}
