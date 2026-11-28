package setting

import (
	"math"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/constant"
)

type GlobalAnywayConfiguration struct {
	Enabled              bool
	CardEnabled          bool
	FlexibleAmount       bool
	MerchantAPIKey       string
	ProductID            string
	PaymentLinkID        string
	PaymentLink          string
	CryptoEnabled        bool
	CryptoFlexibleAmount bool
	CryptoProvider       string
	CryptoPaymentLinkID  string
	CryptoPaymentLink    string
	CardPresets          []AnywayPaymentLinkConfiguration
	CryptoPresets        []AnywayPaymentLinkConfiguration
}

const (
	AnywayPaymentMethodCard   = constant.AnywayPaymentMethodCard
	AnywayPaymentMethodCrypto = constant.AnywayPaymentMethodCrypto
	AnywayMinCreditUSD        = 5
	AnywayMaxCreditUSD        = 10000
)

type AnywayPaymentLinkConfiguration struct {
	Method         string
	Enabled        bool
	FlexibleAmount bool
	Provider       string
	PaymentLinkID  string
	PaymentLink    string
	AmountUSD      float64
}

func (config GlobalAnywayConfiguration) PaymentLinkForMethod(method string) (AnywayPaymentLinkConfiguration, bool) {
	switch method {
	case "", AnywayPaymentMethodCard:
		cardEnabled := config.Enabled && config.CardEnabled
		return AnywayPaymentLinkConfiguration{
			Method: AnywayPaymentMethodCard, Enabled: cardEnabled, FlexibleAmount: config.FlexibleAmount,
			Provider: "STRIPE", PaymentLinkID: config.PaymentLinkID, PaymentLink: config.PaymentLink,
		}, cardEnabled
	case AnywayPaymentMethodCrypto:
		crypto := AnywayPaymentLinkConfiguration{
			Method: AnywayPaymentMethodCrypto, Enabled: config.Enabled && config.CryptoEnabled,
			FlexibleAmount: config.CryptoFlexibleAmount, Provider: config.CryptoProvider,
			PaymentLinkID: config.CryptoPaymentLinkID, PaymentLink: config.CryptoPaymentLink,
		}
		if !config.CryptoFlexibleAmount {
			crypto.AmountUSD = 10
		}
		return crypto, config.Enabled && config.CryptoEnabled
	default:
		return AnywayPaymentLinkConfiguration{}, false
	}
}

func (config GlobalAnywayConfiguration) PresetAmounts(method string) []int {
	presets := config.presetsFor(method)
	if len(presets) == 0 {
		return nil
	}
	amounts := make([]int, 0, len(presets))
	for _, preset := range presets {
		amount, ok := ExactPresetUSD(preset.AmountUSD)
		if !ok {
			continue
		}
		amounts = append(amounts, amount)
	}
	return amounts
}

func (config GlobalAnywayConfiguration) CheckoutLink(method string, amountUSD float64, hasAmount bool) (AnywayPaymentLinkConfiguration, bool) {
	base, ok := config.PaymentLinkForMethod(method)
	if !ok {
		return AnywayPaymentLinkConfiguration{}, false
	}
	if hasAmount {
		if preset, found := config.PresetLink(method, amountUSD); found {
			preset.Enabled = true
			return preset, true
		}
	}
	return base, true
}

func (config GlobalAnywayConfiguration) PresetLink(method string, amountUSD float64) (AnywayPaymentLinkConfiguration, bool) {
	amount, ok := ExactPresetUSD(amountUSD)
	if !ok {
		return AnywayPaymentLinkConfiguration{}, false
	}
	for _, preset := range config.presetsFor(method) {
		if ExactPresetUSDOrZero(preset.AmountUSD) != amount {
			continue
		}
		if strings.TrimSpace(preset.PaymentLinkID) == "" || strings.TrimSpace(preset.PaymentLink) == "" {
			continue
		}
		return preset, true
	}
	return AnywayPaymentLinkConfiguration{}, false
}

func (config GlobalAnywayConfiguration) presetsFor(method string) []AnywayPaymentLinkConfiguration {
	switch method {
	case "", AnywayPaymentMethodCard:
		return config.CardPresets
	case AnywayPaymentMethodCrypto:
		return config.CryptoPresets
	default:
		return nil
	}
}

