package common

import "testing"

func TestLegacySeedanceOfficialFallbackIsFamilyScoped(t *testing.T) {
	for _, tc := range []struct {
		model, host, upstream string
		want                  bool
	}{
		{"seedance-2.0-portrait", "https://ark.cn-beijing.volces.com", "doubao-seedance-2-0-260128", true},
		{"seedance-2.5-portrait", "https://ark.cn-beijing.volces.com", "doubao-seedance-2-5-260628", true},
		{"seedance-2.0-portrait", "https://ark.ap-southeast.bytepluses.com", "dreamina-seedance-2-0-260128", true},
		{"seedance-2.5-portrait", "https://ark.ap-southeast.bytepluses.com", "dreamina-seedance-2-5-260628", true},
		{"seedance-2.0-portrait", "https://ark.ap-southeast.bytepluses.com", "dreamina-seedance-2-5-260628", false},
		{"seedance-2.0-portrait", "https://ark.cn-beijing.volces.com", "doubao-seedance-2-5-260628", false},
		{"seedance-2.0-portrait", "https://ark.cn-beijing.volces.com.attacker.test", "doubao-seedance-2-0-260128", false},
		{"seedance-2.0-portrait", "https://www.whatstoken.ai", "seedance-2.0-mini", false},
		{"seedance-2.0-portrait", "https://www.whatstoken.ai", "seedance-2.0-self-developed", true},
		{"seedance-2.5-portrait", "https://www.whatstoken.ai", "seedance-2.5-official-relay", true},
		{"seedance-2.0-portrait", "https://www.whatstoken.ai", "seedance-2.5-official-relay", false},
	} {
		if got := WhatsTokenPortraitMappingAllowed(tc.model, tc.host, tc.upstream); got != tc.want {
			t.Errorf("%+v: got %v", tc, got)
		}
	}
}
