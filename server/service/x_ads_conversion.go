package service

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/bytedance/gopkg/util/gopool"
)

const (
	xAdsRegistrationEndpoint = "https://ads-api.x.com/12/measurement/conversions/rd7vb"
	xAdsRegistrationEventID  = "tw-rd7vb-rk843"
	xAdsConversionTimeout    = 5 * time.Second
)

var xAdsClickIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)

func xAdsConversionHTTPClient() *http.Client {
	base := common.OverseasControlHTTPClient(xAdsConversionTimeout)
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &client
}

type xAdsClickIdentifier struct {
	ClickID string `json:"twclid"`
}

type xAdsConversion struct {
	EventID     string                `json:"event_id"`
	Time        string                `json:"conversion_time"`
	Identifiers []xAdsClickIdentifier `json:"identifiers"`
}

// RecordXAdsRegistration sends a conversion only for a confirmed new account
// associated with an X ad click. Delivery is independent of the signup response.
func RecordXAdsRegistration(request *http.Request) {
	token := strings.TrimSpace(os.Getenv("X_PIXEL_TOKEN"))
	if token == "" {
		return
	}
	clickID := xAdsRegistrationClickID(request)
	if clickID == "" {
		return
	}
	client := xAdsConversionHTTPClient()
	registeredAt := time.Now()
	gopool.Go(func() {
		if err := sendXAdsRegistration(client, token, clickID, registeredAt); err != nil {
			common.SysError("X Ads signup conversion failed: " + err.Error())
			return
		}
		common.SysLog("X Ads signup conversion accepted (HTTP 200)")
	})
}

func xAdsRegistrationClickID(request *http.Request) string {
	if request == nil {
		return ""
	}
	switch canonicalHost(request.Host) {
	case "beeftv.app", "beeftv.cn":
	default:
		return ""
	}
	// The Pixel (on beeftv.app) or the .cn landing redirect writes URL-encoded
	// JSON to this first-party cookie.
	cookie, err := request.Cookie("_twclid")
	if err != nil || len(cookie.Value) > 4096 {
		return ""
	}
	decoded, err := url.PathUnescape(cookie.Value)
	if err != nil {
		return ""
	}
	var identifier xAdsClickIdentifier
	if common.Unmarshal([]byte(decoded), &identifier) != nil || !xAdsClickIDPattern.MatchString(identifier.ClickID) {
		return ""
	}
	return identifier.ClickID
}

func sendXAdsRegistration(client *http.Client, token, clickID string, at time.Time) error {
	body, err := common.Marshal(struct {
		Conversions []xAdsConversion `json:"conversions"`
	}{Conversions: []xAdsConversion{{
		EventID:     xAdsRegistrationEventID,
		Time:        at.UTC().Format("2006-01-02T15:04:05.000Z"),
		Identifiers: []xAdsClickIdentifier{{ClickID: clickID}},
	}}})
	if err != nil {
		return err
	}
	req, err := http.NewRequest(http.MethodPost, xAdsRegistrationEndpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Pixel-Token", token)
	response, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		_ = response.Body.Close()
	}()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return nil
}
