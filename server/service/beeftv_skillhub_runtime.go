package service

import (
	"context"
	"os"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
)

var skillHubRuntime struct {
	sync.Mutex
	store      ObjectStore
	configured bool
	migrated   bool
	err        error
	test       *SkillHub
}

func GetSkillHub() (*SkillHub, error) {
	skillHubRuntime.Lock()
	defer skillHubRuntime.Unlock()
	if skillHubRuntime.test != nil {
		return skillHubRuntime.test, nil
	}
	if !skillHubRuntime.configured {
		skillHubRuntime.configured = true
		if os.Getenv("BEEFTV_SKILLHUB_STORAGE_DIR") != "" || os.Getenv("BEEFTV_SKILLHUB_STORAGE") == "r2" {
			skillHubRuntime.store, skillHubRuntime.err = NewConfiguredSkillHubStore(context.Background())
		}
	}
	if skillHubRuntime.err != nil {
		return nil, skillHubRuntime.err
	}
	web := SkillHubWebURL()
	h := NewSkillHub(model.DB, skillHubRuntime.store, web)
	if !skillHubRuntime.migrated && model.DB != nil && skillHubRuntime.store != nil {
		if err := h.MigratePendingSubmissions(context.Background()); err != nil {
			return nil, err
		}
		skillHubRuntime.migrated = true
	}
	return h, nil
}
func SetSkillHubForTest(h *SkillHub) func() {
	skillHubRuntime.Lock()
	old := skillHubRuntime.test
	skillHubRuntime.test = h
	skillHubRuntime.Unlock()
	return func() { skillHubRuntime.Lock(); skillHubRuntime.test = old; skillHubRuntime.Unlock() }
}
func SkillHubWebURL() string {
	web := strings.TrimRight(strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_WEB_URL")), "/")
	if web == "" {
		return constant.BeefTVCNOrigin
	}
	return web
}
func SkillHubWritesEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_SKILLHUB_ENABLED")), "true")
}
