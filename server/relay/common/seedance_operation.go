package common

import (
	"fmt"
	core "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// User operations select existing Seedance task types. Apply the same effective
// request before validation and provider conversion; do not rewrite paid identity,
// requested duration, resolution or original content roles.
func NormalizeSeedanceOperation(spec ratio_setting.VideoModelSpec, raw map[string]any) error {
	operation, err := VideoOperation(raw)
	if err != nil {
		return err
	}
	if operation == "" {
		return nil
	}
	if _, _, err := ParseVideoContent(raw); err != nil {
		return err
	}
	eff, err := ParseSeedanceEffective(raw)
	if err != nil {
		return err
	}
	images, videos, audios, first, last := eff.MediaCounts()
	taskType := ""
	switch operation {
	case "text_to_video":
		if images+videos+audios > 0 {
			return fmt.Errorf("text_to_video does not accept references")
		}
	case "image_to_video":
		if images == 0 || videos > 0 {
			return fmt.Errorf("image_to_video requires images without reference videos")
		}
	case "audio_to_video":
		if audios == 0 {
			return fmt.Errorf("audio_to_video requires audio")
		}
	case "reference_to_video":
		if images+videos+audios == 0 || first || last {
			return fmt.Errorf("reference_to_video requires references without frame roles")
		}
		if core.StringsContains(spec.TaskTypes, "reference") {
			taskType = "reference"
		}
	case "edit", "inpaint", "replace_element", "style_transfer":
		taskType = "edit"
	case "extend":
		taskType = "extend"
	case "draft_to_final":
		if !spec.SupportsDraft480p() {
			return fmt.Errorf("unsupported Seedance operation")
		}
		if !eff.HasDraftTask() {
			return fmt.Errorf("draft_to_final requires draft_task_id")
		}
		if images+videos+audios > 0 {
			return fmt.Errorf("draft_to_final does not accept references")
		}
	default:
		return fmt.Errorf("unsupported Seedance operation")
	}
	if (taskType == "edit" || taskType == "extend") && (!core.StringsContains(spec.TaskTypes, taskType) || videos == 0) {
		return fmt.Errorf("selected Seedance operation requires a supported reference video task")
	}
	seen := map[string]bool{}
	for _, item := range eff.Items {
		role, _ := item["role"].(string)
		if role == "first_frame" || role == "last_frame" {
			if seen[role] {
				return fmt.Errorf("duplicate Seedance frame role")
			}
			seen[role] = true
		}
	}
	if taskType != "" {
		if eff.OmniReferenceTaskType != nil && *eff.OmniReferenceTaskType != "" && *eff.OmniReferenceTaskType != taskType {
			return fmt.Errorf("conflicting Seedance task types")
		}
		raw["omni_reference_task_type"] = taskType
	}
	if (spec.FrameRatioAdaptive && (first || last)) || taskType == "edit" || taskType == "extend" {
		raw["ratio"] = "adaptive"
	}
	delete(raw, "operation")
	if meta, ok := raw["metadata"].(map[string]any); ok {
		delete(meta, "operation")
	}
	return nil
}
