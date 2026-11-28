package ratio_setting

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEnterprisePricebookInvoiceReferenceBounds(t *testing.T) {
	for _, tc := range []struct {
		usdCNY, reserveUSD float64
		valid              bool
	}{
		{7.2, 2, true}, {5, 100, true}, {10, 0.01, true},
		{4, 2, false}, {11, 2, false}, {7.2, 0, false}, {7.2, 101, false},
	} {
		raw := fmt.Sprintf(`{"h3":{"video_pricing":{"mode":"seconds","rates":{"480p":{"output":1,"reference_video":0}},"fal_reference":{"usd_cny":%g,"reserve_usd":%g}}}}`, tc.usdCNY, tc.reserveUSD)
		_, err := ParseEnterpriseCNYPricebook(raw)
		if tc.valid {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
		}
	}
}
