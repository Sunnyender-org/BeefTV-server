package controller

import (
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestBeefTVUserAgreementBrandIsolation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	common.OptionMapRWMutex.Lock()
	previousLegal := *system_setting.GetLegalSettings()
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*system_setting.GetLegalSettings() = previousLegal
		common.OptionMapRWMutex.Unlock()
	})

	fetchAgreement := func(host string) string {
		recorder := httptest.NewRecorder()
		engine := gin.New()
		engine.Use(middleware.SiteContext())
		engine.GET("/api/user-agreement", GetUserAgreement)
		req := httptest.NewRequest("GET", "https://"+host+"/api/user-agreement", nil)
		req.Host = host
		engine.ServeHTTP(recorder, req)
		if recorder.Code != 200 {
			t.Fatalf("GET /api/user-agreement on %s returned %d: %s", host, recorder.Code, recorder.Body.String())
		}
		var envelope struct {
			Success bool   `json:"success"`
			Data    string `json:"data"`
		}
		if err := common.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("unmarshal user agreement on %s: %v", host, err)
		}
		if !envelope.Success {
			t.Fatalf("expected success=true on %s", host)
		}
		return envelope.Data
	}

	// Fallback to shared agreement when BeefTV-specific agreement is unset.
	common.OptionMapRWMutex.Lock()
	*system_setting.GetLegalSettings() = system_setting.LegalSettings{
		UserAgreement:       "beefapi-agreement",
		BeefTVUserAgreement: "",
	}
	common.OptionMapRWMutex.Unlock()
	if got := fetchAgreement("beeftv.app"); got != "beefapi-agreement" {
		t.Fatalf("expected fallback agreement on beeftv.app, got %q", got)
	}

	// Dedicated BeefTV agreement is served only for BeefTV hosts.
	common.OptionMapRWMutex.Lock()
	system_setting.GetLegalSettings().BeefTVUserAgreement = "beeftv-agreement"
	common.OptionMapRWMutex.Unlock()
	if got := fetchAgreement("beeftv.app"); got != "beeftv-agreement" {
		t.Fatalf("expected dedicated agreement on beeftv.app, got %q", got)
	}
	for _, host := range []string{"beeftv.ai", "api.beeftv.ai"} {
		if got := fetchAgreement(host); got != system_setting.DefaultBeefTVGlobalUserAgreementEN {
			t.Fatalf("expected English global agreement on %s, got %q", host, got)
		}
	}
	for _, host := range []string{"beefapi.com", "enterprise.beefapi.com", "global.beefapi.com"} {
		if got := fetchAgreement(host); got != "beefapi-agreement" {
			t.Fatalf("expected default agreement on %s, got %q", host, got)
		}
	}
}

func TestBeefTVGlobalPrivacyPolicyEnglishDefault(t *testing.T) {
	gin.SetMode(gin.TestMode)
	common.OptionMapRWMutex.Lock()
	previousLegal := *system_setting.GetLegalSettings()
	*system_setting.GetLegalSettings() = system_setting.LegalSettings{
		PrivacyPolicy: "cn-privacy-policy",
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*system_setting.GetLegalSettings() = previousLegal
		common.OptionMapRWMutex.Unlock()
	})

	fetchPrivacy := func(host string) string {
		recorder := httptest.NewRecorder()
		engine := gin.New()
		engine.Use(middleware.SiteContext())
		engine.GET("/api/privacy-policy", GetPrivacyPolicy)
		req := httptest.NewRequest("GET", "https://"+host+"/api/privacy-policy", nil)
		req.Host = host
		engine.ServeHTTP(recorder, req)
		if recorder.Code != 200 {
			t.Fatalf("GET /api/privacy-policy on %s returned %d", host, recorder.Code)
		}
		var envelope struct {
			Data string `json:"data"`
		}
		if err := common.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("unmarshal privacy policy on %s: %v", host, err)
		}
		return envelope.Data
	}

	if got := fetchPrivacy("beeftv.cn"); got != "cn-privacy-policy" {
		t.Fatalf("expected cn privacy policy on beeftv.cn, got %q", got)
	}
	for _, host := range []string{"beeftv.ai", "api.beeftv.ai"} {
		if got := fetchPrivacy(host); got != system_setting.DefaultBeefTVGlobalPrivacyPolicyEN {
			t.Fatalf("expected English global privacy policy on %s, got %q", host, got)
		}
	}
}

