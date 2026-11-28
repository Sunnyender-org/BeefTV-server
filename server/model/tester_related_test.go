package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestNameKeysRelatedCatchesEmailVariants(t *testing.T) {
	t.Parallel()
	cluster := []string{
		normalizeNameKey("cedarwoodkumarmp8@example.com"),
		normalizeNameKey("thecedarwoodkumarmp@example.com"),
		normalizeNameKey("cedarwoodkumar955@example.com"),
		normalizeNameKey("cedarwoodkumarmagadi@example.com"),
		normalizeNameKey("cedarwoodkumarmp555@example.com"),
	}
	for i := 0; i < len(cluster); i++ {
		for j := i + 1; j < len(cluster); j++ {
			require.True(t, nameKeysRelated(cluster[i], cluster[j]), "%s vs %s", cluster[i], cluster[j])
		}
	}
	require.True(t, nameKeysRelated(normalizeNameKey("wkumarmp12@example.com"), normalizeNameKey("cedarwoodkumarmp8@example.com")))
	require.True(t, nameKeysRelated(normalizeNameKey("wkumarmp12@example.com"), normalizeNameKey("thecedarwoodkumarmp@example.com")))
	require.True(t, nameKeysRelated("vijethk", "vijethkumar"))
	require.True(t, namesRelated(
		accountNameKeys(User{Username: "vijethk12@example.com", Email: "vijethk12@example.com", DisplayName: "Vijeth K"}),
		accountNameKeys(User{Username: "google_7032", Email: "thevijethkumar@example.com", DisplayName: "vijeth kumar"}),
	))
	require.Empty(t, accountNameKeys(User{Email: "vijeth1@example.com", Username: "google_7061"}))
}

func TestNameSearchNeedlesIncludeInnerShortKey(t *testing.T) {
	t.Parallel()
	needles := nameSearchNeedles([]string{normalizeNameKey("thevijethkumar@example.com")})
	require.Contains(t, needles, "vijethk")
	require.Contains(t, needles, "vijeth")
}

func TestNameKeysRelatedIgnoresUnrelatedAndGeneric(t *testing.T) {
	t.Parallel()
	require.False(t, nameKeysRelated(normalizeNameKey("cedarwoodkumarmp8@example.com"), normalizeNameKey("shanthammamcp78@example.com")))
	require.False(t, nameKeysRelated(normalizeNameKey("cedarwoodkumarmp8@example.com"), normalizeNameKey("jackuniblock@example.com")))
	require.False(t, nameKeysRelated(normalizeNameKey("john@example.com"), normalizeNameKey("john@other.test")))
	require.False(t, nameKeysRelated(normalizeNameKey("john1@example.com"), normalizeNameKey("john2@example.com")))
	require.False(t, nameKeysRelated("vijeth", "vijethkumar"))
	require.False(t, nameKeysRelated(normalizeNameKey("alexander@example.com"), normalizeNameKey("alexandra@example.com")))
	require.False(t, nameKeysRelated(normalizeNameKey("tester-target"), normalizeNameKey("tester-common")))
	require.False(t, namesRelated(
		accountNameKeys(User{Username: "google_7002", Email: "alpha@example.com", DisplayName: "Google User"}),
		accountNameKeys(User{Username: "google_7032", Email: "bravo@example.com", DisplayName: "Google User"}),
	))
}

