package service

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

type SkillHubAttestation struct {
	Algorithm string `json:"algorithm"`
	KeyID     string `json:"keyId"`
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

func skillHubSigningKey() (ed25519.PrivateKey, error) {
	if os.Getenv("BEEFTV_SKILLHUB_SIGNING_KEY") != "" {
		return nil, fmt.Errorf("skillhub signing key must use a restricted file")
	}
	if strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_SIGNING_KEY_FILE")) == "" {
		return nil, nil
	}
	raw, e := common.ReadRestrictedSecretFile("BEEFTV_SKILLHUB_SIGNING_KEY", "BEEFTV_SKILLHUB_SIGNING_KEY_FILE")
	if e != nil {
		return nil, fmt.Errorf("skillhub signing key file is unavailable")
	}
	b, e := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if e != nil {
		return nil, fmt.Errorf("skillhub signing key must be base64")
	}
	if len(b) == ed25519.SeedSize {
		return ed25519.NewKeyFromSeed(b), nil
	}
	if len(b) == ed25519.PrivateKeySize {
		return ed25519.NewKeyFromSeed(b[:ed25519.SeedSize]), nil
	}
	return nil, fmt.Errorf("skillhub signing key must be an Ed25519 seed")
}
func (h *SkillHub) Attest(v SkillHubReleaseView) (SkillHubReleaseView, error) {
	key, e := skillHubSigningKey()
	if e != nil {
		return v, e
	}
	if key == nil {
		return v, nil
	}
	v.Attestation = nil
	b, e := common.Marshal(v)
	if e != nil {
		return v, e
	}
	pub := key.Public().(ed25519.PublicKey)
	v.Attestation = &SkillHubAttestation{Algorithm: "Ed25519", KeyID: hubHash(pub)[:16], Payload: base64.StdEncoding.EncodeToString(b), Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, b))}
	return v, nil
}
func (h *SkillHub) Trust() (map[string]any, error) {
	key, e := skillHubSigningKey()
	if e != nil {
		return nil, e
	}
	keys := []map[string]string{}
	if key != nil {
		pub := key.Public().(ed25519.PublicKey)
		keys = append(keys, map[string]string{"keyId": hubHash(pub)[:16], "algorithm": "Ed25519", "publicKey": base64.StdEncoding.EncodeToString(pub)})
	}
	return map[string]any{"keys": keys, "purpose": "beeftv.skillhub.release.v1"}, nil
}
