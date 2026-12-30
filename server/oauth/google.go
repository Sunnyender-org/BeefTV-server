package oauth

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func init() {
	Register("google", &GoogleProvider{})
}

const (
	googleIssuerWithScheme = "https://accounts.google.com"
	googleIssuerBare       = "accounts.google.com"
	googleProviderName     = "Google"
)

var (
	googleTokenEndpoint = "https://oauth2.googleapis.com/token"
	googleJWKSURI       = "https://www.googleapis.com/oauth2/v3/certs"
	googleHTTPClient    *http.Client
	googleNow           = time.Now

	googleJWKCache = struct {
		sync.Mutex
		keys      map[string]*rsa.PublicKey
		expiresAt time.Time
	}{}
)

func resolveGoogleHTTPClient() *http.Client {
	if googleHTTPClient != nil {
		return googleHTTPClient
	}
	return common.OverseasControlHTTPClient(10 * time.Second)
}

type GoogleProvider struct{}

type googleOAuthResponse struct {
	AccessToken  string `json:"access_token"`
	IDToken      string `json:"id_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

type googleJWKSet struct {
	Keys []googleJWK `json:"keys"`
}

type googleJWK struct {
	Kid string `json:"kid"`
	Kty string `json:"kty"`
	Alg string `json:"alg"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type googleUserClaims struct {
	Sub           string
	Email         string
	EmailVerified bool
	Name          string
	Picture       string
}

func (p *GoogleProvider) GetName() string {
	return googleProviderName
}

func (p *GoogleProvider) IsEnabled() bool {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return system_setting.GetGoogleSettings().Enabled
}

func (p *GoogleProvider) ExchangeToken(ctx context.Context, code string, c *gin.Context) (*OAuthToken, error) {
	if code == "" {
		return nil, NewOAuthError(i18n.MsgOAuthInvalidCode, nil)
	}

	logger.LogDebug(ctx, "[OAuth-Google] ExchangeToken: code=%s...", code[:min(len(code), 10)])

	clientID, clientSecret := googleCredentialsForContext(c)
	redirectURI := googleRedirectURI(c)
	values := url.Values{}
	values.Set("client_id", clientID)
	values.Set("client_secret", clientSecret)
	values.Set("code", code)
	values.Set("grant_type", "authorization_code")
	values.Set("redirect_uri", redirectURI)

	req, err := http.NewRequestWithContext(ctx, "POST", googleTokenEndpoint, strings.NewReader(values.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")

	res, err := resolveGoogleHTTPClient().Do(req)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("[OAuth-Google] ExchangeToken error: %s", err.Error()))
		return nil, NewOAuthErrorWithRaw(i18n.MsgOAuthConnectFailed, providerParams(), err.Error())
	}
	defer res.Body.Close()

	body, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		bodyStr := string(body)
		if len(bodyStr) > 500 {
			bodyStr = bodyStr[:500] + "..."
		}
		logger.LogError(ctx, fmt.Sprintf("[OAuth-Google] ExchangeToken failed: status=%d, host=%s, redirect_uri=%s, body=%s", res.StatusCode, requestHostForLog(c), redirectURI, bodyStr))
		return nil, NewOAuthErrorWithRaw(i18n.MsgOAuthTokenFailed, providerParams(), fmt.Sprintf("status %d", res.StatusCode))
	}

	var googleResponse googleOAuthResponse
	if err := common.Unmarshal(body, &googleResponse); err != nil {
		logger.LogError(ctx, fmt.Sprintf("[OAuth-Google] ExchangeToken decode error: %s", err.Error()))
		return nil, err
	}
	if googleResponse.Error != "" {
		logger.LogError(ctx, fmt.Sprintf("[OAuth-Google] ExchangeToken OAuth error: host=%s, redirect_uri=%s, error=%s - %s", requestHostForLog(c), redirectURI, googleResponse.Error, googleResponse.ErrorDesc))
		return nil, NewOAuthErrorWithRaw(i18n.MsgOAuthTokenFailed, providerParams(), googleResponse.ErrorDesc)
	}
	if googleResponse.IDToken == "" {
		logger.LogError(ctx, "[OAuth-Google] ExchangeToken failed: empty id_token")
		return nil, NewOAuthError(i18n.MsgOAuthTokenFailed, providerParams())
	}

	logger.LogDebug(ctx, "[OAuth-Google] ExchangeToken success: scope=%s", googleResponse.Scope)

	return &OAuthToken{
		AccessToken:  googleResponse.AccessToken,
		TokenType:    googleResponse.TokenType,
		RefreshToken: googleResponse.RefreshToken,
		ExpiresIn:    googleResponse.ExpiresIn,
		Scope:        googleResponse.Scope,
		IDToken:      googleResponse.IDToken,
		Audience:     clientID,
	}, nil
}

