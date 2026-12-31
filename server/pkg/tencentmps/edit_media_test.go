package tencentmps

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestBuildEditMediaComposeRequestOfficialWireContract(t *testing.T) {
	vol := 1.2
	transDur := 1.0
	one := 1.0

	req, dur, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u101/mjob_123/final_cut.mp4",
		SessionID:        "mjob_123",
		CanvasColor:      "#000000",
		Width:            1920,
		Height:           1080,
		Fps:              30,
		Codec:            "h264",
		Container:        "mp4",
		Tracks: []ComposeInputTrack{
			{
				Type: "video",
				Items: []ComposeInputItem{
					{
						Type:               "video",
						ObjectKey:          "sync/blobs/v1/u101/aa/" + strings.Repeat("a", 64),
						SourceStartTime:    2,
						SourceDuration:     8,
						Duration:           8,
						Speed:              &one,
						AudioOperations:    []ComposeInputAudioOp{{Type: "volume", Volume: &vol}},
						Transition:         "crossfade",
						TransitionDuration: &transDur,
					},
					{
						Type:      "image",
						ObjectKey: "sync/blobs/v1/u101/bb/" + strings.Repeat("b", 64),
						Duration:  3,
					},
					{
						Type:     "empty",
						Duration: 2,
					},
				},
			},
			{
				Type: "audio",
				Items: []ComposeInputItem{
					{
						Type:      "audio",
						ObjectKey: "sync/blobs/v1/u101/cc/" + strings.Repeat("c", 64),
						Duration:  10,
					},
				},
			},
			{
				Type: "subtitle",
				Items: []ComposeInputItem{
					{
						Type:      "subtitle",
						Text:      "Hello BeefTV",
						Duration:  5,
						FontSize:  36,
						FontColor: "#FFFFFF",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dur != 13.0 {
		t.Fatalf("expected duration 13.0, got %v", dur)
	}
	if req.OutputConfig != nil {
		t.Fatalf("expected OutputConfig to be omitted when ComposeConfig is present")
	}
	if len(req.FileInfos) != 3 {
		t.Fatalf("expected 3 FileInfos entries, got %d", len(req.FileInfos))
	}
	if req.ComposeConfig.Canvas == nil || req.ComposeConfig.Canvas.Width != 1920 || req.ComposeConfig.Canvas.Height != 1080 {
		t.Fatalf("unexpected Canvas: %+v", req.ComposeConfig.Canvas)
	}
	if req.ComposeConfig.TargetInfo.VideoStream == nil || req.ComposeConfig.TargetInfo.VideoStream.Codec != "H.264" || req.ComposeConfig.TargetInfo.VideoStream.Fps != 30 {
		t.Fatalf("unexpected VideoStream: %+v", req.ComposeConfig.TargetInfo.VideoStream)
	}
	if len(req.ComposeConfig.Styles) != 1 || req.ComposeConfig.Styles[0].Subtitle.FontColor != "#FFFFFFFF" {
		t.Fatalf("unexpected Styles: %+v", req.ComposeConfig.Styles)
	}
	subStyle := req.ComposeConfig.Styles[0].Subtitle
	if subStyle.FontType != "SimHei" || subStyle.FontAlign != "Center" || subStyle.MarginBottom == "" || subStyle.Height == "" || subStyle.BorderWidth == "" || subStyle.BorderColor == "" {
		t.Fatalf("expected full subtitle layout/outline style fields, got %+v", subStyle)
	}

	raw, _ := json.Marshal(req)
	var wire map[string]any
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("json unmarshal failed: %v", err)
	}
	if _, hasOutCfg := wire["OutputConfig"]; hasOutCfg {
		t.Fatalf("OutputConfig must not be present in compose wire JSON")
	}
	cc := wire["ComposeConfig"].(map[string]any)
	tracks := cc["Tracks"].([]any)
	// Subtitle track mapped to "Title" and placed BEFORE Video so video never occludes subtitles (MPS Z-order: earlier = on top).
	titleTrack := tracks[0].(map[string]any)
	if titleTrack["Type"] != "Title" {
		t.Fatalf("expected Title track at index 0 for MPS Z-order, got %v", titleTrack["Type"])
	}
	// Check official item keys ("Video", "Transition", "Image", "Empty")
	vTrack := tracks[1].(map[string]any)
	vItems := vTrack["Items"].([]any)
	firstItem := vItems[0].(map[string]any)
	vBody := firstItem["Video"].(map[string]any)
	srcMedia := vBody["SourceMedia"].(map[string]any)
	if srcMedia["FileId"] != "src_0" || srcMedia["StartTime"] != "2s" || srcMedia["EndTime"] != "10s" {
		t.Fatalf("unexpected ComposeSourceMedia wire JSON: %+v", srcMedia)
	}
	if _, hasType := srcMedia["Type"]; hasType {
		t.Fatalf("ComposeSourceMedia must not have Type field")
	}
	if vItems[1].(map[string]any)["Transition"] == nil {
		t.Fatalf("expected Transition item between video and image clips")
	}
	if vItems[3].(map[string]any)["Empty"].(map[string]any)["Duration"] != "2s" {
		t.Fatalf("unexpected Empty item wire JSON: %+v", vItems[3])
	}

	httpReq, _ := http.NewRequest(http.MethodPost, DefaultEndpoint, nil)
	if signErr := SignRequest(httpReq, "mps|ap-guangzhou|sync-bucket-1250000000|AKID1|SK1", "EditMedia", "ap-guangzhou", raw, 1700000000); signErr != nil {
		t.Fatalf("SignRequest failed: %v", signErr)
	}
	if httpReq.Header.Get("X-TC-Action") != "EditMedia" || httpReq.Header.Get("X-TC-Version") != APIVersion {
		t.Fatalf("unexpected TC headers: %+v", httpReq.Header)
	}

	// Verify TrackStartTime: 5 on Video, Image, Audio clips at cursor 0 preserves TrackTime.Start == "5s"
	tsReq, tsDur, tsErr := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u101/mjob_ts/ts_cut.mp4",
		Container:        "mp4",
		Tracks: []ComposeInputTrack{
			{Type: "video", Items: []ComposeInputItem{{Type: "video", ObjectKey: "sync/blobs/v1/u101/aa/" + strings.Repeat("a", 64), TrackStartTime: 5, Duration: 4}}},
			{Type: "image", Items: []ComposeInputItem{{Type: "image", ObjectKey: "sync/blobs/v1/u101/bb/" + strings.Repeat("b", 64), TrackStartTime: 5, Duration: 3}}},
			{Type: "audio", Items: []ComposeInputItem{{Type: "audio", ObjectKey: "sync/blobs/v1/u101/cc/" + strings.Repeat("c", 64), TrackStartTime: 5, Duration: 2}}},
		},
	})
	if tsErr != nil || tsDur != 9.0 {
		t.Fatalf("unexpected TrackStartTime compose result: dur=%v err=%v", tsDur, tsErr)
	}
	if tsReq.ComposeConfig.Tracks[0].Items[0].Video.TrackTime.Start != "5s" {
		t.Fatalf("expected Video TrackTime.Start=5s, got %+v", tsReq.ComposeConfig.Tracks[0].Items[0].Video.TrackTime)
	}
	if tsReq.ComposeConfig.Tracks[1].Items[0].Image.TrackTime.Start != "5s" {
		t.Fatalf("expected Image TrackTime.Start=5s, got %+v", tsReq.ComposeConfig.Tracks[1].Items[0].Image.TrackTime)
	}
	if tsReq.ComposeConfig.Tracks[2].Items[0].Audio.TrackTime.Start != "5s" {
		t.Fatalf("expected Audio TrackTime.Start=5s, got %+v", tsReq.ComposeConfig.Tracks[2].Items[0].Audio.TrackTime)
	}
}

func TestComposeValidationLimitsAndRejections(t *testing.T) {
	validKey := "sync/blobs/v1/u1/aa/" + strings.Repeat("a", 64)

	// 1. >10 video tracks rejected
	tracks11 := make([]ComposeInputTrack, 11)
	for i := range tracks11 {
		tracks11[i] = ComposeInputTrack{
			Type:  "video",
			Items: []ComposeInputItem{{Type: "video", ObjectKey: validKey, Duration: 1}},
		}
	}
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks:           tracks11,
	}); err == nil {
		t.Fatalf("expected >10 video tracks to fail")
	}

	// 2. >500 total items rejected
	items501 := make([]ComposeInputItem, 501)
	for i := range items501 {
		items501[i] = ComposeInputItem{Type: "video", ObjectKey: validKey, Duration: 1}
	}
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks:           []ComposeInputTrack{{Type: "video", Items: items501}},
	}); err == nil {
		t.Fatalf("expected >500 items to fail")
	}

	// 3. >3600s total duration rejected
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks: []ComposeInputTrack{{
			Type:  "video",
			Items: []ComposeInputItem{{Type: "video", ObjectKey: validKey, Duration: 3601}},
		}},
	}); err == nil {
		t.Fatalf("expected >3600s duration to fail")
	}

	// 4. Unsupported container "mov" rejected for compose
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mov",
		Container:        "mov",
		Tracks: []ComposeInputTrack{{
			Type:  "video",
			Items: []ComposeInputItem{{Type: "video", ObjectKey: validKey, Duration: 5}},
		}},
	}); err == nil {
		t.Fatalf("expected mov container to be rejected for compose")
	}

	// 5. Unsupported FadeIn, non-1.0 Speed, Volume > 5, fractional Transition, and orphan Transition rejected
	fadeDur := 0.5
	badSpeed := 1.5
	badVol := 5.5
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region: "ap-guangzhou", Bucket: "sync-bucket-1250000000", OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks: []ComposeInputTrack{{
			Type: "video",
			Items: []ComposeInputItem{{
				Type: "video", ObjectKey: validKey, Duration: 5,
				AudioOperations: []ComposeInputAudioOp{{Type: "fade_in", Duration: &fadeDur}},
			}},
		}},
	}); err == nil {
		t.Fatalf("expected fade_in to be rejected")
	}
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region: "ap-guangzhou", Bucket: "sync-bucket-1250000000", OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks: []ComposeInputTrack{{
			Type: "video", Items: []ComposeInputItem{{Type: "video", ObjectKey: validKey, Duration: 5, Speed: &badSpeed}},
		}},
	}); err == nil {
		t.Fatalf("expected non-1.0 speed to be rejected")
	}
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region: "ap-guangzhou", Bucket: "sync-bucket-1250000000", OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks: []ComposeInputTrack{{
			Type: "video",
			Items: []ComposeInputItem{{
				Type: "video", ObjectKey: validKey, Duration: 5,
				AudioOperations: []ComposeInputAudioOp{{Type: "volume", Volume: &badVol}},
			}},
		}},
	}); err == nil {
		t.Fatalf("expected volume > 5 to be rejected")
	}
	if _, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region: "ap-guangzhou", Bucket: "sync-bucket-1250000000", OutputObjectPath: "/sync/mps-out/v1/u1/job1/out.mp4",
		Tracks: []ComposeInputTrack{{
			Type:  "video",
			Items: []ComposeInputItem{{Type: "video", ObjectKey: validKey, Duration: 5, Transition: "crossfade", TransitionDuration: &fadeDur}},
		}},
	}); err == nil {
		t.Fatalf("expected fractional/trailing transition to be rejected")
	}

	// 6. Filename chars validation
	if !ValidOutputFilename("my_cut-01") {
		t.Fatalf("expected valid filename")
	}
	if ValidOutputFilename("bad/name") || ValidOutputFilename("bad.name") || ValidOutputFilename(strings.Repeat("a", 65)) || ValidOutputFilename("") {
		t.Fatalf("expected invalid filenames to be rejected")
	}
}

