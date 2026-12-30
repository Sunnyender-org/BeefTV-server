package service

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const (
	onlineExperienceIdempotencyKeyMinBytes = 16
	onlineExperienceIdempotencyKeyMaxBytes = 128
	onlineExperiencePromptMaxBytes         = 64 << 10
)

var (
	ErrOnlineExperienceIdempotencyConflict = errors.New("online experience idempotency conflict")
	ErrOnlineExperienceInvalidIdempotency  = errors.New("invalid online experience idempotency key")
	ErrOnlineExperienceTaskNotFound        = errors.New("online experience task not found")
)

type OnlineExperienceTaskPricingSnapshot struct {
	ImagePricing         *types.ImagePricing `json:"image_pricing,omitempty"`
	FreeModel            bool                `json:"free_model"`
	UsePrice             bool                `json:"use_price"`
	ModelPrice           float64             `json:"model_price"`
	ModelRatio           float64             `json:"model_ratio"`
	GroupRatio           float64             `json:"group_ratio"`
	QuotaPerUnit         float64             `json:"quota_per_unit"`
	CompletionRatio      float64             `json:"completion_ratio"`
	CacheRatio           float64             `json:"cache_ratio"`
	ImageRatio           float64             `json:"image_ratio"`
	CacheCreationRatio   float64             `json:"cache_creation_ratio"`
	CacheCreation5mRatio float64             `json:"cache_creation_5m_ratio"`
	CacheCreation1hRatio float64             `json:"cache_creation_1h_ratio"`
	OtherRatios          map[string]float64  `json:"other_ratios,omitempty"`
}

func NewOnlineExperienceTaskPricingSnapshot(priceData types.PriceData) OnlineExperienceTaskPricingSnapshot {
	var imagePricing *types.ImagePricing
	if priceData.ImagePricing != nil {
		copy := *priceData.ImagePricing
		imagePricing = &copy
	}
	otherRatios := make(map[string]float64, len(priceData.OtherRatios))
	for key, value := range priceData.OtherRatios {
		otherRatios[key] = value
	}
	return OnlineExperienceTaskPricingSnapshot{
		ImagePricing:         imagePricing,
		FreeModel:            priceData.FreeModel,
		UsePrice:             priceData.UsePrice,
		ModelPrice:           priceData.ModelPrice,
		ModelRatio:           priceData.ModelRatio,
		GroupRatio:           priceData.GroupRatioInfo.GroupRatio,
		QuotaPerUnit:         common.QuotaPerUnit,
		CompletionRatio:      priceData.CompletionRatio,
		CacheRatio:           priceData.CacheRatio,
		ImageRatio:           priceData.ImageRatio,
		CacheCreationRatio:   priceData.CacheCreationRatio,
		CacheCreation5mRatio: priceData.CacheCreation5mRatio,
		CacheCreation1hRatio: priceData.CacheCreation1hRatio,
		OtherRatios:          otherRatios,
	}
}

