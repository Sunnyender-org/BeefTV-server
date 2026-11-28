package service

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// A provider callback is the only correlation we keep when the synchronous
// create response is lost mid-flight: without it a submitted generation can
// never be attached, polled or settled, and the reservation is stranded.
// The URL therefore has to be built from the public task id plus a per-task
// signature, and it must be stable for the whole life of the task.
const (
	videoCallbackSecretEnv     = "VIDEO_CALLBACK_SECRET"
	videoCallbackSecretFileEnv = "VIDEO_CALLBACK_SECRET_FILE"
	videoCallbackBaseURLEnv    = "VIDEO_CALLBACK_BASE_URL"

	// VideoCallbackPath is the provider-facing route. It stays outside the
	// authenticated groups: the signature is the credential.
	VideoCallbackPath = constant.VideoCallbackPath

	videoCallbackKeyLabel = "beefapi:v1:video-callback"
)

var videoCallbackKey atomic.Pointer[string]

// deriveVideoCallbackKey separates the signing key from whatever secret it is
// derived from, so a leaked callback signature never exposes the source secret.
func deriveVideoCallbackKey(secret string) string {
	if strings.TrimSpace(secret) == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(videoCallbackKeyLabel))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// resolveVideoCallbackSigningKey prefers an owner-only secret file, then an
// explicit environment value, and finally a key derived from the deployment
// crypto secret. The last fallback keeps the recovery path enabled on a
// deployment that forgot to provision the dedicated secret: silently disabling
// it would reintroduce exactly the stranded-reservation incident it prevents.
func resolveVideoCallbackSigningKey() string {
	source, key := "", ""
	switch {
	case strings.TrimSpace(os.Getenv(videoCallbackSecretFileEnv)) != "":
		secret, err := common.ReadRestrictedSecretFile(videoCallbackSecretEnv, videoCallbackSecretFileEnv)
		if err != nil {
			common.SysError("video callback secret file unusable, falling back to derived key: " + err.Error())
			key, source = deriveVideoCallbackKey(common.CryptoSecret), "derived"
			break
		}
		key, source = deriveVideoCallbackKey(secret), "file"
	case strings.TrimSpace(os.Getenv(videoCallbackSecretEnv)) != "":
		key, source = deriveVideoCallbackKey(strings.TrimSpace(os.Getenv(videoCallbackSecretEnv))), "env"
	default:
		if !common.CryptoSecretConfigured {
			// A key derived from a per-process random secret mints URLs that
			// start failing after a restart or on another replica, which would
			// strand exactly the tasks this route exists to recover. Without a
			// stable key we do not promise a callback at all.
			common.SysError("video callback disabled: no stable signing key; set VIDEO_CALLBACK_SECRET_FILE or CRYPTO_SECRET_FILE")
			return ""
		}
		key, source = deriveVideoCallbackKey(common.CryptoSecret), "derived"
	}
	if key == "" {
		common.SysError("video callback signing key unavailable")
		return ""
	}
	common.SysLog("video callback signing key ready (source=" + source + ")")
	return key
}

func videoCallbackSigningKey() string {
	if cached := videoCallbackKey.Load(); cached != nil {
		return *cached
	}
	key := resolveVideoCallbackSigningKey()
	if key == "" {
		return ""
	}
	videoCallbackKey.CompareAndSwap(nil, &key)
	return *videoCallbackKey.Load()
}

// SetVideoCallbackSigningKeyForTest pins the signing key so tests can assert
// the exact signed URL without depending on the deployment environment.
func SetVideoCallbackSigningKeyForTest(key string) func() {
	previous := videoCallbackKey.Load()
	if key == "" {
		videoCallbackKey.Store(nil)
	} else {
		videoCallbackKey.Store(&key)
	}
	return func() {
		videoCallbackKey.Store(previous)
	}
}

// VideoCallbackBaseURL is the externally reachable origin the provider posts
// back to. ServerAddress is the same origin OAuth and payment callbacks use.
func VideoCallbackBaseURL() string {
	base := strings.TrimSpace(common.GetEnvOrDefaultString(videoCallbackBaseURLEnv, ""))
	if base == "" {
		base = strings.TrimSpace(system_setting.ServerAddress)
	}
	return strings.TrimRight(base, "/")
}

// SignVideoCallbackTaskID returns the query value that proves the callback URL
// was minted by this deployment for this task.
func SignVideoCallbackTaskID(taskID string) string {
	return SignVideoCallbackTaskAttempt(taskID, 0)
}

func SignVideoCallbackTaskAttempt(taskID string, attempt int) string {
	key := videoCallbackSigningKey()
	if key == "" || strings.TrimSpace(taskID) == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte("task:" + taskID))
	if attempt > 0 {
		mac.Write([]byte(fmt.Sprintf(":attempt:%d", attempt)))
	}
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// VerifyVideoCallbackSignature compares signatures in constant time.
func VerifyVideoCallbackSignature(taskID, signature string) bool {
	return VerifyVideoCallbackAttemptSignature(taskID, 0, signature)
}

func VerifyVideoCallbackAttemptSignature(taskID string, attempt int, signature string) bool {
	if attempt < 0 {
		return false
	}
	expected := SignVideoCallbackTaskAttempt(taskID, attempt)
	if expected == "" || signature == "" {
		return false
	}
	return hmac.Equal([]byte(expected), []byte(signature))
}

