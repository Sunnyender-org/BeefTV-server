package service

import (
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type ObjectKind uint8

const (
	ObjectKindUnspecified ObjectKind = iota
	ObjectKindTransientImage
	ObjectKindTransientImageJob
	ObjectKindArtifactImage
	ObjectKindArtifactSource
	ObjectKindArtifactFile
	ObjectKindTransientVideo
	ObjectKindImageReceipt
	ObjectKindSkillPackage
	ObjectKindEcosystemPackage
)

const (
	objectIDHexLength = 32

	prefixTransientImage    = "transient/image/v1/"
	prefixTransientImageJob = "transient/image-job/v1/"
	prefixArtifactImage     = "artifact/image/v1/"
	prefixArtifactSource    = "artifact/source/v1/"
	prefixArtifactFile      = "artifact/file/v1/"
	// prefixTransientVideo is the managed delivery prefix. Archived user works,
	// including online-experience videos, use artifact/file (or image) keys
	// via BuildArtifactStorageKey and must never be stored under this prefix.
	prefixTransientVideo = "transient/video/v1/"
	prefixImageReceipt   = "receipt/image/v1/"
)

func objectKindPrefix(kind ObjectKind) (string, error) {
	switch kind {
	case ObjectKindTransientImage:
		return prefixTransientImage, nil
	case ObjectKindTransientImageJob:
		return prefixTransientImageJob, nil
	case ObjectKindArtifactImage:
		return prefixArtifactImage, nil
	case ObjectKindArtifactSource:
		return prefixArtifactSource, nil
	case ObjectKindArtifactFile:
		return prefixArtifactFile, nil
	case ObjectKindTransientVideo:
		return prefixTransientVideo, nil
	case ObjectKindImageReceipt:
		return prefixImageReceipt, nil
	case ObjectKindSkillPackage:
		return "skillhub/package/v1/", nil
	case ObjectKindEcosystemPackage:
		return "ecosystem/package/v1/", nil
	default:
		return "", fmt.Errorf("unsupported object kind")
	}
}

func BuildOpaqueObjectKey(kind ObjectKind, objectID []byte) (string, error) {
	if len(objectID) != 16 {
		return "", fmt.Errorf("invalid object id")
	}
	prefix, err := objectKindPrefix(kind)
	if err != nil {
		return "", err
	}
	return prefix + hex.EncodeToString(objectID), nil
}

func ParseObjectKey(key string) (ObjectKind, []byte, error) {
	key = strings.TrimSpace(key)
	if key == "" || strings.Contains(key, "..") || strings.Contains(key, "\\") || strings.HasPrefix(key, "/") {
		return ObjectKindUnspecified, nil, fmt.Errorf("invalid object key")
	}
	kinds := []ObjectKind{
		ObjectKindTransientImage,
		ObjectKindTransientImageJob,
		ObjectKindArtifactImage,
		ObjectKindArtifactSource,
		ObjectKindArtifactFile,
		ObjectKindTransientVideo,
		ObjectKindImageReceipt,
		ObjectKindSkillPackage,
		ObjectKindEcosystemPackage,
	}
	for _, kind := range kinds {
		prefix, _ := objectKindPrefix(kind)
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		idHex := strings.TrimPrefix(key, prefix)
		idHex = strings.TrimPrefix(idHex, "cos-object/")
		if kind == ObjectKindTransientVideo && common.IsCOSPrimaryVideoKey(key) {
			idHex = strings.TrimPrefix(key, common.COSPrimaryVideoPrefix)
		}
		if len(idHex) != objectIDHexLength || strings.Contains(idHex, "/") {
			return ObjectKindUnspecified, nil, fmt.Errorf("invalid object key")
		}
		objectID, err := hex.DecodeString(idHex)
		if err != nil || len(objectID) != 16 {
			return ObjectKindUnspecified, nil, fmt.Errorf("invalid object key")
		}
		return kind, objectID, nil
	}
	return ObjectKindUnspecified, nil, fmt.Errorf("invalid object key")
}

// Generic COS objects have a distinct marker from the existing COS video bucket.
// Backend choice is persisted in the key and never inferred from a runtime flag.
func BuildCOSObjectKey(kind ObjectKind, objectID []byte) (string, error) {
	key, err := BuildOpaqueObjectKey(kind, objectID)
	if err != nil {
		return "", err
	}
	prefix, _ := objectKindPrefix(kind)
	return prefix + "cos-object/" + strings.TrimPrefix(key, prefix), nil
}

func isCOSObjectKey(key string) bool {
	kind, _, err := ParseObjectKey(key)
	if err != nil {
		return false
	}
	prefix, _ := objectKindPrefix(kind)
	return strings.HasPrefix(key, prefix+"cos-object/")
}

func ArtifactObjectKind(artifactType string) ObjectKind {
	switch strings.ToLower(strings.TrimSpace(artifactType)) {
	case "image":
		return ObjectKindArtifactImage
	case "video":
		// Durable video works share the artifact file prefix. Do not map them
		// onto ObjectKindTransientVideo (transient/video/v1/).
		return ObjectKindArtifactFile
	default:
		return ObjectKindArtifactFile
	}
}
