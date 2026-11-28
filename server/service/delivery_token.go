package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
)

const (
	proxyTokenVersionByte        byte = 0x02
	workerTokenVersionByte       byte = 0x01
	proxyTokenDomain                  = "v2"
	workerTokenDomain                 = "w1"
	proxyTokenPrefix                  = "v2."
	deliveryNamespaceGPTImage         = "gpt_image"
	deliveryNamespaceChatGPTWeb       = "chatgpt_web"
	deliveryNamespaceOpenAIImage      = "openai_image"
	maxDeliveryKeyIDLength            = 16
)

type WorkerDisposition byte

const (
	WorkerDispositionInline WorkerDisposition = iota
	WorkerDispositionAttachment
)

type DeliveryKeyring struct {
	currentID string
	keys      map[string][]byte
}

type ProxyV2Claims struct {
	COS          bool
	Namespace    string
	Kind         ObjectKind
	ObjectID     []byte
	Expiry       time.Time
	DigestPrefix []byte
	KeyID        string
}

type WorkerClaims struct {
	Kind        ObjectKind
	ObjectID    []byte
	Expiry      time.Time
	Disposition WorkerDisposition
	KeyID       string
}

func (k *DeliveryKeyring) String() string {
	return "DeliveryKeyring{redacted}"
}

func (k *DeliveryKeyring) CurrentID() string {
	if k == nil {
		return ""
	}
	return k.currentID
}

func (k *DeliveryKeyring) lookup(kid string) ([]byte, bool) {
	if k == nil {
		return nil, false
	}
	key, ok := k.keys[kid]
	return key, ok
}

func NewDeliveryKeyringForTest(current []byte, previous []byte) (*DeliveryKeyring, error) {
	keyring := &DeliveryKeyring{keys: map[string][]byte{}, currentID: "k1"}
	if len(current) < minimumDeliveryKeyBytes {
		return nil, fmt.Errorf("delivery signing key is too short")
	}
	keyring.keys["k1"] = append([]byte(nil), current...)
	if len(previous) > 0 {
		if len(previous) < minimumDeliveryKeyBytes {
			return nil, fmt.Errorf("delivery signing key is too short")
		}
		keyring.keys["k0"] = append([]byte(nil), previous...)
	}
	return keyring, nil
}

func parseDeliveryKeyring(content string) (*DeliveryKeyring, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("delivery signing key is empty")
	}
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	keyring := &DeliveryKeyring{keys: make(map[string][]byte, 2)}
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		kid, key, err := parseDeliveryKeyLine(line, len(keyring.keys) == 0)
		if err != nil {
			return nil, err
		}
		if _, exists := keyring.keys[kid]; exists {
			return nil, fmt.Errorf("delivery signing key id is duplicated")
		}
		if keyring.currentID == "" {
			keyring.currentID = kid
		}
		keyring.keys[kid] = key
		if len(keyring.keys) > 2 {
			return nil, fmt.Errorf("delivery signing key file may contain at most current and previous keys")
		}
	}
	if keyring.currentID == "" {
		return nil, fmt.Errorf("delivery signing key is empty")
	}
	return keyring, nil
}

func parseDeliveryKeyLine(line string, first bool) (string, []byte, error) {
	if idx := strings.IndexByte(line, '='); idx > 0 {
		kid := line[:idx]
		if !validDeliveryKeyID(kid) {
			return "", nil, fmt.Errorf("delivery signing key id is invalid")
		}
		decoded, err := decodeDeliveryKeyMaterial(line[idx+1:])
		if err != nil {
			return "", nil, err
		}
		return kid, decoded, nil
	}
	if !first {
		return "", nil, fmt.Errorf("delivery signing key file has invalid format")
	}
	decoded, err := decodeDeliveryKeyMaterial(line)
	if err != nil {
		return "", nil, err
	}
	return "k1", decoded, nil
}

func decodeDeliveryKeyMaterial(raw string) ([]byte, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("delivery signing key is empty")
	}
	if decoded, err := base64.RawURLEncoding.DecodeString(raw); err == nil && len(decoded) >= minimumDeliveryKeyBytes {
		return decoded, nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) >= minimumDeliveryKeyBytes {
		return decoded, nil
	}
	if len(raw) >= minimumDeliveryKeyBytes {
		return []byte(raw), nil
	}
	return nil, fmt.Errorf("delivery signing key is too short")
}