// calculateOnlineExperienceImageActualQuota mirrors the image endpoint's
// PostTextConsumeQuota math using immutable pricing plus the usage captured by
// the executor. Providers without usage (type 58/59) retain ImageHelper's
// one-token fallback; type 1 preserves a real upstream usage object.
func calculateOnlineExperienceImageActualQuota(snapshot OnlineExperienceTaskPricingSnapshot, usage dto.Usage) (int64, error) {
	usage = normalizeOnlineExperienceImageUsage(usage)
	if snapshot.FreeModel {
		return 0, nil
	}
	// -1 is the canonical token-pricing sentinel emitted by ModelPriceHelper.
	if snapshot.ModelPrice < 0 && (snapshot.UsePrice || snapshot.ModelPrice != -1) {
		return 0, errors.New("invalid online experience model price")
	}
	values := []float64{
		math.Max(snapshot.ModelPrice, 0),
		snapshot.ModelRatio,
		snapshot.GroupRatio,
		snapshot.QuotaPerUnit,
		snapshot.CompletionRatio,
		snapshot.CacheRatio,
		snapshot.ImageRatio,
		snapshot.CacheCreationRatio,
		snapshot.CacheCreation5mRatio,
		snapshot.CacheCreation1hRatio,
	}
	for _, value := range values {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return 0, errors.New("invalid online experience pricing snapshot")
		}
	}
	multiplier := decimal.NewFromInt(1)
	hasN := false
	for key, value := range snapshot.OtherRatios {
		if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
			return 0, errors.New("invalid online experience pricing ratio")
		}
		if key == "n" {
			hasN = true
		}
		multiplier = multiplier.Mul(decimal.NewFromFloat(value))
	}
	if !hasN {
		// Stage 2 intentionally enforces one Task -> one Artifact and n=1.
		multiplier = multiplier.Mul(decimal.NewFromInt(1))
	}

	var calculated decimal.Decimal
	if snapshot.UsePrice {
		calculated = decimal.NewFromFloat(snapshot.ModelPrice).
			Mul(decimal.NewFromFloat(snapshot.QuotaPerUnit)).
			Mul(decimal.NewFromFloat(snapshot.GroupRatio)).
			Mul(multiplier)
		if snapshot.ImagePricing != nil {
			p := snapshot.ImagePricing
			if p.ReferenceCount < 0 || p.ReferenceCount > 17 || math.IsNaN(p.ReferencePrice) || math.IsInf(p.ReferencePrice, 0) || p.ReferencePrice < 0 {
				return 0, errors.New("invalid image reference pricing snapshot")
			}
			calculated = calculated.Add(decimal.NewFromFloat(p.ReferencePrice).Mul(decimal.NewFromInt(int64(p.ReferenceCount))).
				Mul(decimal.NewFromFloat(snapshot.QuotaPerUnit)).Mul(decimal.NewFromFloat(snapshot.GroupRatio)))
		}
	} else {
		ratio := decimal.NewFromFloat(snapshot.ModelRatio).Mul(decimal.NewFromFloat(snapshot.GroupRatio))
		usageValues := []int{
			usage.PromptTokens,
			usage.CompletionTokens,
			usage.PromptTokensDetails.CachedTokens,
			usage.PromptTokensDetails.GetCacheCreationTokens(),
			usage.ClaudeCacheCreation5mTokens,
			usage.ClaudeCacheCreation1hTokens,
			usage.PromptTokensDetails.ImageTokens,
		}
		for _, value := range usageValues {
			if value < 0 {
				return 0, errors.New("invalid online experience usage")
			}
		}
		prompt := decimal.NewFromInt(int64(usage.PromptTokens))
		cached := decimal.NewFromInt(int64(usage.PromptTokensDetails.CachedTokens))
		cacheCreated := decimal.NewFromInt(int64(usage.PromptTokensDetails.GetCacheCreationTokens()))
		cacheCreated5m := decimal.NewFromInt(int64(usage.ClaudeCacheCreation5mTokens))
		cacheCreated1h := decimal.NewFromInt(int64(usage.ClaudeCacheCreation1hTokens))
		image := decimal.NewFromInt(int64(usage.PromptTokensDetails.ImageTokens))
		hasPositiveCacheCreationRate := snapshot.CacheCreationRatio > 0 || snapshot.CacheCreation5mRatio > 0 || snapshot.CacheCreation1hRatio > 0
		subtractedCacheCreated := cacheCreated
		if !hasPositiveCacheCreationRate {
			subtractedCacheCreated = decimal.Zero
		}
		base := prompt.Sub(cached).Sub(subtractedCacheCreated).Sub(image)
		if base.IsNegative() {
			return 0, errors.New("invalid online experience usage breakdown")
		}
		weightedPrompt := base.
			Add(cached.Mul(decimal.NewFromFloat(snapshot.CacheRatio))).
			Add(image.Mul(decimal.NewFromFloat(snapshot.ImageRatio)))
		if hasPositiveCacheCreationRate && (!cacheCreated.IsZero() || !cacheCreated5m.IsZero() || !cacheCreated1h.IsZero()) {
			remaining := cacheCreated.Sub(cacheCreated5m).Sub(cacheCreated1h)
			if remaining.IsNegative() {
				remaining = decimal.Zero
			}
			weightedPrompt = weightedPrompt.
				Add(remaining.Mul(decimal.NewFromFloat(snapshot.CacheCreationRatio))).
				Add(cacheCreated5m.Mul(decimal.NewFromFloat(snapshot.CacheCreation5mRatio))).
				Add(cacheCreated1h.Mul(decimal.NewFromFloat(snapshot.CacheCreation1hRatio)))
		}
		completion := decimal.NewFromInt(int64(usage.CompletionTokens)).Mul(decimal.NewFromFloat(snapshot.CompletionRatio))
		calculated = weightedPrompt.Add(completion).Mul(ratio).Mul(multiplier)
		if !ratio.IsZero() && calculated.LessThanOrEqual(decimal.Zero) {
			calculated = decimal.NewFromInt(1)
		}
	}
	quota := int64(common.QuotaFromDecimal(calculated))
	// PostTextConsumeQuota floors a non-zero ratio request to one after
	// rounding as well as before it.
	if !snapshot.UsePrice && snapshot.ModelRatio != 0 && snapshot.GroupRatio != 0 && quota == 0 {
		quota = 1
	}
	if quota < 0 {
		return 0, errors.New("invalid online experience actual quota")
	}
	return quota, nil
}

func normalizeOnlineExperienceImageUsage(usage dto.Usage) dto.Usage {
	// This is the exact post-adaptor fallback performed by ImageHelper.
	if usage.TotalTokens == 0 {
		usage.TotalTokens = 1
	}
	if usage.PromptTokens == 0 {
		usage.PromptTokens = 1
	}
	return usage
}

func decodeOnlineExperienceTaskPricingSnapshot(raw string) (OnlineExperienceTaskPricingSnapshot, error) {
	var snapshot OnlineExperienceTaskPricingSnapshot
	if strings.TrimSpace(raw) == "" {
		return snapshot, errors.New("online experience pricing snapshot is empty")
	}
	if err := common.UnmarshalJsonStr(raw, &snapshot); err != nil {
		return snapshot, errors.New("invalid online experience pricing snapshot")
	}
	return snapshot, nil
}

type OnlineExperienceTaskSubmitCommand struct {
	WalletMarket       string
	UserID             int
	IdempotencyKey     string
	Request            dto.OnlineExperienceTaskSubmitRequest
	IdempotencyRequest *dto.OnlineExperienceTaskSubmitRequest
	EstimatedQuota     int
	Pricing            OnlineExperienceTaskPricingSnapshot
}

type OnlineExperienceTaskSubmitResult struct {
	Task      *model.Task
	Operation *model.OnlineTaskOperation
	Artifact  *model.Artifact
	Ledger    *model.OnlineTaskBillingLedger
	Replayed  bool
}

