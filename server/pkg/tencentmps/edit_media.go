package tencentmps

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

const (
	MaxComposeVideoTracks    = 10
	MaxComposeAudioTracks    = 10
	MaxComposeImageTracks    = 10
	MaxComposeTotalItems     = 500
	MaxComposeCanvasDim      = 3840
	MaxComposeFps            = 60
	MaxComposeVolume         = 5.0
	MaxOutputDurationSeconds = 3600.0
	MaxTrimBatchSegments     = 32
	MaxOutputFilenameLen     = 64
	MinComposeSourceDur      = 0.02
)

var (
	validOutputFilenameRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	validMediaOutputPathReg  = regexp.MustCompile(`^/?sync/mps-out/v1/[A-Za-z0-9_.-]+/[A-Za-z0-9_-]+/[A-Za-z0-9_.-]+$`)
	validHexColor6           = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)
	validHexColor8           = regexp.MustCompile(`^#[0-9A-Fa-f]{8}$`)
)

// ValidOutputFilename reports whether name consists solely of [A-Za-z0-9_-]
// and is between 1 and 64 characters long.
func ValidOutputFilename(name string) bool {
	return validOutputFilenameRegex.MatchString(name)
}

// NormalizeMediaOutputPath validates and normalizes a COS output path under
// /sync/mps-out/v1/<scope>/<job_public_id>/<filename>.
func NormalizeMediaOutputPath(rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || strings.Contains(trimmed, "..") || strings.ContainsAny(trimmed, "\\\x00\r\n") {
		return "", errors.New("invalid MPS output object path")
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	if !validMediaOutputPathReg.MatchString(trimmed) {
		return "", errors.New("MPS output object path must reside under /sync/mps-out/v1/")
	}
	return trimmed, nil
}

// FormatMPSSeconds formats seconds with the official MPS "s" suffix (e.g., "1.5s").
func FormatMPSSeconds(sec float64) string {
	rounded := math.Round(sec*1e6) / 1e6
	return strconv.FormatFloat(rounded, 'f', -1, 64) + "s"
}

// MediaInputInfo represents Tencent Cloud MPS MediaInputInfo (COS or URL).
type MediaInputInfo struct {
	Type         string        `json:"Type"`
	CosInputInfo *CosInputInfo `json:"CosInputInfo,omitempty"`
	UrlInputInfo *URLInputInfo `json:"UrlInputInfo,omitempty"`
}

// CosInputInfo identifies an object stored in Tencent COS.
type CosInputInfo struct {
	Bucket string `json:"Bucket"`
	Region string `json:"Region"`
	Object string `json:"Object"`
}

// URLInputInfo identifies a remote media URL input.
type URLInputInfo struct {
	Url string `json:"Url"`
}

// TaskOutputStorage specifies the destination COS bucket for MPS task output.
type TaskOutputStorage struct {
	Type             string           `json:"Type"`
	CosOutputStorage CosOutputStorage `json:"CosOutputStorage"`
}

// CosOutputStorage identifies the destination COS bucket and region.
type CosOutputStorage struct {
	Bucket string `json:"Bucket"`
	Region string `json:"Region"`
}

// APIError represents the Tencent Cloud API v3 Error block.
type APIError struct {
	Code    string `json:"Code"`
	Message string `json:"Message"`
}

// TaskResponseEnvelope decodes EditMedia and ProcessMedia submission responses.
type TaskResponseEnvelope struct {
	Response struct {
		TaskId    string    `json:"TaskId"`
		RequestId string    `json:"RequestId"`
		Error     *APIError `json:"Error,omitempty"`
	} `json:"Response"`
}

// EditMediaRequest represents Tencent Cloud MPS v2019-06-12 EditMedia payload.
type EditMediaRequest struct {
	FileInfos        []*EditMediaFileInfo   `json:"FileInfos"`
	OutputStorage    *TaskOutputStorage     `json:"OutputStorage"`
	OutputObjectPath string                 `json:"OutputObjectPath"`
	OutputConfig     *EditMediaOutputConfig `json:"OutputConfig,omitempty"`
	ComposeConfig    *ComposeConfig         `json:"ComposeConfig,omitempty"`
	SessionId        string                 `json:"SessionId,omitempty"`
	SessionContext   string                 `json:"SessionContext,omitempty"`
}

// EditMediaFileInfo describes an input media segment or FileInfos reference for EditMedia.
type EditMediaFileInfo struct {
	Id              string          `json:"Id,omitempty"`
	InputInfo       *MediaInputInfo `json:"InputInfo"`
	StartTimeOffset *float64        `json:"StartTimeOffset,omitempty"`
	EndTimeOffset   *float64        `json:"EndTimeOffset,omitempty"`
}

// EditMediaOutputConfig describes output container settings for simple EditMedia (clip/concat).
type EditMediaOutputConfig struct {
	Container string `json:"Container,omitempty"`
	Type      string `json:"Type,omitempty"`
}

// ComposeConfig corresponds to official Tencent MPS ComposeMediaConfig.
type ComposeConfig struct {
	TargetInfo *ComposeTargetInfo `json:"TargetInfo,omitempty"`
	Canvas     *ComposeCanvas     `json:"Canvas,omitempty"`
	Styles     []*ComposeStyles   `json:"Styles,omitempty"`
	Tracks     []ComposeTrack     `json:"Tracks"`
}

// ComposeCanvas defines composition canvas background color and dimensions (0..3840).
type ComposeCanvas struct {
	Color  string `json:"Color,omitempty"`
	Width  int64  `json:"Width,omitempty"`
	Height int64  `json:"Height,omitempty"`
}

// ComposeTargetInfo controls final rendered container and video/audio streams.
type ComposeTargetInfo struct {
	Container   string              `json:"Container,omitempty"` // mp4 | mp3
	RemoveVideo int64               `json:"RemoveVideo,omitempty"`
	RemoveAudio int64               `json:"RemoveAudio,omitempty"`
	VideoStream *ComposeVideoStream `json:"VideoStream,omitempty"`
	AudioStream *ComposeAudioStream `json:"AudioStream,omitempty"`
}

// ComposeVideoStream configures the target video stream in ComposeTargetInfo.
type ComposeVideoStream struct {
	Codec   string `json:"Codec,omitempty"` // H.264
	Fps     int64  `json:"Fps,omitempty"`   // 0..60
	Bitrate int64  `json:"Bitrate,omitempty"`
}

// ComposeAudioStream configures the target audio stream in ComposeTargetInfo.
type ComposeAudioStream struct {
	Codec        string `json:"Codec,omitempty"` // AAC | MP3
	SampleRate   int64  `json:"SampleRate,omitempty"`
	AudioChannel int64  `json:"AudioChannel,omitempty"`
}

// ComposeStyles defines reusable subtitle styles referenced by ComposeSubtitleItem.StyleId.
type ComposeStyles struct {
	Id       string                `json:"Id"`
	Type     string                `json:"Type"` // Subtitle
	Subtitle *ComposeSubtitleStyle `json:"Subtitle,omitempty"`
}

// ComposeSubtitleStyle configures subtitle typography, layout, and outline styling.
type ComposeSubtitleStyle struct {
	FontType     string `json:"FontType,omitempty"`
	FontSize     string `json:"FontSize,omitempty"`
	FontColor    string `json:"FontColor,omitempty"`
	FontAlign    string `json:"FontAlign,omitempty"`
	MarginBottom string `json:"MarginBottom,omitempty"`
	Height       string `json:"Height,omitempty"`
	BorderWidth  string `json:"BorderWidth,omitempty"`
	BorderColor  string `json:"BorderColor,omitempty"`
}

// ComposeTrack represents one official MPS track ("Video", "Audio", or "Title").
type ComposeTrack struct {
	Type  string             `json:"Type"`
	Items []ComposeTrackItem `json:"Items"`
}

// ComposeTrackItem corresponds to official MPS ComposeMediaItem.
type ComposeTrackItem struct {
	Type       string                 `json:"Type"`
	Video      *ComposeVideoItem      `json:"Video,omitempty"`
	Audio      *ComposeAudioItem      `json:"Audio,omitempty"`
	Image      *ComposeImageItem      `json:"Image,omitempty"`
	Transition *ComposeTransitionItem `json:"Transition,omitempty"`
	Subtitle   *ComposeSubtitleItem   `json:"Subtitle,omitempty"`
	Empty      *ComposeEmptyItem      `json:"Empty,omitempty"`
}

// ComposeSourceMedia corresponds to official MPS ComposeSourceMedia.
type ComposeSourceMedia struct {
	FileId    string `json:"FileId"`
	StartTime string `json:"StartTime,omitempty"`
	EndTime   string `json:"EndTime,omitempty"`
}

// ComposeTrackTime corresponds to official MPS ComposeTrackTime ("Start" and "Duration").
type ComposeTrackTime struct {
	Start    string `json:"Start,omitempty"`
	Duration string `json:"Duration,omitempty"`
}

// ComposeAudioOperation encodes official MPS ComposeAudioOperation (Type: "Volume", Volume: 0..5).
type ComposeAudioOperation struct {
	Type   string   `json:"Type"`
	Volume *float64 `json:"Volume,omitempty"`
}

// ComposeImageOperation encodes official MPS ComposeImageOperation.
type ComposeImageOperation struct {
	Type string `json:"Type"`
}

// ComposeVideoItem corresponds to official MPS ComposeVideoItem.
type ComposeVideoItem struct {
	SourceMedia     *ComposeSourceMedia      `json:"SourceMedia"`
	TrackTime       *ComposeTrackTime        `json:"TrackTime,omitempty"`
	XPos            string                   `json:"XPos,omitempty"`
	YPos            string                   `json:"YPos,omitempty"`
	Width           string                   `json:"Width,omitempty"`
	Height          string                   `json:"Height,omitempty"`
	ImageOperations []*ComposeImageOperation `json:"ImageOperations,omitempty"`
	AudioOperations []*ComposeAudioOperation `json:"AudioOperations,omitempty"`
}

// ComposeAudioItem corresponds to official MPS ComposeAudioItem.
type ComposeAudioItem struct {
	SourceMedia     *ComposeSourceMedia      `json:"SourceMedia"`
	TrackTime       *ComposeTrackTime        `json:"TrackTime,omitempty"`
	AudioOperations []*ComposeAudioOperation `json:"AudioOperations,omitempty"`
}

// ComposeImageItem corresponds to official MPS ComposeImageItem.
type ComposeImageItem struct {
	SourceMedia     *ComposeSourceMedia      `json:"SourceMedia"`
	TrackTime       *ComposeTrackTime        `json:"TrackTime,omitempty"`
	XPos            string                   `json:"XPos,omitempty"`
	YPos            string                   `json:"YPos,omitempty"`
	Width           string                   `json:"Width,omitempty"`
	Height          string                   `json:"Height,omitempty"`
	ImageOperations []*ComposeImageOperation `json:"ImageOperations,omitempty"`
}

// ComposeSubtitleItem corresponds to official MPS ComposeSubtitleItem.
type ComposeSubtitleItem struct {
	StyleId   string            `json:"StyleId"`
	Text      string            `json:"Text"`
	TrackTime *ComposeTrackTime `json:"TrackTime,omitempty"`
}

// ComposeEmptyItem corresponds to official MPS ComposeEmptyItem.
type ComposeEmptyItem struct {
	Duration string `json:"Duration"`
}

// ComposeTransitionItem corresponds to official MPS ComposeTransitionItem.
type ComposeTransitionItem struct {
	Duration    string                        `json:"Duration"` // integer "1s".."30s"
	Transitions []*ComposeTransitionOperation `json:"Transitions"`
}

// ComposeTransitionOperation specifies the transition type on Video or Audio tracks.
type ComposeTransitionOperation struct {
	Type string `json:"Type"` // ImageFadeInFadeOut | AudioFadeInFadeOut
}

// ComposeInputTrack describes a validated caller timeline track before wire compilation.
type ComposeInputTrack struct {
	Type  string
	Items []ComposeInputItem
}

// ComposeInputItem describes one item inside ComposeInputTrack.
type ComposeInputItem struct {
	Type               string
	ObjectKey          string
	SourceStartTime    float64
	SourceDuration     float64
	TrackStartTime     float64
	Duration           float64
	Speed              *float64
	AudioOperations    []ComposeInputAudioOp
	Transition         string
	TransitionDuration *float64
	Text               string
	FontSize           int
	FontColor          string
	XPos               string
	YPos               string
	Width              string
	Height             string
}

// ComposeInputAudioOp describes a caller-supplied audio operation.
type ComposeInputAudioOp struct {
	Type     string
	Volume   *float64
	Duration *float64
}

// ComposeSpec is the caller input for building an official EditMedia ComposeConfig request.
type ComposeSpec struct {
	Region           string
	Bucket           string
	OutputObjectPath string
	SessionID        string
	CanvasColor      string
	Width            int64
	Height           int64
	Fps              float64
	Codec            string
	Container        string
	Bitrate          int64
	Tracks           []ComposeInputTrack
}

// BuildEditMediaComposeRequest validates multi-track timeline constraints and builds
// an official Tencent Cloud MPS EditMedia ComposeConfig request along with total duration in seconds.
func BuildEditMediaComposeRequest(spec ComposeSpec) (*EditMediaRequest, float64, error) {
	if !ValidDNSLabel(spec.Region) || !ValidDNSLabel(spec.Bucket) {
		return nil, 0, errors.New("invalid MPS COS region or bucket")
	}
	outPath, err := NormalizeMediaOutputPath(spec.OutputObjectPath)
	if err != nil {
		return nil, 0, err
	}
	if len(spec.Tracks) == 0 {
		return nil, 0, errors.New("compose requires at least one track")
	}

	container := strings.ToLower(strings.TrimSpace(spec.Container))
	if container == "" {
		container = "mp4"
	}
	if container != "mp4" && container != "mp3" {
		return nil, 0, fmt.Errorf("unsupported compose output container %q (supported: mp4, mp3)", container)
	}

	if spec.Width < 0 || spec.Width > MaxComposeCanvasDim || spec.Height < 0 || spec.Height > MaxComposeCanvasDim {
		return nil, 0, fmt.Errorf("compose canvas dimensions must be between 0 and %d", MaxComposeCanvasDim)
	}
	if spec.CanvasColor != "" && !validHexColor6.MatchString(strings.TrimSpace(spec.CanvasColor)) {
		return nil, 0, errors.New("compose canvas color must be #RRGGBB")
	}
	if spec.Fps < 0 || spec.Fps > MaxComposeFps || math.IsNaN(spec.Fps) || math.IsInf(spec.Fps, 0) {
		return nil, 0, fmt.Errorf("compose target fps must be between 0 and %d", MaxComposeFps)
	}
	fpsInt := int64(math.Round(spec.Fps))

	target := &ComposeTargetInfo{Container: container}
	if container == "mp3" {
		target.RemoveVideo = 1
		target.AudioStream = &ComposeAudioStream{Codec: "MP3"}
	} else {
		videoCodec := "H.264"
		if trimmed := strings.TrimSpace(spec.Codec); trimmed != "" {
			switch strings.ToLower(trimmed) {
			case "h264", "h.264":
				videoCodec = "H.264"
			default:
				return nil, 0, fmt.Errorf("unsupported compose video codec %q (supported: H.264)", trimmed)
			}
		}
		target.VideoStream = &ComposeVideoStream{
			Codec:   videoCodec,
			Fps:     fpsInt,
			Bitrate: spec.Bitrate,
		}
		target.AudioStream = &ComposeAudioStream{Codec: "AAC"}
	}

	var canvas *ComposeCanvas
	if spec.Width > 0 || spec.Height > 0 || spec.CanvasColor != "" {
		canvas = &ComposeCanvas{
			Color:  strings.TrimSpace(spec.CanvasColor),
			Width:  spec.Width,
			Height: spec.Height,
		}
	}

	fileIDByObject := make(map[string]string)
	var fileInfos []*EditMediaFileInfo
	registerFile := func(rawObject string) (string, error) {
		cleanObj := "/" + strings.TrimPrefix(strings.TrimSpace(rawObject), "/")
		if cleanObj == "/" || strings.Contains(cleanObj, "..") {
			return "", errors.New("invalid COS input object key")
		}
		if id, ok := fileIDByObject[cleanObj]; ok {
			return id, nil
		}
		id := fmt.Sprintf("src_%d", len(fileInfos))
		fileIDByObject[cleanObj] = id
		fileInfos = append(fileInfos, &EditMediaFileInfo{
			Id: id,
			InputInfo: &MediaInputInfo{
				Type: "COS",
				CosInputInfo: &CosInputInfo{
					Bucket: spec.Bucket,
					Region: spec.Region,
					Object: cleanObj,
				},
			},
		})
		return id, nil
	}

	styleIDByKey := make(map[string]string)
	var styles []*ComposeStyles
	registerSubtitleStyle := func(fontSize int, fontColor string) (string, error) {
		if fontSize <= 0 {
			fontSize = 36
		}
		if fontSize > 400 {
			return "", errors.New("subtitle font_size must be <= 400")
		}
		normColor := "#FFFFFFFF"
		trimmed := strings.TrimSpace(fontColor)
		if trimmed != "" {
			switch {
			case validHexColor8.MatchString(trimmed):
				normColor = strings.ToUpper(trimmed)
			case validHexColor6.MatchString(trimmed):
				normColor = strings.ToUpper(trimmed) + "FF"
			default:
				return "", errors.New("subtitle font_color must be #RRGGBB or #RRGGBBAA")
			}
		}
		sizeStr := fmt.Sprintf("%dpx", fontSize)
		key := sizeStr + "|" + normColor
		if id, ok := styleIDByKey[key]; ok {
			return id, nil
		}
		id := fmt.Sprintf("sub_style_%d", len(styles)+1)
		styleIDByKey[key] = id
		styles = append(styles, &ComposeStyles{
			Id:   id,
			Type: "Subtitle",
			Subtitle: &ComposeSubtitleStyle{
				FontType:     "SimHei",
				FontSize:     sizeStr,
				FontColor:    normColor,
				FontAlign:    "Center",
				MarginBottom: "6%",
				Height:       "16%",
				BorderWidth:  "2px",
				BorderColor:  "#000000FF",
			},
		})
		return id, nil
	}

	var videoTracks, audioTracks, imageTracks, totalItems int
	maxEnd := 0.0
	compiledTracks := make([]ComposeTrack, 0, len(spec.Tracks))

	for tIdx, tr := range spec.Tracks {
		callerType := strings.ToLower(strings.TrimSpace(tr.Type))
		var mpsTrackType string
		switch callerType {
		case "video":
			videoTracks++
			if videoTracks > MaxComposeVideoTracks {
				return nil, 0, fmt.Errorf("video tracks exceed maximum of %d", MaxComposeVideoTracks)
			}
			mpsTrackType = "Video"
		case "audio":
			audioTracks++
			if audioTracks > MaxComposeAudioTracks {
				return nil, 0, fmt.Errorf("audio tracks exceed maximum of %d", MaxComposeAudioTracks)
			}
			mpsTrackType = "Audio"
		case "image":
			imageTracks++
			if imageTracks > MaxComposeImageTracks {
				return nil, 0, fmt.Errorf("image tracks exceed maximum of %d", MaxComposeImageTracks)
			}
			mpsTrackType = "Video"
		case "subtitle", "title":
			mpsTrackType = "Title"
		default:
			return nil, 0, fmt.Errorf("unsupported track type %q at index %d", tr.Type, tIdx)
		}

		if len(tr.Items) == 0 {
			return nil, 0, fmt.Errorf("track %d must contain at least one item", tIdx)
		}

		compiledItems := make([]ComposeTrackItem, 0, len(tr.Items))
		cursor := 0.0

		for iIdx, item := range tr.Items {
			totalItems++
			if totalItems > MaxComposeTotalItems {
				return nil, 0, fmt.Errorf("total track items exceed maximum of %d", MaxComposeTotalItems)
			}

			if item.Speed != nil && (math.IsNaN(*item.Speed) || math.IsInf(*item.Speed, 0) || *item.Speed != 1.0) {
				return nil, 0, fmt.Errorf("track %d item %d: compose speed adjustment is not supported by MPS EditMedia", tIdx, iIdx)
			}

			iType := strings.ToLower(strings.TrimSpace(item.Type))
			switch iType {
			case "video":
				if mpsTrackType != "Video" {
					return nil, 0, fmt.Errorf("track %d item %d: video item is only valid on a Video track", tIdx, iIdx)
				}
				src, start, dur, nextCursor, err := buildItemSourceAndTimeline(item, cursor, registerFile)
				if err != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
				}
				audioOps, err := validateOfficialAudioOperations(item.AudioOperations)
				if err != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
				}
				itemW, itemH := defaultComposeScale(item.Width, item.Height, spec.Width, spec.Height)
				compiledItems = append(compiledItems, ComposeTrackItem{
					Type: "Video",
					Video: &ComposeVideoItem{
						SourceMedia:     src,
						TrackTime:       buildTrackTime(item.TrackStartTime, start, dur),
						XPos:            item.XPos,
						YPos:            item.YPos,
						Width:           itemW,
						Height:          itemH,
						AudioOperations: audioOps,
					},
				})
				cursor = nextCursor
				if nextCursor > maxEnd {
					maxEnd = nextCursor
				}
				if strings.TrimSpace(item.Transition) != "" {
					tItem, err := buildComposeTransitionItem(item.Transition, item.TransitionDuration, mpsTrackType)
					if err != nil {
						return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
					}
					totalItems++
					if totalItems > MaxComposeTotalItems {
						return nil, 0, fmt.Errorf("total track items exceed maximum of %d", MaxComposeTotalItems)
					}
					compiledItems = append(compiledItems, *tItem)
				}

			case "image":
				if mpsTrackType != "Video" {
					return nil, 0, fmt.Errorf("track %d item %d: image item is only valid on a Video or Image track", tIdx, iIdx)
				}
				src, start, dur, nextCursor, err := buildItemSourceAndTimeline(item, cursor, registerFile)
				if err != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
				}
				itemW, itemH := defaultComposeScale(item.Width, item.Height, spec.Width, spec.Height)
				compiledItems = append(compiledItems, ComposeTrackItem{
					Type: "Image",
					Image: &ComposeImageItem{
						SourceMedia: src,
						TrackTime:   buildTrackTime(item.TrackStartTime, start, dur),
						XPos:        item.XPos,
						YPos:        item.YPos,
						Width:       itemW,
						Height:      itemH,
					},
				})
				cursor = nextCursor
				if nextCursor > maxEnd {
					maxEnd = nextCursor
				}
				if strings.TrimSpace(item.Transition) != "" {
					tItem, err := buildComposeTransitionItem(item.Transition, item.TransitionDuration, mpsTrackType)
					if err != nil {
						return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
					}
					totalItems++
					if totalItems > MaxComposeTotalItems {
						return nil, 0, fmt.Errorf("total track items exceed maximum of %d", MaxComposeTotalItems)
					}
					compiledItems = append(compiledItems, *tItem)
				}

			case "audio":
				if mpsTrackType != "Audio" {
					return nil, 0, fmt.Errorf("track %d item %d: audio item is only valid on an Audio track", tIdx, iIdx)
				}
				src, start, dur, nextCursor, err := buildItemSourceAndTimeline(item, cursor, registerFile)
				if err != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
				}
				audioOps, err := validateOfficialAudioOperations(item.AudioOperations)
				if err != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
				}
				compiledItems = append(compiledItems, ComposeTrackItem{
					Type: "Audio",
					Audio: &ComposeAudioItem{
						SourceMedia:     src,
						TrackTime:       buildTrackTime(item.TrackStartTime, start, dur),
						AudioOperations: audioOps,
					},
				})
				cursor = nextCursor
				if nextCursor > maxEnd {
					maxEnd = nextCursor
				}
				if strings.TrimSpace(item.Transition) != "" {
					tItem, err := buildComposeTransitionItem(item.Transition, item.TransitionDuration, mpsTrackType)
					if err != nil {
						return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
					}
					totalItems++
					if totalItems > MaxComposeTotalItems {
						return nil, 0, fmt.Errorf("total track items exceed maximum of %d", MaxComposeTotalItems)
					}
					compiledItems = append(compiledItems, *tItem)
				}

			case "subtitle":
				if mpsTrackType != "Title" {
					return nil, 0, fmt.Errorf("track %d item %d: subtitle item is only valid on a Subtitle/Title track", tIdx, iIdx)
				}
				if strings.TrimSpace(item.Text) == "" {
					return nil, 0, fmt.Errorf("track %d item %d: subtitle text is required", tIdx, iIdx)
				}
				if !isFiniteNonNegative(item.TrackStartTime) || !isFiniteNonNegative(item.Duration) || item.Duration <= 0 {
					return nil, 0, fmt.Errorf("track %d item %d: subtitle duration must be positive", tIdx, iIdx)
				}
				styleID, sErr := registerSubtitleStyle(item.FontSize, item.FontColor)
				if sErr != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, sErr)
				}
				start := cursor
				if item.TrackStartTime > 0 {
					start = item.TrackStartTime
				}
				end := start + item.Duration
				if end > MaxOutputDurationSeconds {
					return nil, 0, fmt.Errorf("track %d item %d: timeline exceeds %d seconds", tIdx, iIdx, int(MaxOutputDurationSeconds))
				}
				compiledItems = append(compiledItems, ComposeTrackItem{
					Type: "Subtitle",
					Subtitle: &ComposeSubtitleItem{
						StyleId:   styleID,
						Text:      item.Text,
						TrackTime: buildTrackTime(item.TrackStartTime, start, item.Duration),
					},
				})
				cursor = end
				if end > maxEnd {
					maxEnd = end
				}

			case "empty":
				if !isFiniteNonNegative(item.Duration) || item.Duration <= 0 {
					return nil, 0, fmt.Errorf("track %d item %d: empty duration must be positive", tIdx, iIdx)
				}
				end := cursor + item.Duration
				if end > MaxOutputDurationSeconds {
					return nil, 0, fmt.Errorf("track %d item %d: timeline exceeds %d seconds", tIdx, iIdx, int(MaxOutputDurationSeconds))
				}
				compiledItems = append(compiledItems, ComposeTrackItem{
					Type: "Empty",
					Empty: &ComposeEmptyItem{
						Duration: FormatMPSSeconds(item.Duration),
					},
				})
				cursor = end
				if end > maxEnd {
					maxEnd = end
				}

			case "transition":
				tItem, err := buildComposeTransitionItem(item.Transition, item.TransitionDuration, mpsTrackType)
				if err != nil {
					return nil, 0, fmt.Errorf("track %d item %d: %w", tIdx, iIdx, err)
				}
				compiledItems = append(compiledItems, *tItem)

			default:
				return nil, 0, fmt.Errorf("track %d item %d: unsupported item type %q", tIdx, iIdx, item.Type)
			}
		}

		if err := validateTransitionPlacement(compiledItems, tIdx); err != nil {
			return nil, 0, err
		}
		compiledTracks = append(compiledTracks, ComposeTrack{
			Type:  mpsTrackType,
			Items: compiledItems,
		})
	}

	if maxEnd <= 0 || math.IsNaN(maxEnd) || math.IsInf(maxEnd, 0) {
		return nil, 0, errors.New("compose timeline duration must be positive")
	}
	if maxEnd > MaxOutputDurationSeconds {
		return nil, 0, fmt.Errorf("compose output duration exceeds maximum of %d seconds", int(MaxOutputDurationSeconds))
	}
	if len(fileInfos) == 0 {
		return nil, 0, errors.New("compose requires at least one media input file")
	}

	// Per Tencent Cloud MPS EditMedia contract, earlier-indexed tracks render ON TOP of later-indexed tracks.
	// Place Title (subtitle) tracks before Video/Audio tracks so full-frame video never occludes burned-in subtitles.
	orderedTracks := make([]ComposeTrack, 0, len(compiledTracks))
	for _, tr := range compiledTracks {
		if tr.Type == "Title" {
			orderedTracks = append(orderedTracks, tr)
		}
	}
	for _, tr := range compiledTracks {
		if tr.Type != "Title" {
			orderedTracks = append(orderedTracks, tr)
		}
	}

	return &EditMediaRequest{
		FileInfos: fileInfos,
		OutputStorage: &TaskOutputStorage{
			Type: "COS",
			CosOutputStorage: CosOutputStorage{
				Bucket: spec.Bucket,
				Region: spec.Region,
			},
		},
		OutputObjectPath: outPath,
		// Omit OutputConfig when ComposeConfig is set per Tencent MPS EditMedia contract.
		ComposeConfig: &ComposeConfig{
			TargetInfo: target,
			Canvas:     canvas,
			Styles:     styles,
			Tracks:     orderedTracks,
		},
		SessionId: strings.TrimSpace(spec.SessionID),
	}, math.Round(maxEnd*1e6) / 1e6, nil
}

