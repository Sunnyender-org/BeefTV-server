package oauth

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"math/big"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt/v5"
)

func setupGoogleTokenTest(t *testing.T) (*rsa.PrivateKey, func(map[string]any) string) {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	jwks := googleJWKSet{
		Keys: []googleJWK{
			{
				Kid: "test-kid",
				Kty: "RSA",
				Alg: "RS256",
				Use: "sig",
				N:   base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
				E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		payload, err := common.Marshal(jwks)
		if err != nil {
			t.Fatalf("marshal jwks: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))

	oldJWKSURI := googleJWKSURI
	oldNow := googleNow
	oldSettings := *system_setting.GetGoogleSettings()
	googleJWKSURI = server.URL
	googleNow = time.Now
	*system_setting.GetGoogleSettings() = system_setting.GoogleSettings{
		Enabled:      true,
		ClientId:     "google-client",
		ClientSecret: "google-secret",
	}
	resetGoogleJWKCache()

	t.Cleanup(func() {
		server.Close()
		googleJWKSURI = oldJWKSURI
		googleNow = oldNow
		*system_setting.GetGoogleSettings() = oldSettings
		resetGoogleJWKCache()
	})

	sign := func(extra map[string]any) string {
		now := time.Now()
		claims := jwt.MapClaims{
			"iss":            googleIssuerWithScheme,
			"aud":            "google-client",
			"exp":            now.Add(time.Hour).Unix(),
			"iat":            now.Add(-time.Minute).Unix(),
			"sub":            "google-sub-123",
			"email":          "USER@gmail.com",
			"email_verified": true,
			"name":           "Test User",
		}
		for key, value := range extra {
			claims[key] = value
		}
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
		token.Header["kid"] = "test-kid"
		raw, err := token.SignedString(privateKey)
		if err != nil {
			t.Fatalf("sign token: %v", err)
		}
		return raw
	}

	return privateKey, sign
}

func resetGoogleJWKCache() {
	googleJWKCache.Lock()
	defer googleJWKCache.Unlock()
	googleJWKCache.keys = nil
	googleJWKCache.expiresAt = time.Time{}
}

func TestGoogleRedirectURIUsesHostDerivedGlobalOrigin(t *testing.T) {
	oldServerAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.com"
	t.Cleanup(func() { system_setting.ServerAddress = oldServerAddress })

	tests := []struct {
		name  string
		host  string
		local bool
		want  string
	}{
		{name: "domestic", host: "beefapi.com", want: "https://beefapi.com/oauth/google"},
		{name: "global production", host: "global.beefapi.com", want: "https://global.beefapi.com/oauth/google"},
		{name: "global local preview", host: "global.localhost:5173", want: "http://global.localhost:5173/oauth/google"},
		{name: "beeftv app production", host: "beeftv.app", want: "https://beeftv.app/oauth/google"},
		{name: "beeftv cn production", host: "beeftv.cn", want: "https://beeftv.cn/oauth/google"},
		{name: "beeftv local preview", host: "beeftv.localhost:5173", local: true, want: "http://beeftv.localhost:5173/oauth/google"},
		{name: "untrusted host", host: "global.beefapi.com.evil.example", want: "https://beefapi.com/oauth/google"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.local {
				t.Setenv("ENTERPRISE_LOCAL_PREVIEW", "true")
			}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodGet, "https://"+tt.host+"/api/oauth/google", nil)
			ctx.Request.Host = tt.host
			if got := googleRedirectURI(ctx); got != tt.want {
				t.Fatalf("googleRedirectURI() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestGoogleProviderBrandDedicatedCredentialsAndAudienceIsolation(t *testing.T) {
	_, sign := setupGoogleTokenTest(t)
	oldTokenEndpoint := googleTokenEndpoint
	oldServerAddress := system_setting.ServerAddress
	system_setting.ServerAddress = "https://beefapi.com"
	t.Cleanup(func() {
		googleTokenEndpoint = oldTokenEndpoint
		system_setting.ServerAddress = oldServerAddress
	})

	var gotClientID, gotClientSecret, gotRedirectURI string
	var nextIDToken string
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Fatalf("parse form: %v", err)
		}
		gotClientID = r.FormValue("client_id")
		gotClientSecret = r.FormValue("client_secret")
		gotRedirectURI = r.FormValue("redirect_uri")
		payload, err := common.Marshal(googleOAuthResponse{
			AccessToken: "access-token",
			TokenType:   "Bearer",
			ExpiresIn:   3600,
			Scope:       "openid email profile",
			IDToken:     nextIDToken,
		})
		if err != nil {
			t.Fatalf("marshal token response: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	defer tokenServer.Close()
	googleTokenEndpoint = tokenServer.URL

	provider := &GoogleProvider{}
	newRequestCtx := func(host string) *gin.Context {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest(http.MethodGet, "https://"+host+"/api/oauth/google?code=auth-code", nil)
		ctx.Request.Host = host
		return ctx
	}

	// Half-configured BeefTV credentials (missing secret) fall back cleanly to default credentials.
	system_setting.GetGoogleSettings().BeefTVClientId = "beeftv-client"
	system_setting.GetGoogleSettings().BeefTVClientSecret = ""
	nextIDToken = sign(map[string]any{"aud": "google-client"})
	fallbackTok, err := provider.ExchangeToken(context.Background(), "auth-code", newRequestCtx("beeftv.cn"))
	if err != nil {
		t.Fatalf("fallback ExchangeToken failed: %v", err)
	}
	if gotClientID != "google-client" || gotClientSecret != "google-secret" || gotRedirectURI != "https://beeftv.cn/oauth/google" {
		t.Fatalf("unexpected fallback exchange params: client_id=%q secret=%q redirect=%q", gotClientID, gotClientSecret, gotRedirectURI)
	}
	if _, err := provider.GetUserInfo(context.Background(), fallbackTok); err != nil {
		t.Fatalf("expected fallback token audience to validate: %v", err)
	}

	// Fully configured BeefTV credentials isolate BeefTV (both .cn and .app) from BeefAPI/enterprise hosts.
	system_setting.GetGoogleSettings().BeefTVClientSecret = "beeftv-secret"
	for _, host := range []string{"beeftv.cn", "beeftv.app"} {
		nextIDToken = sign(map[string]any{"aud": "beeftv-client", "sub": "same-google-sub-999"})
		beeftvTok, err := provider.ExchangeToken(context.Background(), "auth-code", newRequestCtx(host))
		if err != nil {
			t.Fatalf("%s ExchangeToken failed: %v", host, err)
		}
		if gotClientID != "beeftv-client" || gotClientSecret != "beeftv-secret" || gotRedirectURI != "https://"+host+"/oauth/google" {
			t.Fatalf("%s unexpected exchange params: client_id=%q secret=%q redirect=%q", host, gotClientID, gotClientSecret, gotRedirectURI)
		}
		beeftvUser, err := provider.GetUserInfo(context.Background(), beeftvTok)
		if err != nil {
			t.Fatalf("%s expected beeftv ID token to validate: %v", host, err)
		}
		if beeftvUser.ProviderUserID != "same-google-sub-999" {
			t.Fatalf("unexpected sub: %q", beeftvUser.ProviderUserID)
		}

		wrongAudForBeefTV := *beeftvTok
		wrongAudForBeefTV.IDToken = sign(map[string]any{"aud": "google-client"})
		if _, err := provider.GetUserInfo(context.Background(), &wrongAudForBeefTV); err == nil {
			t.Fatalf("%s expected BeefAPI audience token to be rejected for BeefTV exchange", host)
		}
	}

	// Domestic and legacy enterprise hosts continue using default BeefAPI credentials.
	for _, host := range []string{"beefapi.com", "enterprise.beefapi.com"} {
		nextIDToken = sign(map[string]any{"aud": "google-client", "sub": "same-google-sub-999"})
		tok, err := provider.ExchangeToken(context.Background(), "auth-code", newRequestCtx(host))
		if err != nil {
			t.Fatalf("%s ExchangeToken failed: %v", host, err)
		}
		if gotClientID != "google-client" || gotClientSecret != "google-secret" {
			t.Fatalf("%s used unexpected credentials: client_id=%q secret=%q", host, gotClientID, gotClientSecret)
		}
		if _, err := provider.GetUserInfo(context.Background(), tok); err != nil {
			t.Fatalf("%s GetUserInfo failed: %v", host, err)
		}
		wrongAud := *tok
		wrongAud.IDToken = sign(map[string]any{"aud": "beeftv-client"})
		if _, err := provider.GetUserInfo(context.Background(), &wrongAud); err == nil {
			t.Fatalf("expected BeefTV audience token to be rejected on %s", host)
		}
	}
}

func TestGoogleProviderRoutesThroughOverseasControlProxy(t *testing.T) {
	privateKey, sign := setupGoogleTokenTest(t)
	oldTokenEndpoint := googleTokenEndpoint
	oldJWKSURI := googleJWKSURI
	oldHTTPClient := googleHTTPClient
	t.Cleanup(func() {
		googleTokenEndpoint = oldTokenEndpoint
		googleJWKSURI = oldJWKSURI
		googleHTTPClient = oldHTTPClient
		resetGoogleJWKCache()
	})

	jwksPayload, err := common.Marshal(googleJWKSet{
		Keys: []googleJWK{{
			Kid: "test-kid",
			Kty: "RSA",
			Alg: "RS256",
			Use: "sig",
			N:   base64.RawURLEncoding.EncodeToString(privateKey.N.Bytes()),
			E:   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(privateKey.E)).Bytes()),
		}},
	})
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}

	proxiedPaths := []string{}
	proxyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxiedPaths = append(proxiedPaths, r.URL.String())
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/token" {
			payload, _ := common.Marshal(googleOAuthResponse{
				AccessToken: "proxied-access",
				TokenType:   "Bearer",
				IDToken:     sign(map[string]any{"aud": "google-client"}),
			})
			_, _ = w.Write(payload)
			return
		}
		_, _ = w.Write(jwksPayload)
	}))
	defer proxyServer.Close()

	t.Setenv("OVERSEAS_CONTROL_PROXY", proxyServer.URL)
	googleHTTPClient = nil
	googleTokenEndpoint = "http://oauth2.googleapis.test/token"
	googleJWKSURI = "http://www.googleapis.test/oauth2/v3/certs"
	resetGoogleJWKCache()

	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodGet, "https://beeftv.cn/api/oauth/google?code=proxied", nil)
	ctx.Request.Host = "beeftv.cn"

	provider := &GoogleProvider{}
	tok, err := provider.ExchangeToken(context.Background(), "proxied-code", ctx)
	if err != nil {
		t.Fatalf("proxied ExchangeToken failed: %v", err)
	}
	if _, err := provider.GetUserInfo(context.Background(), tok); err != nil {
		t.Fatalf("proxied GetUserInfo failed: %v", err)
	}
	if len(proxiedPaths) != 2 {
		t.Fatalf("expected token + jwks to route via OVERSEAS_CONTROL_PROXY, got %v", proxiedPaths)
	}
}

func TestGoogleProviderGetUserInfoRequiresVerifiedEmail(t *testing.T) {
	_, sign := setupGoogleTokenTest(t)
	provider := &GoogleProvider{}

	user, err := provider.GetUserInfo(context.Background(), &OAuthToken{IDToken: sign(nil)})
	if err != nil {
		t.Fatalf("expected verified email to pass: %v", err)
	}
	if user.ProviderUserID != "google-sub-123" {
		t.Fatalf("unexpected provider user id: %s", user.ProviderUserID)
	}
	if user.Email != "user@gmail.com" {
		t.Fatalf("expected normalized email, got %s", user.Email)
	}

	_, err = provider.GetUserInfo(context.Background(), &OAuthToken{IDToken: sign(map[string]any{"email_verified": false})})
	if oauthErr, ok := err.(*OAuthError); !ok || oauthErr.MsgKey != i18n.MsgOAuthEmailNotVerified {
		t.Fatalf("expected email-not-verified OAuthError, got %#v", err)
	}
}

func TestGoogleProviderValidateIDTokenRejectsBadClaims(t *testing.T) {
	_, sign := setupGoogleTokenTest(t)
	provider := &GoogleProvider{}

	tests := []struct {
		name   string
		claims map[string]any
	}{
		{name: "wrong audience", claims: map[string]any{"aud": "other-client"}},
		{name: "wrong issuer", claims: map[string]any{"iss": "https://evil.example.com"}},
		{name: "expired", claims: map[string]any{"exp": time.Now().Add(-2 * time.Hour).Unix()}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := provider.validateIDToken(context.Background(), sign(tt.claims)); err == nil {
				t.Fatal("expected invalid token error")
			}
		})
	}
}

func TestGoogleProviderGetUserInfoRejectsMissingSub(t *testing.T) {
	_, sign := setupGoogleTokenTest(t)
	provider := &GoogleProvider{}

	_, err := provider.GetUserInfo(context.Background(), &OAuthToken{IDToken: sign(map[string]any{"sub": ""})})
	if oauthErr, ok := err.(*OAuthError); !ok || oauthErr.MsgKey != i18n.MsgOAuthUserInfoEmpty {
		t.Fatalf("expected empty-user-info OAuthError, got %#v", err)
	}
}