// VideoCallbackURL returns "" when no base URL is known, which callers treat as
// "this deployment cannot be called back" rather than sending a broken URL.
func VideoCallbackURL(taskID string) string {
	return VideoCallbackURLForAttempt(taskID, 0)
}

func VideoCallbackURLForAttempt(taskID string, attempt int) string {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return ""
	}
	base := VideoCallbackBaseURL()
	if base == "" {
		return ""
	}
	signature := SignVideoCallbackTaskAttempt(taskID, attempt)
	if signature == "" {
		return ""
	}
	callback := base + VideoCallbackPath + url.PathEscape(taskID) + "?sig=" + url.QueryEscape(signature)
	if attempt > 0 {
		callback += fmt.Sprintf("&attempt=%d", attempt)
	}
	return callback
}

// videoCallbackPrefix is the deployment-owned part of a minted callback URL. It
// distinguishes our own URL from one the caller supplied for itself.
func videoCallbackPrefix() string {
	base := VideoCallbackBaseURL()
	if base == "" {
		return ""
	}
	return base + VideoCallbackPath
}

// VideoBatchItemPayload re-points a batch's frozen upstream body at one
// position. A batch freezes a single body and replays it for every position,
// but each position is a separate provider task: replaying position 0's signed
// URL would make the provider call back with the wrong identity, and the fence
// would refuse the real one — stranding the very position this route recovers.
func VideoBatchItemPayload(payload []byte, publicTaskID string) []byte {
	publicTaskID = strings.TrimSpace(publicTaskID)
	if publicTaskID == "" || len(payload) == 0 {
		return payload
	}
	var body map[string]any
	if err := common.Unmarshal(payload, &body); err != nil || body == nil {
		return payload
	}
	changed := false
	if ctxRaw, ok := body["SessionContext"].(string); ok && strings.HasPrefix(strings.TrimSpace(ctxRaw), TaskCallbackContextPrefix) {
		if nextCtx := SignedTaskCallbackContext(publicTaskID, 0); nextCtx != "" && nextCtx != ctxRaw {
			body["SessionContext"] = nextCtx
			changed = true
		}
	}
	_, hasSubApp := body["SubAppId"]
	_, hasCallback := body["callback_url"]
	if !(hasSubApp && !hasCallback) {
		target := VideoCallbackURL(publicTaskID)
		if target != "" {
			current, _ := body["callback_url"].(string)
			current = strings.TrimSpace(current)
			prefix := videoCallbackPrefix()
			// A caller-provided callback belongs to the caller; only our own URL moves.
			if (current == "" || (prefix != "" && strings.HasPrefix(current, prefix))) && current != target {
				body["callback_url"] = target
				changed = true
			}
		}
	}
	if !changed {
		return payload
	}
	encoded, err := common.Marshal(body)
	if err != nil {
		return payload
	}
	return encoded
}

// AcceptVideoCallbackTask publishes or wakes the provider identity a signed
// callback reported. RescueVideoTaskIdentity does the same for an identity this
// deployment already recorded but never attached.
func AcceptVideoCallbackTask(ctx context.Context, publicTaskID, upstreamTaskID string) (model.Task, bool, error) {
	task, attached, err := publishVideoTaskIdentity(ctx, publicTaskID, upstreamTaskID, "provider callback")
	if err == nil {
		MarkChannelCallbackObserved(task.ChannelId, time.Now())
		if task.Status != model.TaskStatusSuccess && task.Status != model.TaskStatusFailure &&
			(attached || !model.IsIntermediateProviderCallbackStatus(model.VideoCallbackStatusFromContext(ctx))) {
			NotifyVideoPollWakeup()
		}
	}
	return task, attached, err
}

// RescueVideoTaskIdentity attaches a provider identity that is already stored on
// the task but never reached the poller. A reconciling task is excluded from
// polling, so without this the reservation could never become a delivery.
func RescueVideoTaskIdentity(ctx context.Context, publicTaskID, upstreamTaskID string) (model.Task, bool, error) {
	var task model.Task
	if err := model.DB.WithContext(ctx).Where("task_id = ?", publicTaskID).First(&task).Error; err != nil {
		return task, false, err
	}
	ctx = model.WithVideoCallbackAttempt(ctx, task.PrivateData.VideoSubmitAttempt)
	return publishVideoTaskIdentity(ctx, publicTaskID, upstreamTaskID, "reconciliation sweep")
}

// publishVideoTaskIdentity performs the two steps the synchronous path also
// performs: publish the identity, then catch the submission's log history up to
// that acceptance. Keeping them together is what stops log_version from running
// ahead of published_log_version, which the video-health backlog metric reads as
// pending billing logs.
func publishVideoTaskIdentity(ctx context.Context, publicTaskID, upstreamTaskID, source string) (model.Task, bool, error) {
	task, attached, err := model.AttachVideoCallbackAcceptance(ctx, publicTaskID, upstreamTaskID, source)
	if err != nil || !attached || task.PrivateData.VideoSubmissionID == "" {
		return task, attached, err
	}
	logCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := PublishVideoSubmissionLogs(logCtx, task.PrivateData.VideoSubmissionID); err != nil {
		common.SysLog("video_submission_log_pending")
	}
	return task, attached, nil
}
