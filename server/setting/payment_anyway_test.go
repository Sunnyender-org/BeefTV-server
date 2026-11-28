package setting

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckoutLinkSelectsExactPresetThenFlexibleCustom(t *testing.T) {
	config := GlobalAnywayConfiguration{
		Enabled: true, CardEnabled: true, FlexibleAmount: true,
		PaymentLinkID: "PL_CARD_CUSTOM", PaymentLink: "https://app.anyway.sh/pay/PL_CARD_CUSTOM",
		CryptoEnabled: true, CryptoFlexibleAmount: true, CryptoProvider: "CRYPTO",
		CryptoPaymentLinkID: "PL26V1KD8253LH9K", CryptoPaymentLink: "https://app.anyway.sh/pay/PL26V1KD8253LH9K",
		CardPresets:   defaultAnywayCardPresets(),
		CryptoPresets: defaultAnywayCryptoPresets(),
	}

	custom, ok := config.CheckoutLink(AnywayPaymentMethodCard, 15, true)
	require.True(t, ok)
	require.True(t, custom.FlexibleAmount)
	require.Equal(t, "PL_CARD_CUSTOM", custom.PaymentLinkID)

	preset, ok := config.CheckoutLink(AnywayPaymentMethodCard, 20, true)
	require.True(t, ok)
	require.False(t, preset.FlexibleAmount)
	require.Equal(t, "PL26XWW9USM1BH2C", preset.PaymentLinkID)

	crypto, ok := config.CheckoutLink(AnywayPaymentMethodCrypto, 100, true)
	require.True(t, ok)
	require.False(t, crypto.FlexibleAmount)
	require.Equal(t, "PL26V4YV8MMHV2T9", crypto.PaymentLinkID)

	cryptoCustom, ok := config.CheckoutLink(AnywayPaymentMethodCrypto, 15, true)
	require.True(t, ok)
	require.True(t, cryptoCustom.FlexibleAmount)
	require.Equal(t, "PL26V1KD8253LH9K", cryptoCustom.PaymentLinkID)
}

func TestPaymentMethodForLinkIDMatchesPresetsAndLegacySettlement(t *testing.T) {
	config := GlobalAnywayConfiguration{
		PaymentLinkID: "PL_CARD_CUSTOM", CryptoPaymentLinkID: "PL26V1KD8253LH9K",
		CardPresets: defaultAnywayCardPresets(), CryptoPresets: defaultAnywayCryptoPresets(),
	}
	method, ok := config.PaymentMethodForLinkID("PL26ULH28ACHBETA")
	require.True(t, ok)
	require.Equal(t, AnywayPaymentMethodCard, method)
	method, ok = config.PaymentMethodForLinkID("PL26HTSD7KBAZQ7Q")
	require.True(t, ok)
	require.Equal(t, AnywayPaymentMethodCrypto, method)
	method, ok = config.PaymentMethodForLinkID("PL26V1KD8253LH9K")
	require.True(t, ok)
	require.Equal(t, AnywayPaymentMethodCrypto, method)
	method, ok = config.PaymentMethodForLinkID("PL26Y5J2O5BAZCXK")
	require.True(t, ok)
	require.Equal(t, AnywayPaymentMethodCrypto, method)
	require.True(t, config.AcceptsSettlementProduct("PRD26JA0M40RDGAJR"))
	require.True(t, config.AcceptsSettlementProduct(AnywayCatalogProductID))
	require.False(t, config.AcceptsSettlementProduct("PRD_OTHER"))
}

func TestExactPresetUSD(t *testing.T) {
	amount, ok := ExactPresetUSD(20)
	require.True(t, ok)
	require.Equal(t, 20, amount)
	_, ok = ExactPresetUSD(15)
	require.False(t, ok)
	_, ok = ExactPresetUSD(5)
	require.False(t, ok)
}

func TestAnywayCreditMinimumAndPresets(t *testing.T) {
	require.Equal(t, 5, AnywayMinCreditUSD)
	require.Equal(t, []int{5, 10, 20, 50, 100}, AnywayCreditPresetAmountsUSD)
}

func TestFourDollarCatalogKeepsPreviousCustomLinksForSettlement(t *testing.T) {
	config := GlobalAnywayConfiguration{PaymentLinkID: "PL26GP2RWSS641EZ", CryptoPaymentLinkID: "PL260RU4EQIDO5BA"}
	for id, want := range map[string]string{"PL26GP2RWSS641EZ": AnywayPaymentMethodCard, "PL260K5087POR78H": AnywayPaymentMethodCard, "PL260RU4EQIDO5BA": AnywayPaymentMethodCrypto, "PL26V1KD8253LH9K": AnywayPaymentMethodCrypto} {
		got, ok := config.PaymentMethodForLinkID(id)
		require.True(t, ok, id)
		require.Equal(t, want, got, id)
	}
}