func TestTrimBatchSeparateAudioTranscodeAndASROfficialPayloads(t *testing.T) {
	// Trim batch max 32 segments
	segs33 := make([]TrimBatchSegment, 33)
	for i := range segs33 {
		segs33[i] = TrimBatchSegment{
			StartTime:        float64(i),
			EndTime:          float64(i + 1),
			OutputObjectPath: "/sync/mps-out/v1/u1/job1/seg.mp4",
		}
	}
	if _, _, err := BuildEditMediaTrimBatchRequests("ap-guangzhou", "sync-bucket-1250000000", "/sync/blobs/v1/u1/aa/file", "mp4", "sess1", segs33); err == nil {
		t.Fatalf("expected >32 trim segments to fail")
	}

	segs2 := []TrimBatchSegment{
		{StartTime: 0, EndTime: 5, OutputObjectPath: "/sync/mps-out/v1/u1/job1/seg_01.mp4"},
		{StartTime: 10, EndTime: 22, OutputObjectPath: "/sync/mps-out/v1/u1/job1/seg_02.mp4"},
	}
	reqs, totalDur, err := BuildEditMediaTrimBatchRequests("ap-guangzhou", "sync-bucket-1250000000", "/sync/blobs/v1/u1/aa/file", "mp4", "sess1", segs2)
	if err != nil || len(reqs) != 2 || totalDur != 17.0 {
		t.Fatalf("unexpected trim_batch result: len=%d dur=%v err=%v", len(reqs), totalDur, err)
	}

	sepReq, err := BuildSeparateAudioRequest("ap-guangzhou", "sync-bucket-1250000000", "/sync/blobs/v1/u1/aa/file", "/sync/mps-out/v1/u1/job1/audio.mp3", "/sync/mps-out/v1/u1/job1/silent.mp4", "sess2")
	if err != nil || len(sepReq.MediaProcessTask.TranscodeTaskSet) != 2 {
		t.Fatalf("unexpected separate_audio req: %+v err=%v", sepReq, err)
	}
	sepWireBytes, _ := json.Marshal(sepReq)
	sepWire := string(sepWireBytes)
	for _, key := range []string{`"Codec":"mp3"`, `"Bitrate":0`, `"SampleRate":0`, `"AudioChannel":2`, `"Codec":"h264"`, `"Fps":0`} {
		if !strings.Contains(sepWire, key) {
			t.Fatalf("expected separate_audio wire to contain %s, got: %s", key, sepWire)
		}
	}

	if _, err := BuildTranscodePlaybackRequest("ap-guangzhou", "sync-bucket-1250000000", "/sync/blobs/v1/u1/aa/file", "/sync/mps-out/v1/u1/job1/playback.mp4", "sess3", 4097, 1080, 30); err == nil {
		t.Fatalf("expected H.264 width > 4096 to fail")
	}
	pbReq, err := BuildTranscodePlaybackRequest("ap-guangzhou", "sync-bucket-1250000000", "/sync/blobs/v1/u1/aa/file", "/sync/mps-out/v1/u1/job1/playback.mp4", "sess3", 1920, 1080, 30)
	if err != nil || pbReq.MediaProcessTask.TranscodeTaskSet[0].Definition != 0 || pbReq.MediaProcessTask.TranscodeTaskSet[0].RawParameter.VideoTemplate.Codec != "h264" {
		t.Fatalf("unexpected transcode_playback req: %+v err=%v", pbReq, err)
	}
	pbWireBytes, _ := json.Marshal(pbReq)
	pbWire := string(pbWireBytes)
	for _, key := range []string{`"Codec":"h264"`, `"Fps":30`, `"Bitrate":0`, `"Codec":"aac"`, `"SampleRate":0`, `"AudioChannel":2`} {
		if !strings.Contains(pbWire, key) {
			t.Fatalf("expected transcode_playback wire to contain %s, got: %s", key, pbWire)
		}
	}

	if _, err := BuildASRTranscribeRequest(ASRTranscribeSpec{
		Region:          "ap-guangzhou",
		Bucket:          "sync-bucket-1250000000",
		InputObjectKey:  "/sync/blobs/v1/u1/aa/file",
		OutputDir:       "/sync/mps-out/v1/u1/job1/",
		HotWordsLibrary: "bad/lib!",
	}); err == nil {
		t.Fatalf("expected invalid hotwords library id to fail")
	}

	asrReq, err := BuildASRTranscribeRequest(ASRTranscribeSpec{
		Region:           "ap-guangzhou",
		Bucket:           "sync-bucket-1250000000",
		InputObjectKey:   "/sync/blobs/v1/u1/aa/file",
		OutputDir:        "/sync/mps-out/v1/u1/job1/",
		OutputObjectPath: "/sync/mps-out/v1/u1/job1/my_sub.srt",
		Language:         "zh_en",
		Format:           "srt",
		TranslateTo:      "en",
		HotWordsLibrary:  "lib_123",
		SessionID:        "sess4",
	})
	if err != nil || asrReq.SmartSubtitlesTask == nil || asrReq.SmartSubtitlesTask.Definition != 0 || asrReq.SmartSubtitlesTask.OutputObjectPath != "/sync/mps-out/v1/u1/job1/my_sub.srt" {
		t.Fatalf("unexpected ASR req: %+v err=%v", asrReq, err)
	}
	rp := asrReq.SmartSubtitlesTask.RawParameter
	if rp.SubtitleType != 2 || rp.VideoSrcLanguage != "zh_en" || rp.TranslateSwitch != "ON" || rp.TranslateDstLanguage != "en" || rp.AsrHotWordsConfigure.LibraryId != "lib_123" {
		t.Fatalf("unexpected RawSmartSubtitleParameter: %+v", rp)
	}
	asrWire, _ := json.Marshal(asrReq)
	if strings.Contains(string(asrWire), `"Definition"`) {
		t.Fatalf("ASR RawParameter request must omit Definition=0, got: %s", string(asrWire))
	}
	if !strings.Contains(string(asrWire), `"OutputObjectPath":"/sync/mps-out/v1/u1/job1/my_sub.srt"`) {
		t.Fatalf("ASR wire missing OutputObjectPath, got: %s", string(asrWire))
	}
}

