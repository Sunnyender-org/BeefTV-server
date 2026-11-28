package model

import "github.com/QuantumNous/new-api/common"

// CompareAndSwapExternalArtifactLocator preserves concurrent deletion and an
// intervening migration. No asset identity or accounting field is rewritten.
func CompareAndSwapExternalArtifactLocator(existing *Artifact, storageKey, metadataJSON string) (bool, error) {
	if existing == nil || existing.ID == 0 || existing.Type != ArtifactTypeExternal || existing.Status != ArtifactStatusReady {
		return false, nil
	}
	result := DB.Model(&Artifact{}).Where("id = ? AND user_id = ? AND public_id = ? AND type = ? AND status = ? AND external_ref = ? AND storage_key = ? AND metadata_json = ? AND mime_type = ? AND size_bytes = ? AND filename = ?", existing.ID, existing.UserId, existing.PublicID, ArtifactTypeExternal, ArtifactStatusReady, existing.ExternalRef, existing.StorageKey, existing.MetadataJSON, existing.MimeType, existing.SizeBytes, existing.Filename).
		Updates(map[string]any{"storage_key": storageKey, "metadata_json": metadataJSON, "updated_at": common.GetTimestamp()})
	return result.RowsAffected == 1, result.Error
}