type OnlineExperienceTaskSnapshot struct {
	Task      *model.Task
	Operation *model.OnlineTaskOperation
	Artifact  *model.Artifact
	Ledger    *model.OnlineTaskBillingLedger
}

type onlineExperienceFundingReservation struct {
	Source                      string
	ReservedQuota               int64
	WalletReserved              int64
	SubscriptionReserved        int64
	SubscriptionID              int
	SubscriptionRequestID       string
	SubscriptionPeriodEpoch     int64
	BillingReservationRequestID string
	BillingPreference           string
}

func normalizeOnlineExperienceTaskRequest(request dto.OnlineExperienceTaskSubmitRequest) (dto.OnlineExperienceTaskSubmitRequest, error) {
	normalized := request
	normalized.Operation = strings.ToLower(strings.TrimSpace(request.Operation))
	switch normalized.Operation {
	case constant.GptImageActionGenerate, constant.GptImageActionEdit,
		constant.TaskActionText2Video, constant.TaskActionImage2Video:
	default:
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("unsupported online image operation")
	}
	videoOperation := isOnlineExperienceVideoOperation(normalized.Operation)

	normalized.Model = strings.TrimSpace(request.Model)
	if normalized.Model == "" || containsControlCharacter(normalized.Model) {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("model is required")
	}
	if len(normalized.Model) > 191 {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("model is too long")
	}
	if strings.TrimSpace(request.Prompt) == "" {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("prompt is required")
	}
	if !utf8.ValidString(request.Prompt) || len(request.Prompt) > onlineExperiencePromptMaxBytes {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("prompt is too long")
	}
	// Prompt whitespace is intentional user content and must not be rewritten.
	normalized.Prompt = request.Prompt

	normalized.Group = normalizeOptionalOnlineTaskString(request.Group)
	normalized.Size = normalizeOptionalOnlineTaskString(request.Size)
	normalized.Quality = normalizeOptionalOnlineTaskString(request.Quality)
	normalized.ExpectedPriceVersion = normalizeOptionalOnlineTaskString(request.ExpectedPriceVersion)
	if request.ExpectedQuota != nil && *request.ExpectedQuota < 0 {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("expected_quota must be non-negative")
	}
	normalized.Background = normalizeOptionalOnlineTaskString(request.Background)
	normalized.OutputFormat = normalizeOptionalOnlineTaskString(request.OutputFormat)
	normalized.InputFidelity = normalizeOptionalOnlineTaskString(request.InputFidelity)
	normalized.SourceArtifactID = normalizeOptionalOnlineTaskString(request.SourceArtifactID)
	normalized.Resolution = normalizeOptionalOnlineTaskString(request.Resolution)
	normalized.Ratio = normalizeOptionalOnlineTaskString(request.Ratio)
	normalized.SessionID = normalizeOptionalOnlineTaskString(request.SessionID)
	normalized.MessageID = normalizeOptionalOnlineTaskString(request.MessageID)
	normalized.SourceArtifactIDs = normalizeOnlineExperienceSourceArtifactIDs(request.SourceArtifactIDs)
	if !videoOperation {
		canonicalizeOnlineExperienceImageSourceIDs(&normalized)
	}
	if request.Seconds != nil {
		value := *request.Seconds
		normalized.Seconds = &value
	}
	if request.InputSeconds != nil {
		value := *request.InputSeconds
		normalized.InputSeconds = &value
	}

	if normalized.Size != nil && strings.Contains(*normalized.Size, "×") {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("size must use x instead of the multiplication sign")
	}
	for name, value := range map[string]*string{
		"expected_price_version": normalized.ExpectedPriceVersion,
		"group":                  normalized.Group,
		"size":                   normalized.Size,
		"quality":                normalized.Quality,
		"background":             normalized.Background,
		"output_format":          normalized.OutputFormat,
		"input_fidelity":         normalized.InputFidelity,
		"source_artifact_id":     normalized.SourceArtifactID,
		"resolution":             normalized.Resolution,
		"ratio":                  normalized.Ratio,
		"session_id":             normalized.SessionID,
		"message_id":             normalized.MessageID,
	} {
		if value != nil && (len(*value) > 191 || containsControlCharacter(*value)) {
			return dto.OnlineExperienceTaskSubmitRequest{}, fmt.Errorf("%s is invalid", name)
		}
	}
	if len(normalized.SourceArtifactIDs) > 32 {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("source_artifact_ids is too long")
	}
	for _, extraID := range normalized.SourceArtifactIDs {
		if len(extraID) > 64 || containsControlCharacter(extraID) {
			return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("source_artifact_ids is invalid")
		}
	}
	if normalized.Group != nil && len(*normalized.Group) > 50 {
		return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("group is too long")
	}
	for name, value := range map[string]*string{
		"source_artifact_id": normalized.SourceArtifactID,
		"session_id":         normalized.SessionID,
		"message_id":         normalized.MessageID,
	} {
		if value != nil && len(*value) > 64 {
			return dto.OnlineExperienceTaskSubmitRequest{}, fmt.Errorf("%s is too long", name)
		}
	}

	if request.N == nil {
		if !videoOperation {
			value := uint(1)
			normalized.N = &value
		}
	} else {
		value := *request.N
		// The durable online-experience contract creates one fixed Artifact per
		// Task. Reject multi-image requests before reserving quota so an executor
		// can never silently discard extra provider outputs.
		if !videoOperation && value != 1 {
			return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("n must be 1 for online tasks")
		}
		normalized.N = &value
	}
	if request.Watermark != nil {
		value := *request.Watermark
		normalized.Watermark = &value
	}
	if request.OutputCompression != nil {
		value := *request.OutputCompression
		if value < 0 || value > 100 {
			return dto.OnlineExperienceTaskSubmitRequest{}, errors.New("output_compression must be between 0 and 100")
		}
		normalized.OutputCompression = &value
	}
	return normalized, nil
}