func TestFindRelatedAccountsForTesterMatchesNetworkAndName(t *testing.T) {
	_ = testerUser(t)
	require.NoError(t, DB.AutoMigrate(&User{}, &GlobalTesterClaim{}, &GlobalTesterGrant{}))

	netA := "2001:db8:d015:626f:75f2:b785:bf61:f05c"
	first := User{Username: "google_rel_a", Email: "cedarwoodkumarmp8@example.com", Status: common.UserStatusEnabled, RegisterIp: netA, AffCode: "rel-a"}
	second := User{Username: "google_rel_b", Email: "pinegrove88@example.com", Status: common.UserStatusEnabled, RegisterIp: "2001:db8:d015:626f:9c28:c5f6:bbe7:cf69", AffCode: "rel-b"}
	named := User{Username: "wkumarmp12@example.com", Email: "wkumarmp12@example.com", Status: common.UserStatusDisabled, RegisterIp: "203.0.113.9", AffCode: "rel-c"}
	other := User{Username: "google_rel_d", Email: "jackuniblock@example.com", Status: common.UserStatusEnabled, RegisterIp: "198.51.100.10", AffCode: "rel-d"}
	require.NoError(t, DB.Create(&first).Error)
	require.NoError(t, DB.Create(&second).Error)
	require.NoError(t, DB.Create(&named).Error)
	require.NoError(t, DB.Create(&other).Error)
	require.NoError(t, ApplyGlobalTester(first.Id, 1, "enroll"))

	related, err := FindRelatedAccountsForTester(second.Id)
	require.NoError(t, err)
	require.Len(t, related, 1)
	require.Equal(t, first.Id, related[0].UserID)
	require.True(t, related[0].SameNetwork)
	require.False(t, related[0].SameName)
	require.True(t, related[0].Enrolled)
	require.Equal(t, 10, related[0].Granted)

	namedHits, err := FindRelatedAccountsForTester(first.Id)
	require.NoError(t, err)
	byID := map[int]RelatedTesterAccount{}
	for _, item := range namedHits {
		byID[item.UserID] = item
	}
	require.Contains(t, byID, second.Id)
	require.True(t, byID[second.Id].SameNetwork)
	require.Contains(t, byID, named.Id)
	require.True(t, byID[named.Id].SameName)
	require.False(t, byID[named.Id].SameNetwork)
	require.NotContains(t, byID, other.Id)

	empty := User{Username: "nora-west", Email: "nora.west@example.com", Status: common.UserStatusEnabled, AffCode: "rel-e"}
	twinEmpty := User{Username: "liam-east", Email: "liam.east@example.com", Status: common.UserStatusEnabled, AffCode: "rel-f"}
	require.NoError(t, DB.Create(&empty).Error)
	require.NoError(t, DB.Create(&twinEmpty).Error)
	none, err := FindRelatedAccountsForTester(empty.Id)
	require.NoError(t, err)
	require.Empty(t, none)

	emailOnly := User{Username: "google_rel_e", Email: "thevijethkumar@example.com", Status: common.UserStatusEnabled, RegisterIp: "203.0.113.21", AffCode: "rel-j"}
	longName := User{Username: "google_rel_v", Email: "vijethkumar955@example.com", DisplayName: "vijeth kumar", Status: common.UserStatusEnabled, RegisterIp: "203.0.113.20", AffCode: "rel-g"}
	shortName := User{Username: "vijethk12@example.com", Email: "vijethk12@example.com", DisplayName: "Vijeth K", Status: common.UserStatusEnabled, RegisterIp: "198.51.100.80", AffCode: "rel-h"}
	require.NoError(t, DB.Create(&emailOnly).Error)
	require.NoError(t, DB.Create(&longName).Error)
	require.NoError(t, DB.Create(&shortName).Error)
	shortHits, err := FindRelatedAccountsForTester(shortName.Id)
	require.NoError(t, err)
	shortByID := map[int]RelatedTesterAccount{}
	for _, item := range shortHits {
		shortByID[item.UserID] = item
	}
	require.Contains(t, shortByID, longName.Id)
	require.Contains(t, shortByID, emailOnly.Id)
	require.True(t, shortByID[longName.Id].SameName)
	require.False(t, shortByID[longName.Id].SameNetwork)
	require.NotContains(t, shortByID, first.Id)

	emailOnlyHits, err := FindRelatedAccountsForTester(emailOnly.Id)
	require.NoError(t, err)
	emailOnlyByID := map[int]RelatedTesterAccount{}
	for _, item := range emailOnlyHits {
		emailOnlyByID[item.UserID] = item
	}
	require.Contains(t, emailOnlyByID, shortName.Id)
	require.True(t, emailOnlyByID[shortName.Id].SameName)

	spacedName := User{Username: "kvijeth35@example.com", Email: "kvijeth35@example.com", DisplayName: "Vijeth K", Status: common.UserStatusEnabled, RegisterIp: "198.51.100.81", AffCode: "rel-i"}
	require.NoError(t, DB.Create(&spacedName).Error)
	longHits, err := FindRelatedAccountsForTester(longName.Id)
	require.NoError(t, err)
	longByID := map[int]RelatedTesterAccount{}
	for _, item := range longHits {
		longByID[item.UserID] = item
	}
	require.Contains(t, longByID, shortName.Id)
	require.Contains(t, longByID, spacedName.Id)
	require.True(t, longByID[shortName.Id].SameName)
	require.True(t, longByID[spacedName.Id].SameName)
	require.NotContains(t, longByID, first.Id)
}
