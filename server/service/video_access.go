package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// TokenModelAllowlist reads the caller's model restriction from TokenAuth context.
func TokenModelAllowlist(c *gin.Context) (bool, map[string]bool) {
	if c == nil || !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return false, nil
	}
	raw, ok := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !ok {
		return true, map[string]bool{}
	}
	allow, ok := raw.(map[string]bool)
	if !ok || allow == nil {
		return true, map[string]bool{}
	}
	return true, allow
}

// DenySeedanceVideoAccess applies token/model isolation and the deleted flag
// to persisted Ark and Laoli Seedance tasks. Live catalog membership must not resurrect a
// deleted row or skip token isolation. Other platforms keep user-only access.
// tokenID 0 is a dashboard session: own tasks are allowed, deleted type-54 is not.
func DenySeedanceVideoAccess(task *model.Task, tokenID int, limited bool, allowed map[string]bool) bool {
	if task == nil || (task.Platform != model.DoubaoVideoTaskPlatform() && task.Properties.VideoProvider != "laoli") {
		return false
	}
	if task.ResultHidden() {
		return true
	}
	if tokenID > 0 && task.PrivateData.TokenId != tokenID {
		return true
	}
	return !modelAllowedByToken(limited, allowed, seedanceTaskModelName(task))
}