func buildItemSourceAndTimeline(
	item ComposeInputItem,
	cursor float64,
	registerFile func(string) (string, error),
) (*ComposeSourceMedia, float64, float64, float64, error) {
	if !isFiniteNonNegative(item.SourceStartTime) || !isFiniteNonNegative(item.SourceDuration) ||
		!isFiniteNonNegative(item.TrackStartTime) || !isFiniteNonNegative(item.Duration) {
		return nil, 0, 0, cursor, errors.New("start_time and duration must be finite and non-negative")
	}
	dur := item.Duration
	if dur <= 0 {
		dur = item.SourceDuration
	}
	if dur <= 0 {
		return nil, 0, 0, cursor, errors.New("track item duration must be positive")
	}
	fileID, err := registerFile(item.ObjectKey)
	if err != nil {
		return nil, 0, 0, cursor, err
	}
	src := &ComposeSourceMedia{FileId: fileID}
	if item.SourceStartTime > 0 || item.SourceDuration > 0 {
		srcDur := item.SourceDuration
		if srcDur <= 0 {
			srcDur = dur
		}
		if srcDur < MinComposeSourceDur {
			return nil, 0, 0, cursor, fmt.Errorf("source trim duration must be at least %.2fs", MinComposeSourceDur)
		}
		src.StartTime = FormatMPSSeconds(item.SourceStartTime)
		src.EndTime = FormatMPSSeconds(item.SourceStartTime + srcDur)
	}
	start := cursor
	if item.TrackStartTime > 0 {
		start = item.TrackStartTime
	}
	end := start + dur
	if end > MaxOutputDurationSeconds {
		return nil, 0, 0, cursor, fmt.Errorf("timeline exceeds maximum output duration of %d seconds", int(MaxOutputDurationSeconds))
	}
	return src, start, dur, end, nil
}