func TestBeefTVGetStatusUserAgreementEnabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	common.OptionMapRWMutex.Lock()
	previousLegal := *system_setting.GetLegalSettings()
	*system_setting.GetLegalSettings() = system_setting.LegalSettings{
		UserAgreement:       "",
		BeefTVUserAgreement: "beeftv-only-agreement",
	}
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		*system_setting.GetLegalSettings() = previousLegal
		common.OptionMapRWMutex.Unlock()
	})

	callStatus := func(host string) map[string]any {
		recorder := httptest.NewRecorder()
		engine := gin.New()
		engine.Use(middleware.SiteContext())
		engine.GET("/api/status", GetStatus)
		req := httptest.NewRequest("GET", "https://"+host+"/api/status", nil)
		req.Host = host
		engine.ServeHTTP(recorder, req)
		if recorder.Code != 200 {
			t.Fatalf("GET /api/status on %s returned %d: %s", host, recorder.Code, recorder.Body.String())
		}
		var envelope struct {
			Data map[string]any `json:"data"`
		}
		if err := common.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("unmarshal status on %s: %v", host, err)
		}
		return envelope.Data
	}

	if got := callStatus("beeftv.app")["user_agreement_enabled"]; got != true {
		t.Fatalf("expected user_agreement_enabled=true on beeftv.app, got %#v", got)
	}
	for _, host := range []string{"beeftv.ai", "api.beeftv.ai"} {
		st := callStatus(host)
		if st["user_agreement_enabled"] != true || st["privacy_policy_enabled"] != true {
			t.Fatalf("expected legal flags enabled on %s, got user_agreement_enabled=%#v privacy_policy_enabled=%#v", host, st["user_agreement_enabled"], st["privacy_policy_enabled"])
		}
	}
	if got := callStatus("global.beefapi.com")["user_agreement_enabled"]; got != false {
		t.Fatalf("expected user_agreement_enabled=false on global.beefapi.com, got %#v", got)
	}
	if got := callStatus("enterprise.beefapi.com")["user_agreement_enabled"]; got != false {
		t.Fatalf("expected user_agreement_enabled=false on enterprise.beefapi.com, got %#v", got)
	}
}

