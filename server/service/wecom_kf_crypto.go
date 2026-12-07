package service

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
)

// WeCom uses PKCS#7 with a 32-byte padding block, even though AES blocks are 16 bytes.
func DecryptWeComCallback(token, key, corpID, signature, timestamp, nonce, encrypted string) ([]byte, error) {
	invalid := errors.New("invalid callback")
	if token == "" || corpID == "" || len(key) != 43 || timestamp == "" || nonce == "" {
		return nil, invalid
	}
	parts := []string{token, timestamp, nonce, encrypted}
	sort.Strings(parts)
	hash := sha1.Sum([]byte(strings.Join(parts, "")))
	expected := hex.EncodeToString(hash[:])
	if subtle.ConstantTimeCompare([]byte(expected), []byte(signature)) != 1 {
		return nil, invalid
	}
	k, err := base64.StdEncoding.DecodeString(key + "=")
	if err != nil || len(k) != 32 {
		return nil, invalid
	}
	data, err := base64.StdEncoding.DecodeString(encrypted)
	if err != nil || len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, invalid
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, invalid
	}
	cipher.NewCBCDecrypter(block, k[:aes.BlockSize]).CryptBlocks(data, data)
	pad := int(data[len(data)-1])
	if pad < 1 || pad > 32 || pad > len(data) {
		return nil, invalid
	}
	if !bytes.Equal(data[len(data)-pad:], bytes.Repeat([]byte{byte(pad)}, pad)) {
		return nil, invalid
	}
	data = data[:len(data)-pad]
	if len(data) < 20 {
		return nil, invalid
	}
	n := uint64(binary.BigEndian.Uint32(data[16:20]))
	if n > uint64(len(data)-20) {
		return nil, invalid
	}
	end := 20 + int(n)
	if subtle.ConstantTimeCompare(data[end:], []byte(corpID)) != 1 {
		return nil, invalid
	}
	return data[20:end], nil
}