func defaultComposeScale(itemWidth, itemHeight string, canvasWidth, canvasHeight int64) (string, string) {
	w := strings.TrimSpace(itemWidth)
	h := strings.TrimSpace(itemHeight)
	if w != "" || h != "" || canvasWidth <= 0 || canvasHeight <= 0 {
		return w, h
	}
	if canvasWidth >= canvasHeight {
		return "100%", ""
	}
	return "", "100%"
}

func buildTrackTime(explicitStart, effectiveStart, dur float64) *ComposeTrackTime {
	if explicitStart > 0 {
		effectiveStart = explicitStart
	}
	tt := &ComposeTrackTime{
		Duration: FormatMPSSeconds(dur),
	}
	if effectiveStart > 0 {
		tt.Start = FormatMPSSeconds(effectiveStart)
	}
	return tt
}

func validateOfficialAudioOperations(ops []ComposeInputAudioOp) ([]*ComposeAudioOperation, error) {
	if len(ops) == 0 {
		return nil, nil
	}
	out := make([]*ComposeAudioOperation, 0, len(ops))
	for _, op := range ops {
		switch strings.ToLower(strings.TrimSpace(op.Type)) {
		case "volume":
			if op.Volume == nil || math.IsNaN(*op.Volume) || math.IsInf(*op.Volume, 0) || *op.Volume < 0 || *op.Volume > MaxComposeVolume {
				return nil, fmt.Errorf("audio volume must be between 0 and %.0f", MaxComposeVolume)
			}
			v := *op.Volume
			out = append(out, &ComposeAudioOperation{
				Type:   "Volume",
				Volume: &v,
			})
		case "fadein", "fade_in", "fadeout", "fade_out":
			return nil, fmt.Errorf("audio operation %q is not supported by MPS EditMedia ComposeConfig (use Transition track items instead)", op.Type)
		default:
			return nil, fmt.Errorf("unsupported audio operation %q", op.Type)
		}
	}
	return out, nil
}

