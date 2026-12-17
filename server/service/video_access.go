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

// TeamModelExcludedForContext reports whether the active team membership excludes modelName.
func TeamModelExcludedForContext(c *gin.Context, modelName string) bool {
	if c == nil {
		return false
	}
	return model.TeamModelExcluded(common.GetContextKeyStringSlice(c, constant.ContextKeyTeamExcludedModels), modelName)
}

// DenySeedanceVideoAccess applies token/model isolation and the deleted flag
// to persisted Ark and Laoli Seedance tasks. Live catalog membership must not resurrect a
// deleted row or skip token isolation. Other platforms keep user-only access.
// tokenID 0 is a dashboard session: own tasks are allowed, deleted type-54 is not.
func DenySeedanceVideoAccess(task *model.Task, tokenID int, limited bool, allowed map[string]bool) bool {
	return DenySeedanceVideoAccessForCaller(task, MediaTaskCaller{
		UserID:        taskUserID(task),
		TokenID:       tokenID,
		ModelLimited:  limited,
		AllowedModels: allowed,
	})
}

func taskUserID(task *model.Task) int {
	if task == nil {
		return 0
	}
	return task.UserId
}

// DenySeedanceVideoAccessForCaller enforces the same isolation as
// DenySeedanceVideoAccess while allowing a BeefTV desktop session token to
// access Seedance videos submitted by earlier BeefTV desktop sessions of the
// same user. Manual Open API keys remain strictly isolated by token_id.
func DenySeedanceVideoAccessForCaller(task *model.Task, caller MediaTaskCaller) bool {
	if task == nil || (task.Platform != model.DoubaoVideoTaskPlatform() && task.Properties.VideoProvider != "laoli") {
		return false
	}
	if task.ResultHidden() {
		return true
	}
	if caller.TokenID > 0 {
		if caller.DesktopManaged {
			allowed, err := ManagedTaskTokenAllowed(caller, task.PrivateData.TokenId)
			if err != nil || !allowed {
				return true
			}
		} else if task.PrivateData.TokenId != caller.TokenID {
			return true
		}
	}
	return !modelAllowedByToken(caller.ModelLimited, caller.AllowedModels, seedanceTaskModelName(task))
}