// NormalizeOnlineExperienceTaskRequest exposes the single typed
// normalization seam used by the authenticated controller before capability
// selection and again by the durable submitter before hashing.
func NormalizeOnlineExperienceTaskRequest(request dto.OnlineExperienceTaskSubmitRequest) (dto.OnlineExperienceTaskSubmitRequest, error) {
	return normalizeOnlineExperienceTaskRequest(request)
}

func normalizeOptionalOnlineTaskString(value *string) *string {
	if value == nil {
		return nil
	}
	normalized := strings.TrimSpace(*value)
	if normalized == "" {
		return nil
	}
	return &normalized
}

func containsControlCharacter(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func onlineExperienceTaskDigests(idempotencyKey string, request dto.OnlineExperienceTaskSubmitRequest) (string, string, []byte, error) {
	if err := validateOnlineExperienceIdempotencyKey(idempotencyKey); err != nil {
		return "", "", nil, err
	}

	payload, err := common.Marshal(request)
	if err != nil {
		return "", "", nil, err
	}
	keyDigest := sha256.Sum256([]byte(idempotencyKey))
	requestMAC := hmac.New(sha256.New, []byte(idempotencyKey))
	_, _ = requestMAC.Write(payload)
	return hex.EncodeToString(keyDigest[:]), hex.EncodeToString(requestMAC.Sum(nil)), payload, nil
}

func normalizeOnlineExperienceSourceArtifactIDs(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		id := strings.TrimSpace(value)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		normalized = append(normalized, id)
	}
	if len(normalized) == 0 {
		return nil
	}
	return normalized
}

func isOnlineExperienceVideoOperation(operation string) bool {
	switch strings.ToLower(strings.TrimSpace(operation)) {
	case constant.TaskActionText2Video, constant.TaskActionImage2Video:
		return true
	default:
		return false
	}
}

func IsOnlineExperienceVideoOperation(operation string) bool {
	return isOnlineExperienceVideoOperation(operation)
}

func IsOnlineExperienceImageOperation(operation string) bool {
	switch strings.ToLower(strings.TrimSpace(operation)) {
	case constant.GptImageActionGenerate, constant.GptImageActionEdit:
		return true
	default:
		return false
	}
}

func onlineExperienceImageDispatchOperations() []string {
	return []string{constant.GptImageActionGenerate, constant.GptImageActionEdit}
}

func validateOnlineExperienceIdempotencyKey(idempotencyKey string) error {
	if len(idempotencyKey) < onlineExperienceIdempotencyKeyMinBytes || len(idempotencyKey) > onlineExperienceIdempotencyKeyMaxBytes {
		return fmt.Errorf("%w: length", ErrOnlineExperienceInvalidIdempotency)
	}
	if strings.TrimSpace(idempotencyKey) != idempotencyKey {
		return fmt.Errorf("%w: surrounding whitespace", ErrOnlineExperienceInvalidIdempotency)
	}
	for _, b := range []byte(idempotencyKey) {
		if b < 0x20 || b > 0x7e {
			return fmt.Errorf("%w: non-printable character", ErrOnlineExperienceInvalidIdempotency)
		}
	}
	return nil
}

func ValidateOnlineExperienceIdempotencyKey(idempotencyKey string) error {
	return validateOnlineExperienceIdempotencyKey(idempotencyKey)
}