func buildComposeTransitionItem(rawType string, durPtr *float64, mpsTrackType string) (*ComposeTrackItem, error) {
	if mpsTrackType != "Video" && mpsTrackType != "Audio" {
		return nil, errors.New("transitions are only supported on Video or Audio tracks")
	}
	trimmed := strings.ToLower(strings.TrimSpace(rawType))
	switch trimmed {
	case "", "crossfade", "dip_to_black", "imagefadeinfadeout", "audiofadeinfadeout":
	default:
		return nil, fmt.Errorf("unsupported transition %q", rawType)
	}
	dur := 1.0
	if durPtr != nil {
		dur = *durPtr
	}
	if math.IsNaN(dur) || math.IsInf(dur, 0) || dur < 1.0 || dur > 30.0 || dur != math.Trunc(dur) {
		return nil, errors.New("transition duration must be an integer between 1 and 30 seconds")
	}
	opType := "ImageFadeInFadeOut"
	if mpsTrackType == "Audio" {
		opType = "AudioFadeInFadeOut"
	}
	return &ComposeTrackItem{
		Type: "Transition",
		Transition: &ComposeTransitionItem{
			Duration: fmt.Sprintf("%ds", int64(dur)),
			Transitions: []*ComposeTransitionOperation{
				{Type: opType},
			},
		},
	}, nil
}