const minimumDeliveryKeyBytes = 32

func validDeliveryKeyID(kid string) bool {
	if kid == "" || len(kid) > maxDeliveryKeyIDLength {
		return false
	}
	for _, r := range kid {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' {
			return false
		}
	}
	return true
}

func LooksLikeV2ImageProxyToken(token string) bool {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, proxyTokenPrefix) {
		return false
	}
	return len(strings.Split(token, ".")) == 4
}

func EncodeProxyV2Token(keyring *DeliveryKeyring, claims ProxyV2Claims) (string, error) {
	if keyring == nil {
		return "", fmt.Errorf("delivery signing key is not configured")
	}
	nsID, err := namespaceID(claims.Namespace)
	if err != nil {
		return "", err
	}
	if err := validateObjectID(claims.ObjectID); err != nil {
		return "", err
	}
	if len(claims.DigestPrefix) != 8 {
		return "", fmt.Errorf("invalid digest prefix")
	}
	if _, err := objectKindPrefix(claims.Kind); err != nil {
		return "", err
	}
	expUnix, ok := common.SafeInt64ToUint64(claims.Expiry.Unix())
	if !ok {
		return "", fmt.Errorf("invalid token expiry")
	}
	kid := keyring.currentID
	key, ok := keyring.lookup(kid)
	if !ok {
		return "", fmt.Errorf("delivery signing key is not configured")
	}
	payload := make([]byte, 35)
	payload[0] = proxyTokenVersionByte
	if claims.COS {
		payload[0] = 0x03
	}
	payload[1] = nsID
	payload[2] = byte(claims.Kind)
	copy(payload[3:19], claims.ObjectID)
	binary.BigEndian.PutUint64(payload[19:27], expUnix)
	copy(payload[27:35], claims.DigestPrefix)
	mac := signDeliveryToken(key, proxyTokenDomain, kid, payload)
	return proxyTokenPrefix +
		base64.RawURLEncoding.EncodeToString(payload) + "." +
		kid + "." +
		base64.RawURLEncoding.EncodeToString(mac), nil
}

func DecodeProxyV2Token(keyring *DeliveryKeyring, token string) (ProxyV2Claims, error) {
	var claims ProxyV2Claims
	token = strings.TrimSpace(token)
	if !LooksLikeV2ImageProxyToken(token) {
		return claims, fmt.Errorf("invalid token")
	}
	parts := strings.Split(token, ".")
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(payload) != 35 || (payload[0] != proxyTokenVersionByte && payload[0] != 0x03) {
		return claims, fmt.Errorf("invalid token")
	}
	kid := parts[2]
	providedMAC, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil {
		return claims, fmt.Errorf("invalid token")
	}
	key, ok := keyring.lookup(kid)
	if !ok {
		return claims, fmt.Errorf("invalid token")
	}
	want := signDeliveryToken(key, proxyTokenDomain, kid, payload)
	if !hmac.Equal(providedMAC, want) {
		return claims, fmt.Errorf("invalid token")
	}
	ns, err := namespaceName(payload[1])
	if err != nil {
		return claims, fmt.Errorf("invalid token")
	}
	kind := ObjectKind(payload[2])
	if _, err := objectKindPrefix(kind); err != nil {
		return claims, fmt.Errorf("invalid token")
	}
	expUnix, ok := common.SafeUint64ToInt64(binary.BigEndian.Uint64(payload[19:27]))
	if !ok {
		return claims, fmt.Errorf("invalid token")
	}
	claims = ProxyV2Claims{
		COS:          payload[0] == 0x03,
		Namespace:    ns,
		Kind:         kind,
		ObjectID:     append([]byte(nil), payload[3:19]...),
		Expiry:       time.Unix(expUnix, 0).UTC(),
		DigestPrefix: append([]byte(nil), payload[27:35]...),
		KeyID:        kid,
	}
	return claims, nil
}

