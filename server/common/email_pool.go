package common

import (
	"fmt"
	"net/mail"
	"sort"
	"strings"
	"sync"
	"time"
)

const smtpSenderFailureCooldown = 10 * time.Minute

type SMTPSenderConfig struct {
	Name           string `json:"name,omitempty"`
	Server         string `json:"server,omitempty"`
	Port           int    `json:"port,omitempty"`
	Account        string `json:"account"`
	From           string `json:"from,omitempty"`
	Token          string `json:"token"`
	SSLEnabled     *bool  `json:"ssl_enabled,omitempty"`
	ForceAuthLogin *bool  `json:"force_auth_login,omitempty"`
	DailyLimit     int    `json:"daily_limit,omitempty"`
	Disabled       bool   `json:"disabled,omitempty"`
}

type smtpSenderRuntimeStat struct {
	Day           string
	UsedToday     int
	FailureCount  int
	CooldownUntil time.Time
}

type smtpSenderReservation struct {
	Key    string
	Config SMTPSenderConfig
}

var (
	smtpSenderStatsMu sync.Mutex
	smtpSenderStats   = map[string]*smtpSenderRuntimeStat{}
)

func ValidateSMTPAccountPoolJSON(value string) error {
	_, err := normalizeSMTPAccountPool(value)
	return err
}

func ValidateBeefTVSMTPAccountPoolJSON(value string) error {
	_, err := normalizeBeefTVSMTPAccountPool(value)
	return err
}

func normalizeBeefTVSMTPAccountPool(value string) ([]SMTPSenderConfig, error) {
	senders, err := normalizeSMTPAccountPool(value)
	if err != nil {
		return nil, err
	}
	active := 0
	for _, sender := range senders {
		if sender.Disabled {
			continue
		}
		address, err := mail.ParseAddress(sender.From)
		if err != nil || address.Address != sender.From || !strings.HasSuffix(strings.ToLower(address.Address), "@beeftv.app") {
			return nil, fmt.Errorf("BeefTV 发件地址必须使用 beeftv.app 域名")
		}
		active++
	}
	if strings.TrimSpace(value) != "" && active == 0 {
		return nil, fmt.Errorf("BeefTV 发件邮箱池至少需要一个可用账户")
	}
	return senders, nil
}

func normalizeSMTPAccountPool(value string) ([]SMTPSenderConfig, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	var senders []SMTPSenderConfig
	if err := UnmarshalJsonStr(value, &senders); err != nil {
		return nil, fmt.Errorf("SMTP 发件邮箱池 JSON 解析失败: %v", err)
	}
	seen := make(map[string]bool, len(senders))
	for i := range senders {
		sender := &senders[i]
		sender.Name = strings.TrimSpace(sender.Name)
		sender.Server = strings.TrimSpace(sender.Server)
		if sender.Server == "" {
			sender.Server = strings.TrimSpace(SMTPServer)
		}
		sender.Account = strings.TrimSpace(sender.Account)
		sender.From = strings.TrimSpace(sender.From)
		if sender.From == "" {
			sender.From = sender.Account
		}
		sender.Token = strings.TrimSpace(sender.Token)
		if sender.Port == 0 {
			sender.Port = SMTPPort
		}
		if sender.Disabled {
			continue
		}
		if sender.Server == "" {
			return nil, fmt.Errorf("SMTP 发件邮箱池第 %d 项缺少 server", i+1)
		}
		if sender.Port <= 0 || sender.Port > 65535 {
			return nil, fmt.Errorf("SMTP 发件邮箱池第 %d 项 port 无效", i+1)
		}
		if sender.Account == "" {
			return nil, fmt.Errorf("SMTP 发件邮箱池第 %d 项缺少 account", i+1)
		}
		if sender.Token == "" {
			return nil, fmt.Errorf("SMTP 发件邮箱池第 %d 项缺少 token", i+1)
		}
		if sender.DailyLimit < 0 {
			return nil, fmt.Errorf("SMTP 发件邮箱池第 %d 项 daily_limit 不能小于 0", i+1)
		}
		key := smtpSenderKey(*sender)
		if seen[key] {
			return nil, fmt.Errorf("SMTP 发件邮箱池第 %d 项重复: %s", i+1, MaskEmail(sender.From))
		}
		seen[key] = true
	}
	return senders, nil
}

func smtpSenderKey(sender SMTPSenderConfig) string {
	return strings.ToLower(strings.Join([]string{
		strings.TrimSpace(sender.Server),
		strings.TrimSpace(sender.Account),
		strings.TrimSpace(sender.From),
	}, "|"))
}

func smtpSenderBool(value *bool, fallback bool) bool {
	if value == nil {
		return fallback
	}
	return *value
}

func smtpSenderSSLEnabled(sender SMTPSenderConfig) bool {
	return smtpSenderBool(sender.SSLEnabled, SMTPSSLEnabled)
}

func smtpSenderForceAuthLogin(sender SMTPSenderConfig) bool {
	return smtpSenderBool(sender.ForceAuthLogin, SMTPForceAuthLogin)
}

func reserveSMTPSender(excluded map[string]bool) (*smtpSenderReservation, error) {
	senders, err := normalizeSMTPAccountPool(SMTPAccountPool)
	if err != nil {
		return nil, err
	}
	return reserveSMTPSenderFrom(senders, excluded)
}

func reserveSMTPSenderFrom(senders []SMTPSenderConfig, excluded map[string]bool) (*smtpSenderReservation, error) {
	if len(senders) == 0 {
		return nil, nil
	}

	now := time.Now()
	today := now.Format("2006-01-02")
	type candidate struct {
		key    string
		sender SMTPSenderConfig
		used   int
	}
	candidates := make([]candidate, 0, len(senders))

	smtpSenderStatsMu.Lock()
	defer smtpSenderStatsMu.Unlock()

	for _, sender := range senders {
		if sender.Disabled {
			continue
		}
		key := smtpSenderKey(sender)
		if excluded[key] {
			continue
		}
		stat := smtpSenderStats[key]
		if stat == nil {
			stat = &smtpSenderRuntimeStat{Day: today}
			smtpSenderStats[key] = stat
		}
		if stat.Day != today {
			stat.Day = today
			stat.UsedToday = 0
			stat.FailureCount = 0
			stat.CooldownUntil = time.Time{}
		}
		if stat.CooldownUntil.After(now) {
			continue
		}
		if sender.DailyLimit > 0 && stat.UsedToday >= sender.DailyLimit {
			continue
		}
		candidates = append(candidates, candidate{
			key:    key,
			sender: sender,
			used:   stat.UsedToday,
		})
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("SMTP 发件邮箱池暂无可用发件邮箱，可能已达每日上限或处于失败冷却")
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].used != candidates[j].used {
			return candidates[i].used < candidates[j].used
		}
		return candidates[i].key < candidates[j].key
	})
	chosen := candidates[0]
	smtpSenderStats[chosen.key].UsedToday++
	return &smtpSenderReservation{Key: chosen.key, Config: chosen.sender}, nil
}

func finishSMTPSenderReservation(reservation *smtpSenderReservation, sendErr error) {
	if reservation == nil {
		return
	}
	smtpSenderStatsMu.Lock()
	defer smtpSenderStatsMu.Unlock()

	stat := smtpSenderStats[reservation.Key]
	if stat == nil {
		return
	}
	if sendErr == nil {
		stat.FailureCount = 0
		stat.CooldownUntil = time.Time{}
		return
	}
	stat.FailureCount++
	stat.CooldownUntil = time.Now().Add(smtpSenderFailureCooldown)
}