func validateTransitionPlacement(items []ComposeTrackItem, trackIdx int) error {
	for i, it := range items {
		if it.Type != "Transition" {
			continue
		}
		if i == 0 || i == len(items)-1 {
			return fmt.Errorf("track %d item %d: transition must sit between two adjacent media clips", trackIdx, i)
		}
		prev := items[i-1].Type
		next := items[i+1].Type
		if prev == "Empty" || prev == "Transition" || next == "Empty" || next == "Transition" {
			return fmt.Errorf("track %d item %d: transition cannot be adjacent to Empty or another Transition", trackIdx, i)
		}
	}
	return nil
}

func isFiniteNonNegative(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0
}

// SimpleClipInput describes one input COS clip with optional [StartTime, EndTime] trim.
type SimpleClipInput struct {
	ObjectKey string
	StartTime *float64
	EndTime   *float64
}

// SimpleEditSpec describes inputs for crop, merge, or label via EditMedia.
type SimpleEditSpec struct {
	Region           string
	Bucket           string
	OutputObjectPath string
	Container        string
	SessionID        string
	SessionContext   string
	Clips            []SimpleClipInput
}

// BuildEditMediaSimpleRequest builds a FileInfos-based EditMedia request for crop, merge, or label.
func BuildEditMediaSimpleRequest(spec SimpleEditSpec) (*EditMediaRequest, float64, error) {
	if !ValidDNSLabel(spec.Region) || !ValidDNSLabel(spec.Bucket) {
		return nil, 0, errors.New("invalid MPS COS region or bucket")
	}
	outPath, err := NormalizeMediaOutputPath(spec.OutputObjectPath)
	if err != nil {
		return nil, 0, err
	}
	if len(spec.Clips) == 0 {
		return nil, 0, errors.New("at least one clip is required")
	}
	container := strings.ToLower(strings.TrimSpace(spec.Container))
	if container == "" {
		container = "mp4"
	}
	if container != "mp4" && container != "mov" {
		return nil, 0, fmt.Errorf("unsupported output container %q", container)
	}

	fileInfos := make([]*EditMediaFileInfo, 0, len(spec.Clips))
	totalDuration := 0.0
	for i, clip := range spec.Clips {
		cleanObj := "/" + strings.TrimPrefix(strings.TrimSpace(clip.ObjectKey), "/")
		if cleanObj == "/" || strings.Contains(cleanObj, "..") {
			return nil, 0, fmt.Errorf("clip %d has invalid object key", i)
		}
		var start, end float64
		hasRange := false
		if clip.StartTime != nil || clip.EndTime != nil {
			if clip.StartTime != nil {
				start = *clip.StartTime
			}
			if !isFiniteNonNegative(start) {
				return nil, 0, fmt.Errorf("clip %d start_time must be non-negative", i)
			}
			if clip.EndTime != nil {
				end = *clip.EndTime
				if math.IsNaN(end) || math.IsInf(end, 0) || end <= start {
					return nil, 0, fmt.Errorf("clip %d end_time must be greater than start_time", i)
				}
				hasRange = true
				totalDuration += end - start
			}
		}
		fi := &EditMediaFileInfo{
			InputInfo: &MediaInputInfo{
				Type: "COS",
				CosInputInfo: &CosInputInfo{
					Bucket: spec.Bucket,
					Region: spec.Region,
					Object: cleanObj,
				},
			},
		}
		if clip.StartTime != nil {
			s := start
			fi.StartTimeOffset = &s
		}
		if hasRange {
			e := end
			fi.EndTimeOffset = &e
		}
		fileInfos = append(fileInfos, fi)
	}
	if totalDuration > MaxOutputDurationSeconds {
		return nil, 0, fmt.Errorf("total duration exceeds maximum of %d seconds", int(MaxOutputDurationSeconds))
	}

	return &EditMediaRequest{
		FileInfos: fileInfos,
		OutputStorage: &TaskOutputStorage{
			Type: "COS",
			CosOutputStorage: CosOutputStorage{
				Bucket: spec.Bucket,
				Region: spec.Region,
			},
		},
		OutputObjectPath: outPath,
		OutputConfig: &EditMediaOutputConfig{
			Container: container,
		},
		SessionId:      strings.TrimSpace(spec.SessionID),
		SessionContext: strings.TrimSpace(spec.SessionContext),
	}, math.Round(totalDuration*1e6) / 1e6, nil
}

// TrimBatchSegment defines one segment inside a trim_batch call.
type TrimBatchSegment struct {
	StartTime        float64
	EndTime          float64
	OutputObjectPath string
}

// BuildEditMediaTrimBatchRequests builds one EditMedia request per segment (max 32 segments).
func BuildEditMediaTrimBatchRequests(region, bucket, inputObjectKey, container, sessionID string, segments []TrimBatchSegment) ([]*EditMediaRequest, float64, error) {
	if len(segments) == 0 || len(segments) > MaxTrimBatchSegments {
		return nil, 0, fmt.Errorf("trim_batch segments must be between 1 and %d", MaxTrimBatchSegments)
	}
	reqs := make([]*EditMediaRequest, 0, len(segments))
	totalDuration := 0.0
	for i, seg := range segments {
		s := seg.StartTime
		e := seg.EndTime
		if !isFiniteNonNegative(s) || math.IsNaN(e) || math.IsInf(e, 0) || e <= s {
			return nil, 0, fmt.Errorf("segment %d must have 0 <= start_time < end_time", i)
		}
		segSession := strings.TrimSpace(sessionID)
		if segSession != "" {
			segSession = fmt.Sprintf("%s_%02d", segSession, i)
			if len(segSession) > 50 {
				segSession = segSession[:50]
			}
		}
		req, dur, err := BuildEditMediaSimpleRequest(SimpleEditSpec{
			Region:           region,
			Bucket:           bucket,
			OutputObjectPath: seg.OutputObjectPath,
			Container:        container,
			SessionID:        segSession,
			Clips: []SimpleClipInput{
				{
					ObjectKey: inputObjectKey,
					StartTime: &s,
					EndTime:   &e,
				},
			},
		})
		if err != nil {
			return nil, 0, fmt.Errorf("segment %d: %w", i, err)
		}
		totalDuration += dur
		if totalDuration > MaxOutputDurationSeconds {
			return nil, 0, fmt.Errorf("trim_batch total duration exceeds maximum of %d seconds", int(MaxOutputDurationSeconds))
		}
		reqs = append(reqs, req)
	}
	return reqs, math.Round(totalDuration*1e6) / 1e6, nil
}