func googleCredentialsForContext(c *gin.Context) (clientID, clientSecret string) {
	brand := ""
	if c != nil && c.Request != nil {
		brand = service.ResolveSiteContext(c.Request.Host).Brand
	}
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return system_setting.GetGoogleSettings().CredentialsForBrand(brand)
}

func googleDefaultClientID() string {
	common.OptionMapRWMutex.RLock()
	defer common.OptionMapRWMutex.RUnlock()
	return strings.TrimSpace(system_setting.GetGoogleSettings().ClientId)
}

// GoogleRedirectURI returns the canonical server-derived Google OAuth callback
// URI for the current request host so frontend authorization and backend token
// exchange always share a single source of truth.
func GoogleRedirectURI(c *gin.Context) string {
	return googleRedirectURI(c)
}

func requestHostForLog(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	return strings.TrimSpace(c.Request.Host)
}

func googleRedirectURI(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return fmt.Sprintf("%s/oauth/google", strings.TrimRight(system_setting.ServerAddress, "/"))
	}
	site := service.ResolveSiteContext(c.Request.Host)
	if site.Market != service.SiteMarketGlobal && site.Market != service.SiteMarketEnterprise {
		return fmt.Sprintf("%s/oauth/google", strings.TrimRight(system_setting.ServerAddress, "/"))
	}

	// Keep local global-site OAuth previews aligned with the Vite origin while
	// production always uses the allowlisted global application origin. The
	// market decision above is host-derived, so arbitrary hosts cannot select a
	// client-supplied redirect URI.
	host := strings.ToLower(strings.TrimSpace(c.Request.Host))
	if strings.HasPrefix(host, "global.localhost") || strings.HasPrefix(host, "enterprise.localhost") || strings.HasPrefix(host, "beeftv.localhost") {
		return fmt.Sprintf("http://%s/oauth/google", host)
	}
	origin := site.AppOrigin
	if site.Brand == "beeftv" && site.Market == service.SiteMarketGlobal && strings.TrimSpace(site.PublicOrigin) != "" {
		origin = site.PublicOrigin
	}
	return fmt.Sprintf("%s/oauth/google", strings.TrimRight(origin, "/"))
}

func (p *GoogleProvider) GetUserInfo(ctx context.Context, token *OAuthToken) (*OAuthUser, error) {
	if token == nil || token.IDToken == "" {
		return nil, NewOAuthError(i18n.MsgOAuthTokenFailed, providerParams())
	}

	expectedAudience := strings.TrimSpace(token.Audience)
	if expectedAudience == "" {
		expectedAudience = googleDefaultClientID()
	}

	claims, err := p.validateIDTokenForAudience(ctx, token.IDToken, expectedAudience)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("[OAuth-Google] Validate ID token failed: %s", err.Error()))
		return nil, NewOAuthErrorWithRaw(i18n.MsgOAuthGetUserErr, providerParams(), err.Error())
	}

	if claims.Sub == "" || claims.Email == "" {
		logger.LogError(ctx, "[OAuth-Google] GetUserInfo failed: empty sub or email")
		return nil, NewOAuthError(i18n.MsgOAuthUserInfoEmpty, providerParams())
	}
	if !claims.EmailVerified {
		logger.LogError(ctx, fmt.Sprintf("[OAuth-Google] GetUserInfo failed: email not verified (sub=%s, email=%s)", claims.Sub, claims.Email))
		return nil, NewOAuthError(i18n.MsgOAuthEmailNotVerified, nil)
	}

	return &OAuthUser{
		ProviderUserID: claims.Sub,
		Username:       claims.Email,
		DisplayName:    claims.Name,
		Email:          claims.Email,
		Extra: map[string]any{
			"picture":        claims.Picture,
			"email_verified": claims.EmailVerified,
		},
	}, nil
}

func (p *GoogleProvider) validateIDToken(ctx context.Context, rawIDToken string) (*googleUserClaims, error) {
	return p.validateIDTokenForAudience(ctx, rawIDToken, googleDefaultClientID())
}