func EncodeWorkerToken(keyring *DeliveryKeyring, claims WorkerClaims) (string, error) {
	if keyring == nil {
		return "", fmt.Errorf("delivery signing key is not configured")
	}
	if err := validateObjectID(claims.ObjectID); err != nil {
		return "", err
	}
	if _, err := objectKindPrefix(claims.Kind); err != nil {
		return "", err
	}
	if claims.Disposition != WorkerDispositionInline && claims.Disposition != WorkerDispositionAttachment {
		return "", fmt.Errorf("invalid delivery mode")
	}
	expUnix, ok := common.SafeInt64ToUint64(claims.Expiry.Unix())
	if !ok {
		return "", fmt.Errorf("invalid token expiry")
	}
	kid := keyring.currentID
	key, ok := keyring.lookup(kid)
	if !ok {
		return "", fmt.Errorf("delivery signing key is not configured")
	}
	payload := make([]byte, 27)
	payload[0] = workerTokenVersionByte
	payload[1] = byte(claims.Kind)
	copy(payload[2:18], claims.ObjectID)
	binary.BigEndian.PutUint64(payload[18:26], expUnix)
	payload[26] = byte(claims.Disposition)
	mac := signDeliveryToken(key, workerTokenDomain, kid, payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + kid + "." + base64.RawURLEncoding.EncodeToString(mac), nil
}

func DecodeWorkerToken(keyring *DeliveryKeyring, token string) (WorkerClaims, error) {
	var claims WorkerClaims
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return claims, fmt.Errorf("invalid token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(payload) != 27 || payload[0] != workerTokenVersionByte {
		return claims, fmt.Errorf("invalid token")
	}
	kid := parts[1]
	providedMAC, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return claims, fmt.Errorf("invalid token")
	}
	key, ok := keyring.lookup(kid)
	if !ok {
		return claims, fmt.Errorf("invalid token")
	}
	want := signDeliveryToken(key, workerTokenDomain, kid, payload)
	if !hmac.Equal(providedMAC, want) {
		return claims, fmt.Errorf("invalid token")
	}
	kind := ObjectKind(payload[1])
	if _, err := objectKindPrefix(kind); err != nil {
		return claims, fmt.Errorf("invalid token")
	}
	expUnix, ok := common.SafeUint64ToInt64(binary.BigEndian.Uint64(payload[18:26]))
	if !ok {
		return claims, fmt.Errorf("invalid token")
	}
	disposition := WorkerDisposition(payload[26])
	if disposition != WorkerDispositionInline && disposition != WorkerDispositionAttachment {
		return claims, fmt.Errorf("invalid token")
	}
	claims = WorkerClaims{
		Kind:        kind,
		ObjectID:    append([]byte(nil), payload[2:18]...),
		Expiry:      time.Unix(expUnix, 0).UTC(),
		Disposition: disposition,
		KeyID:       kid,
	}
	return claims, nil
}

func signDeliveryToken(key []byte, domain string, kid string, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(domain))
	mac.Write([]byte("|"))
	mac.Write([]byte(kid))
	mac.Write([]byte("|"))
	mac.Write(payload)
	return mac.Sum(nil)
}

func namespaceID(namespace string) (byte, error) {
	switch strings.TrimSpace(namespace) {
	case deliveryNamespaceGPTImage:
		return 1, nil
	case deliveryNamespaceChatGPTWeb:
		return 2, nil
	case deliveryNamespaceOpenAIImage:
		return 3, nil
	default:
		return 0, fmt.Errorf("invalid namespace")
	}
}

func namespaceName(id byte) (string, error) {
	switch id {
	case 1:
		return deliveryNamespaceGPTImage, nil
	case 2:
		return deliveryNamespaceChatGPTWeb, nil
	case 3:
		return deliveryNamespaceOpenAIImage, nil
	default:
		return "", fmt.Errorf("invalid namespace")
	}
}

func validateObjectID(objectID []byte) error {
	if len(objectID) != 16 {
		return fmt.Errorf("invalid object id")
	}
	return nil
}

func digestPrefix(sum [32]byte) []byte {
	return sum[:8]
}

func digestPrefixHex(prefix []byte) string {
	if len(prefix) == 0 {
		return ""
	}
	if len(prefix) > 4 {
		prefix = prefix[:4]
	}
	return fmt.Sprintf("%x", prefix)
}