// ProcessMediaRequest represents Tencent Cloud MPS v2019-06-12 ProcessMedia payload.
type ProcessMediaRequest struct {
	InputInfo          *MediaInputInfo         `json:"InputInfo"`
	OutputStorage      *TaskOutputStorage      `json:"OutputStorage"`
	OutputDir          string                  `json:"OutputDir,omitempty"`
	MediaProcessTask   *MediaProcessTaskBody   `json:"MediaProcessTask,omitempty"`
	SmartSubtitlesTask *SmartSubtitlesTaskBody `json:"SmartSubtitlesTask,omitempty"`
	SessionId          string                  `json:"SessionId,omitempty"`
}

// MediaProcessTaskBody wraps transcoding tasks for ProcessMedia.
type MediaProcessTaskBody struct {
	TranscodeTaskSet []TranscodeTaskInput `json:"TranscodeTaskSet,omitempty"`
}

// TranscodeTaskInput specifies one transcode preset or raw parameter transcode.
// Per MPS contract, Definition MUST be 0 (omitted) when RawParameter is supplied.
type TranscodeTaskInput struct {
	Definition       uint64                 `json:"Definition,omitempty"`
	RawParameter     *TranscodeRawParameter `json:"RawParameter,omitempty"`
	OutputObjectPath string                 `json:"OutputObjectPath"`
}

// TranscodeRawParameter defines inline container/audio/video separation parameters.
type TranscodeRawParameter struct {
	Container     string             `json:"Container,omitempty"`
	RemoveVideo   int                `json:"RemoveVideo,omitempty"`
	RemoveAudio   int                `json:"RemoveAudio,omitempty"`
	VideoTemplate *VideoTemplateInfo `json:"VideoTemplate,omitempty"`
	AudioTemplate *AudioTemplateInfo `json:"AudioTemplate,omitempty"`
}

// VideoTemplateInfo specifies H.264/H.265 playback transcode encoding options (official types).
type VideoTemplateInfo struct {
	Codec   string `json:"Codec,omitempty"`
	Fps     int64  `json:"Fps"`
	Bitrate int64  `json:"Bitrate"`
	Width   uint64 `json:"Width,omitempty"`
	Height  uint64 `json:"Height,omitempty"`
}

// AudioTemplateInfo specifies audio extraction encoding options.
type AudioTemplateInfo struct {
	Codec        string `json:"Codec,omitempty"` // aac | mp3
	Bitrate      int64  `json:"Bitrate"`
	SampleRate   uint64 `json:"SampleRate"`
	AudioChannel int64  `json:"AudioChannel"`
}

// BuildTranscodePlaybackRequest builds a ProcessMedia H.264 MP4 playback transcode request.
func BuildTranscodePlaybackRequest(region, bucket, inputObjectKey, outputObjectPath, sessionID string, width, height int, fps float64) (*ProcessMediaRequest, error) {
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) {
		return nil, errors.New("invalid MPS COS region or bucket")
	}
	cleanIn := "/" + strings.TrimPrefix(strings.TrimSpace(inputObjectKey), "/")
	if cleanIn == "/" || strings.Contains(cleanIn, "..") {
		return nil, errors.New("invalid input object key")
	}
	outPath, err := NormalizeMediaOutputPath(outputObjectPath)
	if err != nil {
		return nil, err
	}
	if width < 0 || width > 4096 || height < 0 || height > 4096 {
		return nil, errors.New("transcode dimensions out of range (max 4096 for H.264)")
	}
	if fps < 0 || fps > 120 || math.IsNaN(fps) || math.IsInf(fps, 0) {
		return nil, errors.New("transcode fps out of range")
	}
	task := TranscodeTaskInput{
		// Definition intentionally 0 when RawParameter is supplied.
		OutputObjectPath: outPath,
		RawParameter: &TranscodeRawParameter{
			Container: "mp4",
			VideoTemplate: &VideoTemplateInfo{
				Codec:   "h264",
				Fps:     int64(math.Round(fps)),
				Bitrate: 0,
				Width:   uint64(width),
				Height:  uint64(height),
			},
			AudioTemplate: &AudioTemplateInfo{
				Codec:        "aac",
				Bitrate:      0,
				SampleRate:   0,
				AudioChannel: 2,
			},
		},
	}
	return &ProcessMediaRequest{
		InputInfo: &MediaInputInfo{
			Type: "COS",
			CosInputInfo: &CosInputInfo{
				Bucket: bucket,
				Region: region,
				Object: cleanIn,
			},
		},
		OutputStorage: &TaskOutputStorage{
			Type: "COS",
			CosOutputStorage: CosOutputStorage{
				Bucket: bucket,
				Region: region,
			},
		},
		MediaProcessTask: &MediaProcessTaskBody{
			TranscodeTaskSet: []TranscodeTaskInput{task},
		},
		SessionId: strings.TrimSpace(sessionID),
	}, nil
}

// BuildSeparateAudioRequest builds a ProcessMedia request extracting an audio file
// and a silent H.264 MP4 video stream in parallel.
func BuildSeparateAudioRequest(region, bucket, inputObjectKey, audioOutputPath, silentVideoOutputPath, sessionID string) (*ProcessMediaRequest, error) {
	if !ValidDNSLabel(region) || !ValidDNSLabel(bucket) {
		return nil, errors.New("invalid MPS COS region or bucket")
	}
	cleanIn := "/" + strings.TrimPrefix(strings.TrimSpace(inputObjectKey), "/")
	if cleanIn == "/" || strings.Contains(cleanIn, "..") {
		return nil, errors.New("invalid input object key")
	}
	cleanAudioOut, err := NormalizeMediaOutputPath(audioOutputPath)
	if err != nil {
		return nil, err
	}
	cleanVideoOut, err := NormalizeMediaOutputPath(silentVideoOutputPath)
	if err != nil {
		return nil, err
	}
	return &ProcessMediaRequest{
		InputInfo: &MediaInputInfo{
			Type: "COS",
			CosInputInfo: &CosInputInfo{
				Bucket: bucket,
				Region: region,
				Object: cleanIn,
			},
		},
		OutputStorage: &TaskOutputStorage{
			Type: "COS",
			CosOutputStorage: CosOutputStorage{
				Bucket: bucket,
				Region: region,
			},
		},
		MediaProcessTask: &MediaProcessTaskBody{
			TranscodeTaskSet: []TranscodeTaskInput{
				{
					OutputObjectPath: cleanAudioOut,
					RawParameter: &TranscodeRawParameter{
						Container:   "mp3",
						RemoveVideo: 1,
						AudioTemplate: &AudioTemplateInfo{
							Codec:        "mp3",
							Bitrate:      0,
							SampleRate:   0,
							AudioChannel: 2,
						},
					},
				},
				{
					OutputObjectPath: cleanVideoOut,
					RawParameter: &TranscodeRawParameter{
						Container:   "mp4",
						RemoveAudio: 1,
						VideoTemplate: &VideoTemplateInfo{
							Codec:   "h264",
							Fps:     0,
							Bitrate: 0,
						},
					},
				},
			},
		},
		SessionId: strings.TrimSpace(sessionID),
	}, nil
}

// TaskDetailResult normalizes DescribeTaskDetail responses across EditMediaTask,
// WorkflowTask, and SmartSubtitlesTask.
type TaskDetailResult struct {
	TaskID          string
	TaskType        string
	Status          string // WAITING | PROCESSING | SUCCESS | FAIL
	Progress        int64
	OutputPaths     []string
	SubtitlePaths   []string
	DurationSeconds float64
	ErrorCode       string
	ErrorMessage    string
}

type describeTaskDetailEnvelope struct {
	Response struct {
		TaskType           string                `json:"TaskType"`
		Status             string                `json:"Status"`
		EditMediaTask      *editMediaTaskDetail  `json:"EditMediaTask,omitempty"`
		WorkflowTask       *workflowTaskDetail   `json:"WorkflowTask,omitempty"`
		SmartSubtitlesTask *smartSubtitlesResult `json:"SmartSubtitlesTask,omitempty"`
		Error              *APIError             `json:"Error,omitempty"`
	} `json:"Response"`
}