// SubmitOnlineExperienceTask atomically claims idempotency, reserves the
// authenticated user's funding source, and persists Task, placeholder
// Artifact, private payload, operation, and billing ledger before returning.
// It intentionally performs no upstream call and creates no API token state.
func SubmitOnlineExperienceTask(command OnlineExperienceTaskSubmitCommand) (*OnlineExperienceTaskSubmitResult, error) {
	if command.UserID <= 0 {
		return nil, errors.New("invalid online experience user")
	}
	normalized, err := normalizeOnlineExperienceTaskRequest(command.Request)
	if err != nil {
		return nil, err
	}
	if isOnlineExperienceVideoOperation(normalized.Operation) {
		return SubmitOnlineExperienceVideoTask(OnlineExperienceVideoSubmitCommand{
			UserID:             command.UserID,
			IdempotencyKey:     command.IdempotencyKey,
			Request:            command.Request,
			IdempotencyRequest: command.IdempotencyRequest,
		})
	}
	if command.WalletMarket == "" {
		command.WalletMarket = model.WalletMarketDomestic
	}
	if command.WalletMarket != model.WalletMarketDomestic && command.WalletMarket != model.WalletMarketGlobal {
		return nil, ErrOnlineExperienceCapabilityUnavailable
	}
	if normalized.Group == nil {
		return nil, ErrOnlineExperienceCapabilityUnavailable
	}
	if command.WalletMarket == model.WalletMarketGlobal && *normalized.Group != GlobalUserGroup {
		return nil, ErrOnlineExperienceCapabilityUnavailable
	}
	if command.EstimatedQuota < 0 {
		return nil, errors.New("estimated quota cannot be negative")
	}
	actualQuota, err := calculateOnlineExperienceImageActualQuota(command.Pricing, dto.Usage{})
	if err != nil {
		return nil, err
	}
	// Reserve at least the no-usage fallback charge. Usage-priced requests
	// retain their canonical precharge and settle actual usage after execution.
	if actualQuota > int64(command.EstimatedQuota) {
		command.EstimatedQuota = int(actualQuota)
	}
	hashRequest := normalized
	if command.IdempotencyRequest != nil {
		hashRequest, err = normalizeOnlineExperienceTaskRequest(*command.IdempotencyRequest)
		if err != nil {
			return nil, err
		}
	}
	keyHash, requestHash, _, err := onlineExperienceTaskDigests(command.IdempotencyKey, hashRequest)
	if err != nil {
		return nil, err
	}
	// Keep the caller's original digest stable across a default-policy change.
	// Freeze the effective quality only in the new task's provider payload;
	// existing task replays and recovery retain their saved parameters.
	quality := ""
	if normalized.Quality != nil {
		quality = *normalized.Quality
	}
	if resolved := dto.DefaultImageQuality(normalized.Model, quality); resolved != quality {
		normalized.Quality = common.GetPointer(resolved)
	}
	payload, err := common.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	if existing, err := replayOnlineExperienceImageTaskForMarket(command.UserID, keyHash, requestHash, command.WalletMarket); err == nil {
		existing.Replayed = true
		return existing, nil
	} else if !errors.Is(err, ErrOnlineExperienceTaskNotFound) {
		return nil, err
	}

	var result *OnlineExperienceTaskSubmitResult
	var walletChanged bool
	var transactionErr error
	for attempt := 0; attempt < 5; attempt++ {
		result = nil
		walletChanged = false
		transactionErr = withArtifactStorageMutation(func() error {
			return model.DB.Transaction(func(tx *gorm.DB) error {
				created, changed, err := createOnlineExperienceTaskTx(tx, command, normalized, keyHash, requestHash, payload)
				if err != nil {
					return err
				}
				result = created
				walletChanged = changed
				return nil
			})
		})
		if transactionErr == nil {
			break
		}

		if existing, replayErr := replayOnlineExperienceImageTaskForMarket(command.UserID, keyHash, requestHash, command.WalletMarket); replayErr == nil {
			existing.Replayed = true
			return existing, nil
		} else if !errors.Is(replayErr, ErrOnlineExperienceTaskNotFound) {
			return nil, replayErr
		}
		if !isRetryableOnlineExperienceTaskTransactionError(transactionErr) || attempt == 4 {
			return nil, transactionErr
		}
		time.Sleep(time.Duration(attempt+1) * 10 * time.Millisecond)
	}
	if result == nil {
		return nil, transactionErr
	}
	if walletChanged {
		if err := model.InvalidateUserCache(command.UserID); err != nil {
			common.SysLog(fmt.Sprintf("online task wallet cache invalidation failed userId=%d task_id=%s", command.UserID, result.Task.TaskID))
		}
	}
	return result, nil
}

// ReplayOnlineExperienceTask resolves an already committed idempotent submit
// before mutable capability, source-artifact, or pricing validation is rerun.
// It never creates lifecycle rows or changes funding.
func ReplayOnlineExperienceTask(userID int, idempotencyKey string, request dto.OnlineExperienceTaskSubmitRequest) (*OnlineExperienceTaskSubmitResult, error) {
	if userID <= 0 {
		return nil, errors.New("invalid online experience user")
	}
	normalized, err := normalizeOnlineExperienceTaskRequest(request)
	if err != nil {
		return nil, err
	}
	keyHash, requestHash, _, err := onlineExperienceTaskDigests(idempotencyKey, normalized)
	if err != nil {
		return nil, err
	}
	result, err := replayOnlineExperienceTask(userID, keyHash, requestHash)
	if err != nil {
		return nil, err
	}
	result.Replayed = true
	return result, nil
}

