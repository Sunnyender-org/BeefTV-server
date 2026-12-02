package constant

type TaskPlatform string

const (
	TaskPlatformSuno               TaskPlatform = "suno"
	TaskPlatformManagedAudio       TaskPlatform = "managed_audio"
	TaskPlatformArkSeedAudio       TaskPlatform = "ark_seed_audio"
	TaskPlatformFalUpscale         TaskPlatform = "fal_upscale"
	TaskPlatformMPSUpscale         TaskPlatform = "mps_upscale"
	TaskPlatformMPSSubtitleErase   TaskPlatform = "mps_subtitle_erase"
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
