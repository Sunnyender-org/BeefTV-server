package model

import (
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WorkBuddyRouteStatus struct {
	Model              string `json:"model"`
	SourceGroup        string `json:"source_group"`
	SourceChannelCount int    `json:"source_channel_count"`
	ReadyChannelCount  int    `json:"ready_channel_count"`
	Ready              bool   `json:"ready"`
}

func workBuddyRouteSourceModel(modelName string) string {
	if modelName == ratio_setting.GrokVideoModel {
		return ratio_setting.GrokVideo15Model
	}
	return modelName
}

// Self-sourced models are served by any channel already carrying one of the CNY pricebook groups, so a group rename
// finds the existing channels under the old name and the reconcile below adds the new one.
func workBuddySourceChannelIDs(modelName string, sourceGroup string) ([]int, error) {
	var channelIDs []int
	groups := []string{sourceGroup}
	if ratio_setting.IsSelfSourcedRoute(modelName) {
		groups = ratio_setting.CNYPricebookGroups()
	}
	err := DB.Model(&Ability{}).
		Where(quotedGroupColumn()+" in ? and model = ? and enabled = ?", groups, workBuddyRouteSourceModel(modelName), true).
		Distinct("channel_id").
		Order("channel_id asc").
		Pluck("channel_id", &channelIDs).Error
	return channelIDs, err
}

// A channel is ready for the managed route when it carries an enabled ability row for every CNY pricebook group.
func workBuddyAbilityReady(channelID int, modelName string) (bool, error) {
	for _, group := range ratio_setting.CNYPricebookGroups() {
		var count int64
		err := DB.Model(&Ability{}).Where(
			quotedGroupColumn()+" = ? and model = ? and channel_id = ? and enabled = ?",
			group, modelName, channelID, true,
		).Count(&count).Error
		if err != nil {
			return false, err
		}
		if count != 1 {
			return false, nil
		}
	}
	return true, nil
}

func InspectWorkBuddyRoutes() ([]WorkBuddyRouteStatus, error) {
	routes := ratio_setting.GetWorkBuddyCurrentRouteGroups()
	models := make([]string, 0, len(routes))
	for modelName := range routes {
		models = append(models, modelName)
	}
	sort.Strings(models)
	statuses := make([]WorkBuddyRouteStatus, 0, len(models))
	for _, modelName := range models {
		sourceGroup := routes[modelName]
		channelIDs, err := workBuddySourceChannelIDs(modelName, sourceGroup)
		if err != nil {
			return nil, err
		}
		ready := 0
		for _, channelID := range channelIDs {
			channel, err := GetChannelById(channelID, true)
			if err != nil {
				return nil, err
			}
			abilityReady, err := workBuddyAbilityReady(channelID, modelName)
			if err != nil {
				return nil, err
			}
			if abilityReady && ratio_setting.WorkBuddyRouteAllowsChannel(ratio_setting.CNYProvisionGroup(), modelName, channel.GetGroups()) {
				ready++
			}
		}
		statuses = append(statuses, WorkBuddyRouteStatus{
			Model: modelName, SourceGroup: sourceGroup,
			SourceChannelCount: len(channelIDs), ReadyChannelCount: ready,
			Ready: len(channelIDs) > 0 && ready == len(channelIDs),
		})
	}
	return statuses, nil
}

func ReconcileWorkBuddyRoutes() ([]WorkBuddyRouteStatus, error) {
	routes := ratio_setting.GetWorkBuddyCurrentRouteGroups()
	return reconcileWorkBuddyRoutes(routes)
}

// ReconcileWorkBuddyRoute repairs one managed route without requiring every
// unrelated WorkBuddy catalog route to have a live source channel. The full
// reconciler remains all-or-nothing for callers that want a catalog-wide gate.
func ReconcileWorkBuddyRoute(modelName string) ([]WorkBuddyRouteStatus, error) {
	modelName = strings.TrimSpace(modelName)
	routes := ratio_setting.GetWorkBuddyCurrentRouteGroups()
	sourceGroup, ok := routes[modelName]
	if !ok {
		return nil, fmt.Errorf("WorkBuddy route %s is not managed", modelName)
	}
	return reconcileWorkBuddyRoutes(map[string]string{modelName: sourceGroup})
}

func reconcileWorkBuddyRoutes(routes map[string]string) ([]WorkBuddyRouteStatus, error) {
	type routeChannels struct {
		modelName   string
		sourceGroup string
		channelIDs  []int
	}
	resolved := make([]routeChannels, 0, len(routes))
	for modelName, sourceGroup := range routes {
		channelIDs, err := workBuddySourceChannelIDs(modelName, sourceGroup)
		if err != nil {
			return nil, err
		}
		if len(channelIDs) == 0 {
			return nil, fmt.Errorf("WorkBuddy route %s has no enabled channel in source group %s", modelName, sourceGroup)
		}
		resolved = append(resolved, routeChannels{modelName: modelName, sourceGroup: sourceGroup, channelIDs: channelIDs})
	}
	sort.Slice(resolved, func(i, j int) bool { return resolved[i].modelName < resolved[j].modelName })

	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, route := range resolved {
			for _, channelID := range route.channelIDs {
				var channel Channel
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&channel, "id = ?", channelID).Error; err != nil {
					return err
				}
				groups := channel.GetGroups()
				changed := false
				for _, target := range ratio_setting.CNYPricebookGroups() {
					hasTarget := false
					for _, group := range groups {
						if group == target {
							hasTarget = true
							break
						}
					}
					if !hasTarget {
						groups = append(groups, target)
						changed = true
					}
				}
				if changed {
					channel.Group = strings.Join(groups, ",")
					if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Update("group", channel.Group).Error; err != nil {
						return err
					}
				}
				if err := channel.UpdateAbilities(tx); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	InitChannelCache()
	return InspectWorkBuddyRoutes()
}
