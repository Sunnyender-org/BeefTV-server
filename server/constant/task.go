package constant

type TaskPlatform string

const (
	TaskPlatformSuno               TaskPlatform = "suno"
	TaskPlatformManagedAudio       TaskPlatform = "managed_audio"
	TaskPlatformArkSeedAudio       TaskPlatform = "ark_seed_audio"
	TaskPlatformFalUpscale         TaskPlatform = "fal_upscale"
	TaskPlatformMPSUpscale         TaskPlatform = "mps_upscale"
	TaskPlatformMPSSubtitleErase   TaskPlatform = "mps_subtitle_erase"
	TaskPlatformTokenHub3D         TaskPlatform = "tokenhub_3d"
	TaskPlatformArkSeed3D          TaskPlatform = "ark_seed3d"
	TaskPlatformMidjourney                      = "mj"
	TaskPlatformGptImage                        = "gpt_image"
	TaskPlatformPresentation                    = "presentation"
	TaskPlatformOnlineImage                     = "online_image"
	TaskPlatformOnlineVideoPending              = "online_video_pending"
	// TaskPlatformSyncImage records a synchronous /v1/images/* request as a
	// terminal task-log row. The row exists for audit and result preview only:
	// nothing polls it and it never re-settles billing.
	TaskPlatformSyncImage TaskPlatform = "sync_image"
)

// Is3DTaskPlatform reports whether a task platform serves /v1/3d/tasks.
func Is3DTaskPlatform(platform TaskPlatform) bool {
	return platform == TaskPlatformTokenHub3D || platform == TaskPlatformArkSeed3D
}

// SupportsDirectMediaTaskPlatform reports whether a task platform yields a
// single external upstream media URL eligible for direct delivery (bypassing
// managed COS output storage). Multi-artifact or COS-owned platforms always
// stay on managed delivery.
func SupportsDirectMediaTaskPlatform(platform TaskPlatform) bool {
	if IsMPSTaskPlatform(platform) ||
		platform == TaskPlatformArkSeedAudio ||
		platform == TaskPlatformFalUpscale ||
		Is3DTaskPlatform(platform) {
		return false
	}
	return true
}

const (
	SunoActionMusic  = "MUSIC"
	SunoActionLyrics = "LYRICS"

	GptImageActionEdit     = "edit"
	GptImageActionGenerate = "generate"

	TaskActionText2Video  = "text2video"
	TaskActionImage2Video = "image2video"

	PresentationActionCreate = "presentation"

	TaskActionGenerate          = "generate"
	TaskActionTextGenerate      = "textGenerate"
	TaskActionFirstTailGenerate = "firstTailGenerate"
	TaskActionReferenceGenerate = "referenceGenerate"
	TaskActionRemix             = "remixGenerate"
)

const (
	TaskAPIRelativePath          = "/task"
	TaskAPIGroupPath             = "/api" + TaskAPIRelativePath
	VideoCallbackRelativePath    = "/video_callback/"
	ProviderCallbackRelativePath = "/provider_callback/"
	VideoCallbackPath            = TaskAPIGroupPath + VideoCallbackRelativePath
	ProviderCallbackPath         = TaskAPIGroupPath + ProviderCallbackRelativePath
)

var SunoModel2Action = map[string]string{
	"suno_music":  SunoActionMusic,
	"suno_lyrics": SunoActionLyrics,
}