func createOnlineExperienceTaskTx(
	tx *gorm.DB,
	command OnlineExperienceTaskSubmitCommand,
	request dto.OnlineExperienceTaskSubmitRequest,
	keyHash string,
	requestHash string,
	payload []byte,
) (*OnlineExperienceTaskSubmitResult, bool, error) {
	if tx == nil {
		return nil, false, errors.New("online task transaction is nil")
	}
	var existing model.OnlineTaskOperation
	query := tx.Where("user_id = ? AND idempotency_key_hash = ?", command.UserID, keyHash).Limit(1).Find(&existing)
	if query.Error != nil {
		return nil, false, query.Error
	}
	if query.RowsAffected > 0 {
		if existing.RequestHash != requestHash {
			return nil, false, ErrOnlineExperienceIdempotencyConflict
		}
		return nil, false, fmt.Errorf("%w: replay outside transaction", ErrOnlineExperienceTaskNotFound)
	}

	now := common.GetTimestamp()
	taskID := model.GenerateTaskID()
	artifactID := model.GenerateArtifactID()
	operation := &model.OnlineTaskOperation{
		UserId:             command.UserID,
		TaskID:             taskID,
		ArtifactPublicID:   artifactID,
		IdempotencyKeyHash: keyHash,
		RequestHash:        requestHash,
		Operation:          request.Operation,
		Model:              request.Model,
		RoutingGroup:       optionalOnlineTaskStringValue(request.Group),
		DispatchPhase:      model.OnlineTaskDispatchPhaseReady,
		AvailableAt:        now,
		MaxClaims:          3,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	// Claim idempotency before any financial mutation. PostgreSQL unique
	// violations abort the transaction; the caller re-queries after rollback.
	if err := tx.Create(operation).Error; err != nil {
		return nil, false, err
	}

	var user model.User
	if err := tx.Select("id", "quota", "setting").Where("id = ?", command.UserID).First(&user).Error; err != nil {
		return nil, false, err
	}
	reservation, err := reserveOnlineExperienceTaskFundingTx(tx, &user, taskID, request.Model, command.EstimatedQuota, command.Pricing.FreeModel, command.WalletMarket)
	if err != nil {
		return nil, false, err
	}

	task := &model.Task{
		CreatedAt:  now,
		UpdatedAt:  now,
		TaskID:     taskID,
		Platform:   constant.TaskPlatformOnlineImage,
		UserId:     command.UserID,
		Group:      operation.RoutingGroup,
		ChannelId:  0,
		Quota:      int(reservation.ReservedQuota),
		Action:     request.Operation,
		Status:     model.TaskStatusQueued,
		SubmitTime: now,
		Progress:   "0%",
		Properties: model.Properties{
			OriginModelName: request.Model,
		},
		PrivateData: model.TaskPrivateData{
			WalletMarket:            command.WalletMarket,
			BillingSource:           reservation.Source,
			SubscriptionId:          reservation.SubscriptionID,
			SubscriptionPreConsumed: reservation.SubscriptionReserved,
			WalletPreConsumed:       reservation.WalletReserved,
			TokenId:                 0,
			BillingContext: &model.TaskBillingContext{
				ModelPrice:      command.Pricing.ModelPrice,
				GroupRatio:      command.Pricing.GroupRatio,
				ModelRatio:      command.Pricing.ModelRatio,
				OtherRatios:     command.Pricing.OtherRatios,
				OriginModelName: request.Model,
				PerCallBilling:  command.Pricing.UsePrice,
				PreConsumed:     reservation.ReservedQuota > 0,
			},
		},
	}
	if err := tx.Create(task).Error; err != nil {
		return nil, false, err
	}

	artifactStorageKey, err := onlineExperienceImageStorageKey(command.UserID, artifactID)
	if err != nil {
		return nil, false, err
	}
	artifact := &model.Artifact{
		PublicID:        artifactID,
		UserId:          command.UserID,
		SessionPublicID: optionalOnlineTaskStringValue(request.SessionID),
		MessagePublicID: optionalOnlineTaskStringValue(request.MessageID),
		TaskID:          taskID,
		ParentPublicID:  optionalOnlineTaskStringValue(request.SourceArtifactID),
		Type:            model.ArtifactTypeImage,
		MimeType:        "image/png",
		Filename:        artifactID + ".png",
		// Persist the deterministic object intent before 202. If a process dies
		// after Put but before terminal CAS, recovery can locate and delete the
		// orphan without ObjectStore.List support.
		StorageKey: artifactStorageKey,
		Status:     model.ArtifactStatusUploading,
	}
	reservedBytes, err := ReserveGeneratedArtifactBytes(tx, command.UserID, GeneratedArtifactReservationBytes(model.ArtifactTypeImage))
	if err != nil {
		return nil, false, err
	}
	artifact.SizeBytes = reservedBytes
	if _, err := model.CreateArtifactWithDB(tx, artifact); err != nil {
		return nil, false, err
	}

	privatePayload := &model.OnlineTaskPayload{
		TaskID:                 taskID,
		UserId:                 command.UserID,
		SourceArtifactPublicID: optionalOnlineTaskStringValue(request.SourceArtifactID),
		SchemaVersion:          1,
		PayloadJSON:            string(payload),
		CreatedAt:              now,
		UpdatedAt:              now,
	}
	// GORM's error/slow-query logger interpolates SQL parameters. The private
	// payload is the only durable prompt surface, so this one statement must
	// use a silent child session while still returning the database error to the
	// outer transaction.
	privatePayloadDB := tx.Session(&gorm.Session{Logger: tx.Logger.LogMode(gormlogger.Silent)})
	if err := privatePayloadDB.Create(privatePayload).Error; err != nil {
		return nil, false, err
	}

	pricingSnapshot, err := common.Marshal(command.Pricing)
	if err != nil {
		return nil, false, err
	}
	ledger := &model.OnlineTaskBillingLedger{
		TaskID:                      taskID,
		UserId:                      command.UserID,
		State:                       model.OnlineTaskBillingStateReserved,
		FundingSource:               reservation.Source,
		BillingPreference:           reservation.BillingPreference,
		EstimatedQuota:              int64(command.EstimatedQuota),
		ReservedQuota:               reservation.ReservedQuota,
		WalletReserved:              reservation.WalletReserved,
		SubscriptionReserved:        reservation.SubscriptionReserved,
		SubscriptionId:              reservation.SubscriptionID,
		SubscriptionRequestId:       reservation.SubscriptionRequestID,
		BillingReservationRequestId: reservation.BillingReservationRequestID,
		SubscriptionPeriodEpoch:     reservation.SubscriptionPeriodEpoch,
		PricingSnapshotJSON:         string(pricingSnapshot),
		CreatedAt:                   now,
		UpdatedAt:                   now,
	}
	if err := tx.Create(ledger).Error; err != nil {
		return nil, false, err
	}

	return &OnlineExperienceTaskSubmitResult{
		Task:      task,
		Operation: operation,
		Artifact:  artifact,
		Ledger:    ledger,
	}, reservation.WalletReserved > 0, nil
}

func reserveOnlineExperienceTaskFundingTx(
	tx *gorm.DB,
	user *model.User,
	taskID string,
	modelName string,
	estimatedQuota int,
	freeModel bool,
	walletMarket string,
) (onlineExperienceFundingReservation, error) {
	if tx == nil || user == nil {
		return onlineExperienceFundingReservation{}, errors.New("invalid online task funding transaction")
	}
	preference := common.NormalizeBillingPreference(user.GetSetting().BillingPreference)
	reservation := onlineExperienceFundingReservation{BillingPreference: preference}
	if freeModel {
		reservation.Source = model.OnlineTaskFundingSourceFree
		return reservation, nil
	}
	// Match NewBillingSession: global requests use only the independent wallet,
	// regardless of domestic debt, membership preference or pooled grants.
	if walletMarket == model.WalletMarketGlobal {
		wallet, err := model.GetUserWalletForMarketWithDB(tx, user.Id, walletMarket)
		if err != nil {
			return onlineExperienceFundingReservation{}, err
		}
		if wallet.Quota <= 0 || wallet.Quota-estimatedQuota < 0 {
			return onlineExperienceFundingReservation{}, model.ErrInsufficientWalletQuota
		}
		if err := model.DecreaseUserQuotaStrictForMarketWithDB(tx, user.Id, walletMarket, estimatedQuota); err != nil {
			return onlineExperienceFundingReservation{}, err
		}
		return onlineExperienceFundingReservation{Source: model.OnlineTaskFundingSourceWallet, ReservedQuota: int64(estimatedQuota), WalletReserved: int64(estimatedQuota), BillingPreference: preference}, nil
	}
	// Paid online tasks follow the same account gate as Relay billing: an
	// active membership must not bypass a negative wallet balance. A zero
	// balance means the debt is cleared and membership can be used again.
	// Free models remain available because they do not consume either bucket.
	var accountWallet struct {
		Quota int
	}
	if err := tx.Model(&model.User{}).Select("quota").Where("id = ?", user.Id).Take(&accountWallet).Error; err != nil {
		return onlineExperienceFundingReservation{}, err
	}
	if accountWallet.Quota < 0 {
		return onlineExperienceFundingReservation{}, model.ErrInsufficientWalletQuota
	}
	// Preserve the legacy zero-estimate preference semantics. In particular,
	// wallet_only/wallet_first must not begin charging one unit merely because
	// the durable pool is enabled. Positive reservations use the new ledger;
	// zero estimates continue through the established per-preference path.
	if operation_setting.IsSubscriptionPoolEnabledForUser(user.Id) && estimatedQuota > 0 {
		amount := int64(estimatedQuota)
		pooled, err := model.ReserveBillingReservationWithDB(tx, model.BillingReservationRequest{
			RequestId:    taskID,
			UserId:       user.Id,
			ModelName:    modelName,
			Preference:   preference,
			ConsumeOrder: common.NormalizeSubscriptionConsumeOrder(user.GetSetting().SubscriptionConsumeOrder),
			Amount:       amount,
		})
		if err != nil {
			return onlineExperienceFundingReservation{}, err
		}
		reservation := onlineExperienceFundingReservation{
			Source:                      pooled.FundingSource,
			ReservedQuota:               pooled.ReservedAmount,
			WalletReserved:              pooled.WalletReserved,
			SubscriptionReserved:        pooled.SubscriptionReserved,
			BillingReservationRequestID: pooled.RequestId,
			BillingPreference:           preference,
		}
		if len(pooled.Allocations) == 1 {
			reservation.SubscriptionID = pooled.Allocations[0].SubscriptionId
			reservation.SubscriptionPeriodEpoch = pooled.Allocations[0].PeriodEpoch
		}
		return reservation, nil
	}

	tryWallet := func() (onlineExperienceFundingReservation, error) {
		var wallet struct {
			Quota int
		}
		if err := tx.Model(&model.User{}).Select("quota").Where("id = ?", user.Id).Take(&wallet).Error; err != nil {
			return onlineExperienceFundingReservation{}, err
		}
		if wallet.Quota <= 0 || wallet.Quota-estimatedQuota < 0 {
			return onlineExperienceFundingReservation{}, model.ErrInsufficientWalletQuota
		}
		if err := model.DecreaseUserQuotaStrictWithDB(tx, user.Id, estimatedQuota); err != nil {
			return onlineExperienceFundingReservation{}, err
		}
		return onlineExperienceFundingReservation{
			Source:            model.OnlineTaskFundingSourceWallet,
			ReservedQuota:     int64(estimatedQuota),
			WalletReserved:    int64(estimatedQuota),
			BillingPreference: preference,
		}, nil
	}
	trySubscription := func() (onlineExperienceFundingReservation, error) {
		amount := int64(estimatedQuota)
		if amount <= 0 {
			amount = 1
		}
		requestID := taskID
		var result *model.SubscriptionPreConsumeResult
		err := tx.Transaction(func(subscriptionTx *gorm.DB) error {
			var reserveErr error
			result, reserveErr = model.PreConsumeUserSubscriptionWithDB(
				subscriptionTx,
				requestID,
				user.Id,
				modelName,
				0,
				amount,
				common.NormalizeSubscriptionConsumeOrder(user.GetSetting().SubscriptionConsumeOrder),
			)
			return reserveErr
		})
		if err != nil {
			return onlineExperienceFundingReservation{}, err
		}
		return onlineExperienceFundingReservation{
			Source:                  model.OnlineTaskFundingSourceSubscription,
			ReservedQuota:           result.PreConsumed,
			SubscriptionReserved:    result.PreConsumed,
			SubscriptionID:          result.UserSubscriptionId,
			SubscriptionRequestID:   requestID,
			SubscriptionPeriodEpoch: result.PeriodEpoch,
			BillingPreference:       preference,
		}, nil
	}
	isFundingUnavailable := func(err error) bool {
		return errors.Is(err, model.ErrInsufficientWalletQuota) ||
			errors.Is(err, model.ErrNoActiveSubscription) ||
			errors.Is(err, model.ErrSubscriptionQuotaInsufficient)
	}

	switch preference {
	case "wallet_only":
		return tryWallet()
	case "subscription_only":
		return trySubscription()
	case "wallet_first":
		reservation, err := tryWallet()
		if err == nil || !errors.Is(err, model.ErrInsufficientWalletQuota) {
			return reservation, err
		}
		return trySubscription()
	default: // subscription_first
		reservation, err := trySubscription()
		if err == nil || !isFundingUnavailable(err) {
			return reservation, err
		}
		return tryWallet()
	}
}

func replayOnlineExperienceTask(userID int, keyHash string, requestHash string) (*OnlineExperienceTaskSubmitResult, error) {
	var operation model.OnlineTaskOperation
	query := model.DB.Where("user_id = ? AND idempotency_key_hash = ?", userID, keyHash).Limit(1).Find(&operation)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected == 0 {
		return nil, ErrOnlineExperienceTaskNotFound
	}
	if operation.RequestHash != requestHash {
		return nil, ErrOnlineExperienceIdempotencyConflict
	}
	snapshot, err := GetOnlineExperienceTaskSnapshot(userID, operation.TaskID)
	if err != nil {
		return nil, err
	}
	return &OnlineExperienceTaskSubmitResult{
		Task:      snapshot.Task,
		Operation: snapshot.Operation,
		Artifact:  snapshot.Artifact,
		Ledger:    snapshot.Ledger,
	}, nil
}

// GetOnlineExperienceTaskSnapshot is a pure database read. It never touches
// object storage, creates an Artifact, changes task state, or settles/refunds
// quota.
func GetOnlineExperienceTaskSnapshot(userID int, taskID string) (*OnlineExperienceTaskSnapshot, error) {
	var operation model.OnlineTaskOperation
	query := model.DB.Where("user_id = ? AND task_id = ?", userID, strings.TrimSpace(taskID)).Limit(1).Find(&operation)
	if query.Error != nil {
		return nil, query.Error
	}
	if query.RowsAffected == 0 {
		return nil, ErrOnlineExperienceTaskNotFound
	}
	var task model.Task
	if err := model.DB.Where("user_id = ? AND task_id = ?", userID, operation.TaskID).First(&task).Error; err != nil {
		return nil, err
	}
	var artifact model.Artifact
	if err := model.DB.Where("user_id = ? AND public_id = ? AND task_id = ?", userID, operation.ArtifactPublicID, operation.TaskID).First(&artifact).Error; err != nil {
		return nil, err
	}
	var ledger model.OnlineTaskBillingLedger
	if err := model.DB.Where("user_id = ? AND task_id = ?", userID, operation.TaskID).First(&ledger).Error; err != nil {
		return nil, err
	}
	return &OnlineExperienceTaskSnapshot{
		Task:      &task,
		Operation: &operation,
		Artifact:  &artifact,
		Ledger:    &ledger,
	}, nil
}

func isRetryableOnlineExperienceTaskTransactionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return true
	}
	var postgresError *pgconn.PgError
	if errors.As(err, &postgresError) {
		switch postgresError.Code {
		case "40001", // serialization_failure
			"40P01", // deadlock_detected
			"23505": // unique_violation: another submit may have won idempotency
			return true
		}
	}
	var mysqlError *mysqldriver.MySQLError
	if errors.As(err, &mysqlError) {
		switch mysqlError.Number {
		case 1205, // lock wait timeout
			1213, // deadlock
			1062: // duplicate entry: another submit may have won idempotency
			return true
		}
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "database is locked") ||
		strings.Contains(message, "database table is locked") ||
		strings.Contains(message, "deadlock") ||
		strings.Contains(message, "serialization failure") ||
		strings.Contains(message, "unique") ||
		strings.Contains(message, "duplicate")
}

func optionalOnlineTaskStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// Empty market on already-persisted tasks means domestic. Routing group never
// changes wallet ownership; reusing an idempotency key on another site conflicts.
func OnlineExperienceImageTaskMarketMatches(task *model.Task, walletMarket string) bool {
	if task == nil {
		return false
	}
	stored := task.PrivateData.WalletMarket
	if stored == "" {
		stored = model.WalletMarketDomestic
	}
	if walletMarket == "" {
		walletMarket = model.WalletMarketDomestic
	}
	return stored == walletMarket
}

func replayOnlineExperienceImageTaskForMarket(userID int, keyHash, requestHash, walletMarket string) (*OnlineExperienceTaskSubmitResult, error) {
	result, err := replayOnlineExperienceTask(userID, keyHash, requestHash)
	if err != nil {
		return nil, err
	}
	if !OnlineExperienceImageTaskMarketMatches(result.Task, walletMarket) {
		return nil, ErrOnlineExperienceIdempotencyConflict
	}
	return result, nil
}