func TestBeefTVUserAgreementOptionSyncAndConcurrency(t *testing.T) {
	gin.SetMode(gin.TestMode)
	prevDB := model.DB
	common.OptionMapRWMutex.Lock()
	prevLegal := *system_setting.GetLegalSettings()
	prevOptionMap := make(map[string]string, len(common.OptionMap))
	for k, v := range common.OptionMap {
		prevOptionMap[k] = v
	}
	common.OptionMapRWMutex.Unlock()

	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&model.Option{}); err != nil {
		t.Fatalf("migrate options: %v", err)
	}
	if err := db.Create(&model.Option{Key: "double11_2026_topup_campaign_seeded", Value: "true"}).Error; err != nil {
		t.Fatalf("seed double11 marker: %v", err)
	}
	if err := db.Create(&model.Option{Key: "legal.user_agreement", Value: "shared-db-agreement"}).Error; err != nil {
		t.Fatalf("seed shared agreement: %v", err)
	}
	if err := db.Create(&model.Option{Key: "legal.beeftv_user_agreement", Value: "beeftv-db-agreement"}).Error; err != nil {
		t.Fatalf("seed beeftv agreement: %v", err)
	}
	if err := db.Create(&model.Option{Key: "legal.privacy_policy", Value: "shared-privacy"}).Error; err != nil {
		t.Fatalf("seed privacy policy: %v", err)
	}

	model.DB = db
	t.Cleanup(func() {
		model.DB = prevDB
		common.OptionMapRWMutex.Lock()
		*system_setting.GetLegalSettings() = prevLegal
		common.OptionMap = prevOptionMap
		common.OptionMapRWMutex.Unlock()
	})

	// Exercise the real production startup path: InitOptionMap -> loadOptionsFromDatabase -> updateOptionMap.
	model.InitOptionMap()

	engine := gin.New()
	engine.Use(middleware.SiteContext())
	engine.GET("/api/user-agreement", GetUserAgreement)
	engine.GET("/api/privacy-policy", GetPrivacyPolicy)
	engine.GET("/api/status", GetStatus)

	fetchData := func(host, path string) (string, error) {
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "https://"+host+path, nil)
		req.Host = host
		engine.ServeHTTP(recorder, req)
		if recorder.Code != 200 {
			return "", fmt.Errorf("GET %s on %s returned %d: %s", path, host, recorder.Code, recorder.Body.String())
		}
		var envelope struct {
			Data string `json:"data"`
		}
		if err := common.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			return "", fmt.Errorf("unmarshal %s on %s: %w", path, host, err)
		}
		return envelope.Data, nil
	}

	got, err := fetchData("beeftv.app", "/api/user-agreement")
	if err != nil || got != "beeftv-db-agreement" {
		t.Fatalf("expected beeftv-db-agreement after InitOptionMap, got %q (err=%v)", got, err)
	}
	got, err = fetchData("beefapi.com", "/api/user-agreement")
	if err != nil || got != "shared-db-agreement" {
		t.Fatalf("expected shared-db-agreement after InitOptionMap, got %q (err=%v)", got, err)
	}
	got, err = fetchData("beeftv.app", "/api/privacy-policy")
	if err != nil || got != "shared-privacy" {
		t.Fatalf("expected shared-privacy after InitOptionMap, got %q (err=%v)", got, err)
	}

	// Exercise live UpdateOption and concurrent reads under -race.
	if err := model.UpdateOption("legal.beeftv_user_agreement", "beeftv-updated-v2"); err != nil {
		t.Fatalf("UpdateOption legal.beeftv_user_agreement: %v", err)
	}
	got, err = fetchData("beeftv.app", "/api/user-agreement")
	if err != nil || got != "beeftv-updated-v2" {
		t.Fatalf("expected beeftv-updated-v2 after UpdateOption, got %q (err=%v)", got, err)
	}
	got, err = fetchData("enterprise.beefapi.com", "/api/user-agreement")
	if err != nil || got != "shared-db-agreement" {
		t.Fatalf("expected shared-db-agreement unchanged on enterprise host, got %q (err=%v)", got, err)
	}

	errCh := make(chan error, 200)
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			if err := model.UpdateOption("legal.beeftv_user_agreement", "beeftv-updated-v2"); err != nil {
				errCh <- fmt.Errorf("UpdateOption beeftv: %w", err)
				return
			}
			if err := model.UpdateOption("legal.privacy_policy", "shared-privacy"); err != nil {
				errCh <- fmt.Errorf("UpdateOption privacy: %w", err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			if v, err := fetchData("beeftv.app", "/api/user-agreement"); err != nil || v != "beeftv-updated-v2" {
				errCh <- fmt.Errorf("concurrent user-agreement: got %q, err=%v", v, err)
				return
			}
			if v, err := fetchData("beeftv.app", "/api/privacy-policy"); err != nil || v != "shared-privacy" {
				errCh <- fmt.Errorf("concurrent privacy-policy: got %q, err=%v", v, err)
				return
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			recorder := httptest.NewRecorder()
			req := httptest.NewRequest("GET", "https://beeftv.app/api/status", nil)
			req.Host = "beeftv.app"
			engine.ServeHTTP(recorder, req)
			if recorder.Code != 200 {
				errCh <- fmt.Errorf("concurrent status returned %d", recorder.Code)
				return
			}
		}
	}()
	wg.Wait()
	close(errCh)
	for workerErr := range errCh {
		t.Fatal(workerErr)
	}
}
