package constant

func IsMediaUpscalePlatform(platform TaskPlatform) bool {
	return platform == TaskPlatformFalUpscale || platform == TaskPlatformMPSUpscale
}

func IsMPSTaskPlatform(platform TaskPlatform) bool {
	return platform == TaskPlatformMPSUpscale || platform == TaskPlatformMPSSubtitleErase
}
