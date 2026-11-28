package service

import (
	"sort"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
)

type ConsumerChatRoute struct {
	Model string `json:"model"`
	Group string `json:"group"`
}

type ConsumerChatCatalog struct {
	Models []string
	Groups map[string]map[string]interface{}
	Routes []ConsumerChatRoute
}

func ConsumerEligibleGroupPayload(userGroup, walletMarket string) map[string]map[string]interface{} {
	return consumerGroupPayload(userGroup, ConsumerEligibleGroups(userGroup, walletMarket))
}

func BuildConsumerChatCatalog(userGroup, walletMarket string) ConsumerChatCatalog {
	eligible := ConsumerEligibleGroups(userGroup, walletMarket)
	groups := consumerGroupPayload(userGroup, eligible)
	autoGroups := setting.GetAutoGroups()
	routes := make([]ConsumerChatRoute, 0)
	modelSet := make(map[string]struct{})
	for groupName := range eligible {
		if groupName == "" || groupName == "auto" {
			continue
		}
		for _, modelName := range model.GetGroupEnabledModels(groupName) {
			if modelName == "" {
				continue
			}
			modelSet[modelName] = struct{}{}
			routes = append(routes, ConsumerChatRoute{Model: modelName, Group: groupName})
		}
	}
	sort.SliceStable(routes, func(i, j int) bool {
		if routes[i].Model != routes[j].Model {
			return routes[i].Model < routes[j].Model
		}
		rankI := consumerAutoGroupRank(routes[i].Group, autoGroups)
		rankJ := consumerAutoGroupRank(routes[j].Group, autoGroups)
		if rankI != rankJ {
			return rankI < rankJ
		}
		return routes[i].Group < routes[j].Group
	})
	models := make([]string, 0, len(modelSet))
	for modelName := range modelSet {
		models = append(models, modelName)
	}
	sort.Strings(models)
	return ConsumerChatCatalog{Models: models, Groups: groups, Routes: routes}
}

func consumerAutoGroupRank(group string, autoGroups []string) int {
	for i, name := range autoGroups {
		if name == group {
			return i
		}
	}
	return len(autoGroups)
}

func consumerGroupPayload(userGroup string, eligible map[string]string) map[string]map[string]interface{} {
	payload := make(map[string]map[string]interface{}, len(eligible))
	for name, desc := range eligible {
		if name == "auto" {
			payload[name] = map[string]interface{}{
				"ratio": "自动",
				"desc":  desc,
			}
			continue
		}
		payload[name] = map[string]interface{}{
			"ratio": GetUserGroupRatio(userGroup, name),
			"desc":  desc,
		}
	}
	return payload
}
