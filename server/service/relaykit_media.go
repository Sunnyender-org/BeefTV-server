package service

import "github.com/QuantumNous/new-api/relay/kitbridge"

func init() {
	kitbridge.ConfigureMedia(GetBase64Data, DecodeBase64FileData)
}