type editMediaTaskDetail struct {
	TaskId   string           `json:"TaskId"`
	Status   string           `json:"Status"`
	ErrCode  int64            `json:"ErrCode"`
	Message  string           `json:"Message"`
	Progress *int64           `json:"Progress,omitempty"`
	MetaData *mediaMetaDetail `json:"MetaData,omitempty"`
	Output   *editMediaOutput `json:"Output,omitempty"`
}

type editMediaOutput struct {
	OutputObjectPath string           `json:"OutputObjectPath,omitempty"`
	Path             string           `json:"Path,omitempty"`
	Duration         *float64         `json:"Duration,omitempty"`
	MetaData         *mediaMetaDetail `json:"MetaData,omitempty"`
}

type workflowTaskDetail struct {
	TaskId                   string                    `json:"TaskId"`
	Status                   string                    `json:"Status"`
	ErrCode                  int64                     `json:"ErrCode"`
	Message                  string                    `json:"Message"`
	MetaData                 *mediaMetaDetail          `json:"MetaData,omitempty"`
	MediaProcessResultSet    []*mediaProcessResultItem `json:"MediaProcessResultSet,omitempty"`
	SmartSubtitlesTaskResult []*smartSubtitlesResult   `json:"SmartSubtitlesTaskResult,omitempty"`
}

type mediaMetaDetail struct {
	Duration      *float64 `json:"Duration,omitempty"`
	VideoDuration *float64 `json:"VideoDuration,omitempty"`
	AudioDuration *float64 `json:"AudioDuration,omitempty"`
}

type mediaProcessResultItem struct {
	Type          string               `json:"Type"`
	TranscodeTask *transcodeTaskDetail `json:"TranscodeTask,omitempty"`
}

type transcodeTaskDetail struct {
	Status     string           `json:"Status"`
	ErrCodeExt string           `json:"ErrCodeExt"`
	ErrCode    int64            `json:"ErrCode"`
	Message    string           `json:"Message"`
	Progress   *int64           `json:"Progress,omitempty"`
	Output     *transcodeOutput `json:"Output,omitempty"`
}

type transcodeOutput struct {
	Path     string   `json:"Path"`
	Duration *float64 `json:"Duration,omitempty"`
}

// smartSubtitlesResult mirrors official Tencent MPS SmartSubtitlesResult array items
// inside WorkflowTask.SmartSubtitlesTaskResult.
type smartSubtitlesResult struct {
	Type            string                    `json:"Type,omitempty"`
	AsrFullTextTask *smartSubtitleSubtaskItem `json:"AsrFullTextTask,omitempty"`
	TransTextTask   *smartSubtitleSubtaskItem `json:"TransTextTask,omitempty"`
	// Direct subtask fields when returned flat at top-level SmartSubtitlesTask.
	Status     string                `json:"Status,omitempty"`
	ErrCodeExt string                `json:"ErrCodeExt,omitempty"`
	ErrCode    int64                 `json:"ErrCode,omitempty"`
	Message    string                `json:"Message,omitempty"`
	Progress   *int64                `json:"Progress,omitempty"`
	Output     *smartSubtitlesOutput `json:"Output,omitempty"`
}

type smartSubtitleSubtaskItem struct {
	Status     string                `json:"Status"`
	ErrCodeExt string                `json:"ErrCodeExt"`
	ErrCode    int64                 `json:"ErrCode"`
	Message    string                `json:"Message"`
	Progress   *int64                `json:"Progress,omitempty"`
	Output     *smartSubtitlesOutput `json:"Output,omitempty"`
}

type smartSubtitlesOutput struct {
	Path                  string               `json:"Path,omitempty"`
	SubtitlePath          string               `json:"SubtitlePath,omitempty"`
	OriginSubtitlePath    string               `json:"OriginSubtitlePath,omitempty"`
	TranslateSubtitlePath string               `json:"TranslateSubtitlePath,omitempty"`
	SubtitleInfo          *smartSubtitleInfo   `json:"SubtitleInfo,omitempty"`
	SubtitleResults       []*smartSubtitleInfo `json:"SubtitleResults,omitempty"`
	Duration              *float64             `json:"Duration,omitempty"`
}

type smartSubtitleInfo struct {
	Path     string `json:"Path,omitempty"`
	Format   string `json:"Format,omitempty"`
	Language string `json:"Language,omitempty"`
}

// ParseDescribeTaskDetail extracts unified status, output COS paths, subtitle paths,
// output duration, and error details from a Tencent MPS DescribeTaskDetail JSON payload.
func ParseDescribeTaskDetail(raw []byte, expectedTaskID string) (*TaskDetailResult, error) {
	var env describeTaskDetailEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, errors.New("invalid MPS DescribeTaskDetail payload")
	}
	if env.Response.Error != nil {
		return nil, fmt.Errorf("MPS DescribeTaskDetail error %s: %s", env.Response.Error.Code, env.Response.Error.Message)
	}
	res := &TaskDetailResult{
		TaskID:   expectedTaskID,
		TaskType: strings.TrimSpace(env.Response.TaskType),
	}

	topStatus := strings.ToUpper(strings.TrimSpace(env.Response.Status))
	switch topStatus {
	case "WAITING":
		res.Status = "WAITING"
		return res, nil
	case "PROCESSING":
		res.Status = "PROCESSING"
		res.Progress = extractTaskProgress(&env)
		return res, nil
	case "FINISH":
	default:
		return nil, fmt.Errorf("unknown MPS task status %q", topStatus)
	}

	if env.Response.EditMediaTask != nil {
		return parseEditMediaTaskFinish(env.Response.EditMediaTask, res)
	}
	if env.Response.SmartSubtitlesTask != nil {
		return parseSmartSubtitlesArrayFinish([]*smartSubtitlesResult{env.Response.SmartSubtitlesTask}, res, 0)
	}
	if env.Response.WorkflowTask != nil {
		return parseWorkflowTaskFinish(env.Response.WorkflowTask, res)
	}
	return nil, errors.New("MPS FINISH response is missing task result")
}

func extractTaskProgress(env *describeTaskDetailEnvelope) int64 {
	if env == nil {
		return 0
	}
	if em := env.Response.EditMediaTask; em != nil && em.Progress != nil {
		return clampProgress(*em.Progress)
	}
	if st := env.Response.SmartSubtitlesTask; st != nil {
		for _, sub := range collectSmartSubtitleSubtasks(st) {
			if sub.Progress != nil {
				return clampProgress(*sub.Progress)
			}
		}
	}
	if wf := env.Response.WorkflowTask; wf != nil {
		for _, item := range wf.SmartSubtitlesTaskResult {
			for _, sub := range collectSmartSubtitleSubtasks(item) {
				if sub.Progress != nil {
					return clampProgress(*sub.Progress)
				}
			}
		}
		for _, item := range wf.MediaProcessResultSet {
			if item != nil && item.TranscodeTask != nil && item.TranscodeTask.Progress != nil {
				return clampProgress(*item.TranscodeTask.Progress)
			}
		}
	}
	return 0
}

func collectSmartSubtitleSubtasks(item *smartSubtitlesResult) []*smartSubtitleSubtaskItem {
	if item == nil {
		return nil
	}
	var out []*smartSubtitleSubtaskItem
	if item.AsrFullTextTask != nil {
		out = append(out, item.AsrFullTextTask)
	}
	if item.TransTextTask != nil {
		out = append(out, item.TransTextTask)
	}
	if item.Status != "" || item.Output != nil || item.ErrCode != 0 || item.ErrCodeExt != "" {
		out = append(out, &smartSubtitleSubtaskItem{
			Status:     item.Status,
			ErrCodeExt: item.ErrCodeExt,
			ErrCode:    item.ErrCode,
			Message:    item.Message,
			Progress:   item.Progress,
			Output:     item.Output,
		})
	}
	return out
}