func (config GlobalAnywayConfiguration) PaymentMethodForLinkID(paymentLinkID string) (string, bool) {
	// Enabled gates new checkout creation, not settlement. A hosted checkout
	// opened before the kill switch must still be able to credit its verified
	// order while the configured or catalogued link facts remain unchanged.
	paymentLinkID = strings.TrimSpace(paymentLinkID)
	if paymentLinkID == "" {
		return "", false
	}
	if paymentLinkID == config.PaymentLinkID {
		return AnywayPaymentMethodCard, true
	}
	if paymentLinkID == config.CryptoPaymentLinkID {
		return AnywayPaymentMethodCrypto, true
	}
	for _, preset := range config.CardPresets {
		if paymentLinkID == preset.PaymentLinkID {
			return AnywayPaymentMethodCard, true
		}
	}
	for _, preset := range config.CryptoPresets {
		if paymentLinkID == preset.PaymentLinkID {
			return AnywayPaymentMethodCrypto, true
		}
	}
	for _, legacy := range AnywayLegacySettlementLinks {
		if paymentLinkID == legacy.PaymentLinkID {
			return legacy.Method, true
		}
	}
	return "", false
}

func (config GlobalAnywayConfiguration) AcceptsSettlementProduct(productID string) bool {
	productID = strings.TrimSpace(productID)
	if productID == "" {
		return false
	}
	if productID == config.ProductID || productID == AnywayCatalogProductID {
		return true
	}
	for _, id := range AnywayLegacySettlementProductIDs {
		if productID == id {
			return true
		}
	}
	return false
}

func (config GlobalAnywayConfiguration) EnabledPaymentMethods() []string {
	if !config.Enabled {
		return nil
	}
	methods := []string{}
	if config.CardEnabled {
		methods = append(methods, AnywayPaymentMethodCard)
	}
	if config.CryptoEnabled && config.CryptoConfigurationComplete() {
		methods = append(methods, AnywayPaymentMethodCrypto)
	}
	if len(methods) == 0 {
		return nil
	}
	return methods
}

func (config GlobalAnywayConfiguration) CryptoConfigurationComplete() bool {
	return strings.TrimSpace(config.CryptoProvider) != "" &&
		strings.TrimSpace(config.CryptoPaymentLinkID) != "" &&
		strings.TrimSpace(config.CryptoPaymentLink) != ""
}

func ExactPresetUSD(amount float64) (int, bool) {
	for _, preset := range AnywayPresetAmountsUSD {
		if math.Abs(amount-float64(preset)) < 0.001 {
			return preset, true
		}
	}
	return 0, false
}

func ExactPresetUSDOrZero(amount float64) int {
	amountUSD, ok := ExactPresetUSD(amount)
	if !ok {
		return 0
	}
	return amountUSD
}

func anywayFixedLink(method, provider string, amountUSD int, linkID string) AnywayPaymentLinkConfiguration {
	return AnywayPaymentLinkConfiguration{
		Method: method, Provider: provider, AmountUSD: float64(amountUSD),
		PaymentLinkID: linkID, PaymentLink: "https://app.anyway.sh/pay/" + linkID,
	}
}

func defaultAnywayCardPresets() []AnywayPaymentLinkConfiguration {
	return []AnywayPaymentLinkConfiguration{
		anywayFixedLink(AnywayPaymentMethodCard, "STRIPE", 10, "PL26ULH28ACHBETA"),
		anywayFixedLink(AnywayPaymentMethodCard, "STRIPE", 20, "PL26XWW9USM1BH2C"),
		anywayFixedLink(AnywayPaymentMethodCard, "STRIPE", 50, "PL26WCEFG7CRNMVM"),
		anywayFixedLink(AnywayPaymentMethodCard, "STRIPE", 100, "PL2677NWMCR6B1Q3"),
	}
}

func defaultAnywayCryptoPresets() []AnywayPaymentLinkConfiguration {
	return []AnywayPaymentLinkConfiguration{
		anywayFixedLink(AnywayPaymentMethodCrypto, "CRYPTO", 10, "PL26HTSD7KBAZQ7Q"),
		anywayFixedLink(AnywayPaymentMethodCrypto, "CRYPTO", 20, "PL2638K0MDCGXRBY"),
		anywayFixedLink(AnywayPaymentMethodCrypto, "CRYPTO", 50, "PL26NAPJYG73QGLN"),
		anywayFixedLink(AnywayPaymentMethodCrypto, "CRYPTO", 100, "PL26V4YV8MMHV2T9"),
	}
}

// Anyway is the global-site commerce provider. Secrets remain disabled and
// empty by default; public product/link identifiers are safe deployment facts.
var GlobalAnywayEnabled = false

// Enterprise card sessions reuse the merchant account, not the global checkout links.
var EnterpriseAnywayEnabled atomic.Bool

