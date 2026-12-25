package common

import (
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shopspring/decimal"
)

const (
	DefaultBizCreditsPerCNY    = 100
	BizExpiringSoonWindowSec   = int64(3 * 24 * 3600)
	BizPartnerTicketMaxSkewSec = int64(60)
	BizEditionName             = "biz"
	BizBillingUnitCredits      = "credits"
	BizBillingUnitCNY          = "cny"
	BizExpiryPolicyNextMonth   = "next_month_end"
)

var (
	shanghaiLocOnce sync.Once
	shanghaiLoc     *time.Location
)

// IsBizEdition reports whether this server instance runs as the isolated
// BeefTV Enterprise / Partner Edition (e.g., biz.beeftv.cn).
func IsBizEdition() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_BIZ_EDITION")), "true")
}

// IsBizCreditsEnabled reports whether enterprise credit lots (with next-month-end
// expiration) are active for WalletMarketEnterprise on this instance.
// Derived solely from BEEFTV_BIZ_EDITION so C-end instances are never affected.
func IsBizCreditsEnabled() bool {
	return IsBizEdition()
}

// BizCreditsPerCNY returns the integer credits per 1 CNY (default 100).
func BizCreditsPerCNY() int {
	raw := strings.TrimSpace(os.Getenv("BEEFTV_BIZ_CREDITS_PER_CNY"))
	if raw == "" {
		return DefaultBizCreditsPerCNY
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return DefaultBizCreditsPerCNY
	}
	return n
}

// BizAllowCustomChannels reports whether connected clients may configure custom
// third-party BYOK channels. Disabled by default on Enterprise/Biz Edition.
func BizAllowCustomChannels() bool {
	if !IsBizEdition() {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BEEFTV_BIZ_ALLOW_CUSTOM_CHANNELS")), "true")
}

func shanghaiLocation() *time.Location {
	shanghaiLocOnce.Do(func() {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err == nil && loc != nil {
			shanghaiLoc = loc
			return
		}
		shanghaiLoc = time.FixedZone("CST", 8*3600)
	})
	return shanghaiLoc
}

// NextMonthEndShanghai returns the Unix timestamp for 23:59:59 Asia/Shanghai on
// the last calendar day of the month following `now` (31–60 days window).
func NextMonthEndShanghai(now time.Time) int64 {
	t := now.In(shanghaiLocation())
	// Day 0 of month+2 is always the exact last calendar day of month+1.
	end := time.Date(t.Year(), t.Month()+2, 0, 23, 59, 59, 0, t.Location())
	return end.Unix()
}

// QuotaToBizCredits converts internal quota units to integer credits (rounded
// half-up; for standard QuotaPerUnit=500000 and 100 credits/CNY, 1 credit = 5000 quota).
func QuotaToBizCredits(quota int64) int64 {
	if quota <= 0 || QuotaPerUnit <= 0 {
		return 0
	}
	return decimal.NewFromInt(quota).
		Mul(decimal.NewFromInt(int64(BizCreditsPerCNY()))).
		Div(decimal.NewFromFloat(QuotaPerUnit)).
		Round(0).
		IntPart()
}

// BizCreditsToQuota converts integer credits into internal quota units.
func BizCreditsToQuota(credits int64) int64 {
	if credits <= 0 || QuotaPerUnit <= 0 {
		return 0
	}
	return decimal.NewFromInt(credits).
		Mul(decimal.NewFromFloat(QuotaPerUnit)).
		Div(decimal.NewFromInt(int64(BizCreditsPerCNY()))).
		Round(0).
		IntPart()
}

// CNYDecimalToQuota converts a decimal CNY amount into internal quota units.
func CNYDecimalToQuota(amount decimal.Decimal) int64 {
	if !amount.IsPositive() || QuotaPerUnit <= 0 {
		return 0
	}
	return amount.Mul(decimal.NewFromFloat(QuotaPerUnit)).Round(0).IntPart()
}

// HasControlChars reports whether s contains ASCII control characters (including \r, \n, \x00, \x7f).
func HasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

// TruncateRunes truncates s to at most maxRunes Unicode runes without splitting UTF-8 sequences.
func TruncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