func parseEditMediaTaskFinish(em *editMediaTaskDetail, res *TaskDetailResult) (*TaskDetailResult, error) {
	if em.TaskId != "" && res.TaskID != "" && em.TaskId != res.TaskID {
		return nil, errors.New("MPS EditMedia task identity mismatch")
	}
	if em.ErrCode != 0 || strings.EqualFold(strings.TrimSpace(em.Status), "FAIL") {
		res.Status = "FAIL"
		res.ErrorCode = fmt.Sprintf("EditMediaErr_%d", em.ErrCode)
		res.ErrorMessage = strings.TrimSpace(em.Message)
		return res, nil
	}
	if em.Status != "" && !strings.EqualFold(strings.TrimSpace(em.Status), "SUCCESS") && !strings.EqualFold(strings.TrimSpace(em.Status), "FINISH") {
		if strings.EqualFold(strings.TrimSpace(em.Status), "PROCESSING") {
			res.Status = "PROCESSING"
			if em.Progress != nil {
				res.Progress = clampProgress(*em.Progress)
			}
			return res, nil
		}
		return nil, fmt.Errorf("unknown EditMediaTask status %q", em.Status)
	}
	if em.Output == nil {
		return nil, errors.New("MPS EditMedia completion is missing Output")
	}
	outPath := strings.TrimSpace(em.Output.OutputObjectPath)
	if outPath == "" {
		outPath = strings.TrimSpace(em.Output.Path)
	}
	if outPath == "" {
		return nil, errors.New("MPS EditMedia completion is missing output path")
	}
	dur := extractDetailDuration(em.MetaData)
	if dur == 0 {
		dur = extractDetailDuration(em.Output.MetaData)
	}
	if em.Output.Duration != nil && *em.Output.Duration > 0 {
		dur = *em.Output.Duration
	}
	res.Status = "SUCCESS"
	res.Progress = 100
	res.OutputPaths = []string{strings.TrimPrefix(outPath, "/")}
	res.DurationSeconds = dur
	return res, nil
}

func parseSmartSubtitlesArrayFinish(items []*smartSubtitlesResult, res *TaskDetailResult, fallbackDur float64) (*TaskDetailResult, error) {
	var subs []string
	seen := make(map[string]struct{})
	addSub := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		lower := strings.ToLower(trimmed)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return
		}
		cleaned := strings.TrimPrefix(trimmed, "/")
		if cleaned == "" {
			return
		}
		if _, dup := seen[cleaned]; !dup {
			seen[cleaned] = struct{}{}
			subs = append(subs, cleaned)
		}
	}

	dur := fallbackDur
	for _, entry := range items {
		for _, sub := range collectSmartSubtitleSubtasks(entry) {
			status := strings.ToUpper(strings.TrimSpace(sub.Status))
			switch status {
			case "PROCESSING":
				res.Status = "PROCESSING"
				if sub.Progress != nil {
					res.Progress = clampProgress(*sub.Progress)
				}
				return res, nil
			case "FAIL":
				res.Status = "FAIL"
				res.ErrorCode = strings.TrimSpace(sub.ErrCodeExt)
				if res.ErrorCode == "" && sub.ErrCode != 0 {
					res.ErrorCode = fmt.Sprintf("SmartSubtitlesErr_%d", sub.ErrCode)
				}
				res.ErrorMessage = strings.TrimSpace(sub.Message)
				return res, nil
			case "SUCCESS", "FINISH", "":
				if sub.ErrCode != 0 {
					res.Status = "FAIL"
					res.ErrorCode = fmt.Sprintf("SmartSubtitlesErr_%d", sub.ErrCode)
					res.ErrorMessage = strings.TrimSpace(sub.Message)
					return res, nil
				}
				if sub.Output == nil {
					continue
				}
				// Official MPS returns SubtitlePath as a temporary http(s) download URL,
				// whereas Path / OriginSubtitlePath / TranslateSubtitlePath / SubtitleInfo.Path
				// / SubtitleResults[].Path hold COS object paths. Ignore SubtitlePath URL.
				addSub(sub.Output.OriginSubtitlePath)
				addSub(sub.Output.Path)
				if sub.Output.SubtitleInfo != nil {
					addSub(sub.Output.SubtitleInfo.Path)
				}
				for _, sr := range sub.Output.SubtitleResults {
					if sr != nil {
						addSub(sr.Path)
					}
				}
				addSub(sub.Output.TranslateSubtitlePath)
				if sub.Output.Duration != nil && *sub.Output.Duration > dur {
					dur = *sub.Output.Duration
				}
			default:
				return nil, fmt.Errorf("unknown MPS SmartSubtitles status %q", sub.Status)
			}
		}
	}

	if len(subs) == 0 {
		return nil, errors.New("MPS SmartSubtitles completion has no subtitle output path")
	}
	res.Status = "SUCCESS"
	res.Progress = 100
	res.SubtitlePaths = subs
	res.OutputPaths = append([]string(nil), subs...)
	res.DurationSeconds = dur
	return res, nil
}

func parseWorkflowTaskFinish(wf *workflowTaskDetail, res *TaskDetailResult) (*TaskDetailResult, error) {
	if wf.TaskId != "" && res.TaskID != "" && wf.TaskId != res.TaskID {
		return nil, errors.New("MPS WorkflowTask identity mismatch")
	}
	if wf.ErrCode != 0 {
		res.Status = "FAIL"
		res.ErrorCode = fmt.Sprintf("WorkflowErr_%d", wf.ErrCode)
		res.ErrorMessage = strings.TrimSpace(wf.Message)
		return res, nil
	}
	if strings.EqualFold(strings.TrimSpace(wf.Status), "FAIL") {
		res.Status = "FAIL"
		res.ErrorCode = "mps_workflow_failed"
		res.ErrorMessage = strings.TrimSpace(wf.Message)
		return res, nil
	}
	metaDur := extractDetailDuration(wf.MetaData)

	if len(wf.SmartSubtitlesTaskResult) > 0 {
		return parseSmartSubtitlesArrayFinish(wf.SmartSubtitlesTaskResult, res, metaDur)
	}

	if len(wf.MediaProcessResultSet) > 0 {
		var outputs []string
		maxDur := metaDur
		for _, item := range wf.MediaProcessResultSet {
			if item == nil || item.TranscodeTask == nil {
				continue
			}
			tr := item.TranscodeTask
			switch strings.ToUpper(strings.TrimSpace(tr.Status)) {
			case "PROCESSING":
				res.Status = "PROCESSING"
				if tr.Progress != nil {
					res.Progress = clampProgress(*tr.Progress)
				}
				return res, nil
			case "FAIL":
				res.Status = "FAIL"
				res.ErrorCode = strings.TrimSpace(tr.ErrCodeExt)
				if res.ErrorCode == "" && tr.ErrCode != 0 {
					res.ErrorCode = fmt.Sprintf("TranscodeErr_%d", tr.ErrCode)
				}
				res.ErrorMessage = strings.TrimSpace(tr.Message)
				return res, nil
			case "SUCCESS":
				if tr.Output == nil || strings.TrimSpace(tr.Output.Path) == "" {
					return nil, errors.New("MPS Transcode completion is missing Output.Path")
				}
				outputs = append(outputs, strings.TrimPrefix(strings.TrimSpace(tr.Output.Path), "/"))
				if tr.Output.Duration != nil && *tr.Output.Duration > maxDur {
					maxDur = *tr.Output.Duration
				}
			default:
				return nil, fmt.Errorf("unknown MPS Transcode status %q", tr.Status)
			}
		}
		if len(outputs) > 0 {
			res.Status = "SUCCESS"
			res.Progress = 100
			res.OutputPaths = outputs
			res.DurationSeconds = maxDur
			return res, nil
		}
	}
	return nil, errors.New("MPS WorkflowTask has no recognized subtask result")
}

func extractDetailDuration(meta *mediaMetaDetail) float64 {
	if meta == nil {
		return 0
	}
	if meta.Duration != nil && *meta.Duration > 0 {
		return *meta.Duration
	}
	if meta.VideoDuration != nil && *meta.VideoDuration > 0 {
		return *meta.VideoDuration
	}
	if meta.AudioDuration != nil && *meta.AudioDuration > 0 {
		return *meta.AudioDuration
	}
	return 0
}

func clampProgress(v int64) int64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