// GlobalAnywayCardEnabled pauses new card checkouts without touching the
// stored card link facts; settlement of already-opened checkouts continues.
var GlobalAnywayCardEnabled = true
var GlobalAnywayFlexibleAmount = true
var GlobalAnywayMerchantAPIKey = ""                                                // #nosec G101 -- runtime secret is loaded from the Options database; the default is intentionally empty.
var GlobalAnywayCredit10ProductID = "PRD26OKVZEFSAQWVD"                            // #nosec G101 -- public Anyway product identifier, not a credential.
var GlobalAnywayCredit10PaymentLinkID = "PL26GP2RWSS641EZ"                         // #nosec G101 -- public Anyway payment-link identifier, not a credential.
var GlobalAnywayCredit10PaymentLink = "https://app.anyway.sh/pay/PL26GP2RWSS641EZ" // #nosec G101 -- public checkout URL, not a credential.
var GlobalAnywayCryptoEnabled = false
var GlobalAnywayCryptoFlexibleAmount = true
var GlobalAnywayCryptoProvider = "CRYPTO"
var GlobalAnywayCryptoPaymentLinkID = "PL260RU4EQIDO5BA"                         // #nosec G101 -- public Anyway payment-link identifier, not a credential.
var GlobalAnywayCryptoPaymentLink = "https://app.anyway.sh/pay/PL260RU4EQIDO5BA" // #nosec G101 -- public checkout URL, not a credential.

var AnywayPresetAmountsUSD = []int{10, 20, 50, 100}
var AnywayCreditPresetAmountsUSD = []int{5, 10, 20, 50, 100}
var AnywayCardPresetLinks = defaultAnywayCardPresets()
var AnywayCryptoPresetLinks = defaultAnywayCryptoPresets()

const AnywayCatalogProductID = "PRD26OKVZEFSAQWVD" // #nosec G101 -- public Anyway product identifier, not a credential.

// AnywayLegacySettlementProductIDs remain valid for orders opened against the
// previous credit product before this catalog rotation.
var AnywayLegacySettlementProductIDs = []string{"PRD26JA0M40RDGAJR"}

var AnywayLegacySettlementLinks = []AnywayPaymentLinkConfiguration{
	// Preserve pending checkouts from the previous custom links.
	{Method: AnywayPaymentMethodCard, PaymentLinkID: "PL260K5087POR78H"},
	{Method: AnywayPaymentMethodCrypto, PaymentLinkID: "PL26V1KD8253LH9K"},
	{Method: AnywayPaymentMethodCard, PaymentLinkID: "PL26A1B2BP1N5UNM"},
	{Method: AnywayPaymentMethodCard, PaymentLinkID: "PL26V0ZWNC3QHK5E"},
	{Method: AnywayPaymentMethodCrypto, PaymentLinkID: "PL26Y5J2O5BAZCXK"},
}

var globalAnywayConfigurationMu sync.RWMutex

func GetGlobalAnywayConfiguration() GlobalAnywayConfiguration {
	globalAnywayConfigurationMu.RLock()
	defer globalAnywayConfigurationMu.RUnlock()
	return GlobalAnywayConfiguration{
		Enabled:              GlobalAnywayEnabled,
		CardEnabled:          GlobalAnywayCardEnabled,
		FlexibleAmount:       GlobalAnywayFlexibleAmount,
		MerchantAPIKey:       GlobalAnywayMerchantAPIKey,
		ProductID:            GlobalAnywayCredit10ProductID,
		PaymentLinkID:        GlobalAnywayCredit10PaymentLinkID,
		PaymentLink:          GlobalAnywayCredit10PaymentLink,
		CryptoEnabled:        GlobalAnywayCryptoEnabled,
		CryptoFlexibleAmount: GlobalAnywayCryptoFlexibleAmount,
		CryptoProvider:       GlobalAnywayCryptoProvider,
		CryptoPaymentLinkID:  GlobalAnywayCryptoPaymentLinkID,
		CryptoPaymentLink:    GlobalAnywayCryptoPaymentLink,
		CardPresets:          append([]AnywayPaymentLinkConfiguration(nil), AnywayCardPresetLinks...),
		CryptoPresets:        append([]AnywayPaymentLinkConfiguration(nil), AnywayCryptoPresetLinks...),
	}
}

func ApplyGlobalAnywayConfiguration(config GlobalAnywayConfiguration) {
	globalAnywayConfigurationMu.Lock()
	defer globalAnywayConfigurationMu.Unlock()
	GlobalAnywayEnabled = config.Enabled
	GlobalAnywayCardEnabled = config.CardEnabled
	GlobalAnywayFlexibleAmount = config.FlexibleAmount
	GlobalAnywayMerchantAPIKey = config.MerchantAPIKey
	GlobalAnywayCredit10ProductID = config.ProductID
	GlobalAnywayCredit10PaymentLinkID = config.PaymentLinkID
	GlobalAnywayCredit10PaymentLink = config.PaymentLink
	GlobalAnywayCryptoEnabled = config.CryptoEnabled
	GlobalAnywayCryptoFlexibleAmount = config.CryptoFlexibleAmount
	GlobalAnywayCryptoProvider = config.CryptoProvider
	GlobalAnywayCryptoPaymentLinkID = config.CryptoPaymentLinkID
	GlobalAnywayCryptoPaymentLink = config.CryptoPaymentLink
}