func TestParseDescribeTaskDetailOfficialArrayAndVTT(t *testing.T) {
	editPayload := []byte(`{
		"Response": {
			"TaskType": "EditMediaTask",
			"Status": "FINISH",
			"EditMediaTask": {
				"TaskId": "mps-edit-1",
				"Status": "SUCCESS",
				"ErrCode": 0,
				"Output": {
					"Path": "/sync/mps-out/v1/u1/job1/out.mp4",
					"MetaData": {"Duration": 42.5}
				}
			}
		}
	}`)
	ed, err := ParseDescribeTaskDetail(editPayload, "mps-edit-1")
	if err != nil || ed.Status != "SUCCESS" || ed.DurationSeconds != 42.5 || len(ed.OutputPaths) != 1 || ed.OutputPaths[0] != "sync/mps-out/v1/u1/job1/out.mp4" {
		t.Fatalf("unexpected EditMediaTask parse: %+v err=%v", ed, err)
	}

	wfPayload := []byte(`{
		"Response": {
			"TaskType": "WorkflowTask",
			"Status": "FINISH",
			"WorkflowTask": {
				"TaskId": "mps-wf-1",
				"Status": "FINISH",
				"ErrCode": 0,
				"MetaData": {"Duration": 18.0},
				"MediaProcessResultSet": [
					{"Type": "Transcode", "TranscodeTask": {"Status": "SUCCESS", "Output": {"Path": "/sync/mps-out/v1/u1/job1/audio.mp3", "Duration": 18.0}}},
					{"Type": "Transcode", "TranscodeTask": {"Status": "SUCCESS", "Output": {"Path": "/sync/mps-out/v1/u1/job1/silent.mp4", "Duration": 18.0}}}
				]
			}
		}
	}`)
	wf, err := ParseDescribeTaskDetail(wfPayload, "mps-wf-1")
	if err != nil || wf.Status != "SUCCESS" || len(wf.OutputPaths) != 2 || wf.DurationSeconds != 18.0 {
		t.Fatalf("unexpected WorkflowTask parse: %+v err=%v", wf, err)
	}

	// Official WorkflowTask.SmartSubtitlesTaskResult array with BOTH SubtitlePath URL (must be ignored) + COS Path
	asrPayload := []byte(`{
		"Response": {
			"TaskType": "WorkflowTask",
			"Status": "FINISH",
			"WorkflowTask": {
				"TaskId": "mps-asr-1",
				"Status": "FINISH",
				"MetaData": {"Duration": 65.0},
				"SmartSubtitlesTaskResult": [
					{
						"Type": "AsrFullTextRecognition",
						"AsrFullTextTask": {
							"Status": "SUCCESS",
							"Output": {
								"SubtitlePath": "https://example.com/sub.srt",
								"Path": "/sync/mps-out/v1/u1/job1/sub.srt",
								"SubtitleInfo": {"Path": "/sync/mps-out/v1/u1/job1/sub.srt", "Format": "srt"}
							}
						}
					}
				]
			}
		}
	}`)
	asr, err := ParseDescribeTaskDetail(asrPayload, "mps-asr-1")
	if err != nil || asr.Status != "SUCCESS" || len(asr.SubtitlePaths) != 1 || asr.SubtitlePaths[0] != "sync/mps-out/v1/u1/job1/sub.srt" || asr.DurationSeconds != 65.0 {
		t.Fatalf("unexpected SmartSubtitlesTaskResult array parse: %+v err=%v", asr, err)
	}

	failPayload := []byte(`{
		"Response": {
			"TaskType": "EditMediaTask",
			"Status": "FINISH",
			"EditMediaTask": {
				"TaskId": "mps-fail-1",
				"Status": "FAIL",
				"ErrCode": 40001,
				"Message": "decode failed"
			}
		}
	}`)
	fl, err := ParseDescribeTaskDetail(failPayload, "mps-fail-1")
	if err != nil || fl.Status != "FAIL" || fl.ErrorCode != "EditMediaErr_40001" {
		t.Fatalf("unexpected FAIL parse: %+v err=%v", fl, err)
	}

	wfFailZeroCode := []byte(`{
		"Response": {
			"TaskType": "WorkflowTask",
			"Status": "FINISH",
			"WorkflowTask": {
				"TaskId": "mps-wf-fail-0",
				"Status": "FAIL",
				"ErrCode": 0,
				"Message": "workflow terminated upstream"
			}
		}
	}`)
	wfFail, err := ParseDescribeTaskDetail(wfFailZeroCode, "mps-wf-fail-0")
	if err != nil || wfFail.Status != "FAIL" || wfFail.ErrorCode != "mps_workflow_failed" {
		t.Fatalf("unexpected WorkflowTask FAIL ErrCode=0 parse: %+v err=%v", wfFail, err)
	}

	wfTopFailWithPartial := []byte(`{
		"Response": {
			"TaskType": "WorkflowTask",
			"Status": "FINISH",
			"WorkflowTask": {
				"TaskId": "mps-wf-top-fail",
				"Status": "FAIL",
				"ErrCode": 0,
				"Message": "post-process failed",
				"SmartSubtitlesTaskResult": [
					{
						"Type": "AsrFullTextRecognition",
						"AsrFullTextTask": {
							"Status": "SUCCESS",
							"Output": {"Path": "/sync/mps-out/v1/u1/job1/sub.srt"}
						}
					}
				]
			}
		}
	}`)
	wfPartialFail, err := ParseDescribeTaskDetail(wfTopFailWithPartial, "mps-wf-top-fail")
	if err != nil || wfPartialFail.Status != "FAIL" || wfPartialFail.ErrorCode != "mps_workflow_failed" {
		t.Fatalf("unexpected top-level WorkflowTask FAIL with partial subtask parse: %+v err=%v", wfPartialFail, err)
	}

	srt := "1\n00:00:00,500 --> 00:00:02,250\n你好 BeefTV\n\n2\n00:00:03,000 --> 00:00:05,100\nSecond line\n"
	tr := ParseSubtitleTranscript(srt, "srt", "zh_en")
	if len(tr.Segments) != 2 || tr.Segments[0].StartMs != 500 || tr.Segments[0].EndMs != 2250 || tr.Segments[1].Text != "Second line" {
		t.Fatalf("unexpected SRT parse: %+v", tr)
	}

	// Single-newline WEBVTT header before first cue must NOT drop the first cue
	vttSingleNewline := "WEBVTT\n00:00.000 --> 00:01.500\nFirst cue\n\n00:02.000 --> 00:03.500\nSecond cue\n"
	trVTT := ParseSubtitleTranscript(vttSingleNewline, "vtt", "en")
	if len(trVTT.Segments) != 2 || trVTT.Segments[0].Text != "First cue" || trVTT.Segments[1].Text != "Second cue" {
		t.Fatalf("unexpected WEBVTT single-newline parse: %+v", trVTT)
	}
}

