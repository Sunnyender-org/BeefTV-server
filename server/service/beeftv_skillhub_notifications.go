package service

import "github.com/QuantumNous/new-api/model"

type SkillHubNotification struct {
	ID           string `json:"id"`
	SubmissionID string `json:"submissionId"`
	ReleaseID    string `json:"releaseId,omitempty"`
	Decision     string `json:"decision"`
	Reason       string `json:"reason"`
	Revision     int    `json:"revision"`
	CreatedAt    string `json:"createdAt"`
	ReadAt       string `json:"readAt,omitempty"`
}
type SkillHubNotifications struct {
	Items       []SkillHubNotification `json:"items"`
	UnreadCount int64                  `json:"unreadCount"`
}

func (h *SkillHub) Notifications(owner int) (SkillHubNotifications, error) {
	out := SkillHubNotifications{Items: []SkillHubNotification{}}
	if err := h.DB.Model(&model.SkillHubReview{}).Where("owner_id = ? AND read_at = ?", owner, 0).Count(&out.UnreadCount).Error; err != nil {
		return out, err
	}
	var rows []model.SkillHubReview
	if err := h.DB.Where("owner_id = ?", owner).Order("read_at ASC, created_at DESC, id DESC").Limit(200).Find(&rows).Error; err != nil {
		return out, err
	}
	for _, row := range rows {
		item := SkillHubNotification{ID: row.ID, SubmissionID: row.SubmissionID, ReleaseID: row.ReleaseID, Decision: row.Decision, Reason: row.Reason, Revision: row.Revision, CreatedAt: hubTime(row.CreatedAt)}
		if row.ReadAt > 0 {
			item.ReadAt = hubTime(row.ReadAt)
		}
		out.Items = append(out.Items, item)
	}
	return out, nil
}

func (h *SkillHub) ReadNotification(id string, owner int) error {
	var row model.SkillHubReview
	if err := h.DB.Where("id = ? AND owner_id = ?", id, owner).First(&row).Error; err != nil {
		return hubDBError(err)
	}
	if row.ReadAt > 0 {
		return nil
	}
	return h.DB.Model(&model.SkillHubReview{}).Where("id = ? AND owner_id = ? AND read_at = ?", id, owner, 0).Update("read_at", h.now()).Error
}
