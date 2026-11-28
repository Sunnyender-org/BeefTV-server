package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const riskEmailAudienceKey = "notification_audience"

func riskEmailAudience(userID int, audiences ...string) string {
	if len(audiences) > 0 {
		switch audiences[0] {
		case "beeftv", SiteMarketDomestic, SiteMarketGlobal, SiteMarketEnterprise:
			return audiences[0]
		}
	}
	return accountEmailAudience(userID)
}

func riskMetadataEmailAudience(raw string) string {
	var metadata map[string]any
	if common.UnmarshalJsonStr(raw, &metadata) != nil {
		return ""
	}
	audience, _ := metadata[riskEmailAudienceKey].(string)
	switch audience {
	case "beeftv", SiteMarketDomestic, SiteMarketGlobal, SiteMarketEnterprise:
		return audience
	}
	return ""
}

func riskEventEmailAudience(event *model.RiskEvent) string {
	if event == nil {
		return ""
	}
	return riskMetadataEmailAudience(event.MetadataJson)
}

// Site context is assigned by the entry middleware, after trusted proxy
// validation. Never derive notification identity from forwarding headers.
func addRiskRequestAudience(c *gin.Context, metadata map[string]any) {
	if c == nil || c.Request == nil {
		return
	}
	site := ResolveSiteContext(c.Request.Host)
	if value, ok := c.Get("site_context"); ok {
		if resolved, ok := value.(SiteContext); ok {
			site = resolved
		}
	}
	if site.Brand == "beeftv" {
		metadata[riskEmailAudienceKey] = "beeftv"
	} else {
		metadata[riskEmailAudienceKey] = site.Market
	}
}

func riskReviewEmailAudience(tx *gorm.DB, item *model.RiskReviewItem) string {
	if item.LastEventId > 0 {
		var event model.RiskEvent
		if tx.Where("id = ? AND user_id = ?", item.LastEventId, item.UserId).First(&event).Error == nil {
			if audience := riskEventEmailAudience(&event); audience != "" {
				return audience
			}
		}
	}
	return riskMetadataEmailAudience(item.MetadataJson)
}

// Bind delayed restoration to its disable event, not a newer request or the
// administrator's entry site. Existing JSON metadata avoids a schema change.
func riskRestoreEmailAudience(tx *gorm.DB, state model.RiskUserState) (string, error) {
	var events []model.RiskEvent
	if err := tx.Where("user_id = ? AND signal = ? AND action = ?", state.UserId, state.ReasonCode, model.RiskActionDisableUser).
		Order("id DESC").Limit(1).Find(&events).Error; err != nil {
		return "", err
	}
	if len(events) == 0 {
		return "", nil
	}
	return riskEventEmailAudience(&events[0]), nil
}