func TestBuildEditMediaComposeRequestDefaultProportionalScale(t *testing.T) {
	sha := strings.Repeat("a", 64)
	imgSha := strings.Repeat("b", 64)

	// Landscape 16:9 canvas: omitted Width/Height defaults to Width="100%" so MPS scales proportionally.
	landReq, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "na-siliconvalley",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/mjob_land/out.mp4",
		Width:            1920,
		Height:           1080,
		Tracks: []ComposeInputTrack{{
			Type: "video",
			Items: []ComposeInputItem{
				{Type: "video", ObjectKey: "sync/blobs/v1/u1/aa/" + sha, Duration: 5},
				{Type: "image", ObjectKey: "sync/blobs/v1/u1/bb/" + imgSha, Duration: 2},
			},
		}},
	})
	if err != nil {
		t.Fatalf("landscape build failed: %v", err)
	}
	v0 := landReq.ComposeConfig.Tracks[0].Items[0].Video
	if v0.Width != "100%" || v0.Height != "" {
		t.Fatalf("expected landscape video Width=100%% Height='', got Width=%q Height=%q", v0.Width, v0.Height)
	}
	i1 := landReq.ComposeConfig.Tracks[0].Items[1].Image
	if i1.Width != "100%" || i1.Height != "" {
		t.Fatalf("expected landscape image Width=100%% Height='', got Width=%q Height=%q", i1.Width, i1.Height)
	}

	// Portrait 9:16 canvas: omitted Width/Height defaults to Height="100%".
	portReq, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "na-siliconvalley",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/mjob_port/out.mp4",
		Width:            1080,
		Height:           1920,
		Tracks: []ComposeInputTrack{{
			Type: "video",
			Items: []ComposeInputItem{
				{Type: "video", ObjectKey: "sync/blobs/v1/u1/aa/" + sha, Duration: 5},
			},
		}},
	})
	if err != nil {
		t.Fatalf("portrait build failed: %v", err)
	}
	pv0 := portReq.ComposeConfig.Tracks[0].Items[0].Video
	if pv0.Width != "" || pv0.Height != "100%" {
		t.Fatalf("expected portrait video Width='' Height=100%%, got Width=%q Height=%q", pv0.Width, pv0.Height)
	}

	// Explicit caller Width/Height must remain untouched.
	customReq, _, err := BuildEditMediaComposeRequest(ComposeSpec{
		Region:           "na-siliconvalley",
		Bucket:           "sync-bucket-1250000000",
		OutputObjectPath: "/sync/mps-out/v1/u1/mjob_custom/out.mp4",
		Width:            1920,
		Height:           1080,
		Tracks: []ComposeInputTrack{{
			Type: "video",
			Items: []ComposeInputItem{
				{Type: "video", ObjectKey: "sync/blobs/v1/u1/aa/" + sha, Duration: 5, Width: "640px", Height: "360px"},
			},
		}},
	})
	if err != nil {
		t.Fatalf("custom build failed: %v", err)
	}
	cv0 := customReq.ComposeConfig.Tracks[0].Items[0].Video
	if cv0.Width != "640px" || cv0.Height != "360px" {
		t.Fatalf("expected explicit 640px/360px preserved, got Width=%q Height=%q", cv0.Width, cv0.Height)
	}
}