func (p *GoogleProvider) validateIDTokenForAudience(ctx context.Context, rawIDToken, expectedAudience string) (*googleUserClaims, error) {
	if expectedAudience == "" {
		return nil, errors.New("google client ID is empty")
	}

	claims := jwt.MapClaims{}
	parser := jwt.NewParser(
		jwt.WithAudience(expectedAudience),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithLeeway(time.Minute),
	)
	parsedToken, err := parser.ParseWithClaims(rawIDToken, claims, func(token *jwt.Token) (any, error) {
		if token.Method != jwt.SigningMethodRS256 {
			return nil, fmt.Errorf("unexpected signing method: %v", token.Header["alg"])
		}
		kid, _ := token.Header["kid"].(string)
		if kid == "" {
			return nil, errors.New("missing kid header")
		}
		return googlePublicKey(ctx, kid)
	})
	if err != nil {
		return nil, err
	}
	if parsedToken == nil || !parsedToken.Valid {
		return nil, errors.New("invalid google id token")
	}

	issuer, err := claims.GetIssuer()
	if err != nil {
		return nil, err
	}
	if issuer != googleIssuerWithScheme && issuer != googleIssuerBare {
		return nil, fmt.Errorf("invalid issuer: %s", issuer)
	}

	return &googleUserClaims{
		Sub:           claimString(claims, "sub"),
		Email:         strings.ToLower(strings.TrimSpace(claimString(claims, "email"))),
		EmailVerified: claimBool(claims, "email_verified"),
		Name:          claimString(claims, "name"),
		Picture:       claimString(claims, "picture"),
	}, nil
}

func googlePublicKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	keys, err := googlePublicKeys(ctx, false)
	if err != nil {
		return nil, err
	}
	if key, ok := keys[kid]; ok {
		return key, nil
	}

	keys, err = googlePublicKeys(ctx, true)
	if err != nil {
		return nil, err
	}
	if key, ok := keys[kid]; ok {
		return key, nil
	}
	return nil, fmt.Errorf("google jwk kid not found: %s", kid)
}

func googlePublicKeys(ctx context.Context, forceRefresh bool) (map[string]*rsa.PublicKey, error) {
	googleJWKCache.Lock()
	defer googleJWKCache.Unlock()

	if !forceRefresh && googleJWKCache.keys != nil && googleNow().Before(googleJWKCache.expiresAt) {
		return googleJWKCache.keys, nil
	}

	req, err := http.NewRequestWithContext(ctx, "GET", googleJWKSURI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")

	res, err := resolveGoogleHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		var body bytes.Buffer
		_, _ = io.CopyN(&body, res.Body, 500)
		return nil, fmt.Errorf("fetch google jwks failed: status=%d body=%s", res.StatusCode, body.String())
	}

	var jwks googleJWKSet
	if err := common.DecodeJson(res.Body, &jwks); err != nil {
		return nil, err
	}

	keys := make(map[string]*rsa.PublicKey, len(jwks.Keys))
	for _, jwk := range jwks.Keys {
		key, err := rsaPublicKeyFromJWK(jwk)
		if err != nil {
			continue
		}
		keys[jwk.Kid] = key
	}
	if len(keys) == 0 {
		return nil, errors.New("google jwks contains no usable rsa keys")
	}

	googleJWKCache.keys = keys
	googleJWKCache.expiresAt = googleNow().Add(time.Hour)
	return keys, nil
}

func rsaPublicKeyFromJWK(jwk googleJWK) (*rsa.PublicKey, error) {
	if jwk.Kid == "" || jwk.Kty != "RSA" || jwk.N == "" || jwk.E == "" {
		return nil, errors.New("invalid rsa jwk")
	}
	nBytes, err := base64.RawURLEncoding.DecodeString(jwk.N)
	if err != nil {
		return nil, err
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(jwk.E)
	if err != nil {
		return nil, err
	}
	e := new(big.Int).SetBytes(eBytes).Int64()
	if e <= 0 || e > int64(^uint(0)>>1) {
		return nil, errors.New("invalid rsa exponent")
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: int(e),
	}, nil
}

func claimString(claims jwt.MapClaims, key string) string {
	value, _ := claims[key].(string)
	return value
}

func claimBool(claims jwt.MapClaims, key string) bool {
	switch value := claims[key].(type) {
	case bool:
		return value
	case string:
		return value == "true"
	default:
		return false
	}
}

func (p *GoogleProvider) IsUserIDTaken(providerUserID string) bool {
	return model.IsGoogleIdAlreadyTaken(providerUserID)
}

func (p *GoogleProvider) FillUserByProviderID(user *model.User, providerUserID string) error {
	user.GoogleId = providerUserID
	return user.FillUserByGoogleId()
}

func (p *GoogleProvider) SetProviderUserID(user *model.User, providerUserID string) {
	user.GoogleId = providerUserID
}

func (p *GoogleProvider) GetProviderPrefix() string {
	return "google_"
}

func providerParams() map[string]any {
	return map[string]any{"Provider": googleProviderName}
}
