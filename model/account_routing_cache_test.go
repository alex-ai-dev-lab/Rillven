package model

import (
	"maps"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func TestAccountRoutingCacheAndDatabaseChooseSameChannel(t *testing.T) {
	setupAccountPoolModelTest(t)
	require.NoError(t, DB.AutoMigrate(&Ability{}, &ChannelModelStatus{}))
	require.NoError(t, MigrateUpstreamAdmission())

	common.OptionMapRWMutex.Lock()
	oldMap := common.OptionMap
	common.OptionMap = make(map[string]string)
	common.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		common.OptionMapRWMutex.Lock()
		common.OptionMap = oldMap
		common.OptionMapRWMutex.Unlock()
	})
	setInheritedIdentity := func(raw string) {
		common.OptionMapRWMutex.Lock()
		common.OptionMap["client_identity_setting"] = raw
		common.OptionMapRWMutex.Unlock()
	}

	inherited := snapshotTestChannel(31, 100)
	explicit := snapshotTestChannel(32, 90)
	explicit.SetSetting(dto.ChannelSettings{ClientIdentityMode: "per_account"})
	legacy := snapshotTestChannel(33, 80)
	legacy.SetSetting(dto.ChannelSettings{ClientIdentityMode: "per_channel"})
	channels := map[int]*Channel{31: inherited, 32: explicit, 33: legacy}
	setupChannelRuntimeSnapshotTest(t, channels, map[string]map[string][]int{"default": {"gpt-test": {31, 32, 33}}})
	for _, ch := range channels {
		require.NoError(t, DB.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(nil))
	}

	inheritedAccount := UpstreamAccount{ID: "blocked", Provider: "codex", SubjectHash: "blocked-subject", Ciphertext: "fixture", Revision: 1}
	explicitAccount := UpstreamAccount{ID: "healthy", Provider: "codex", SubjectHash: "healthy-subject", Ciphertext: "fixture", Revision: 1}
	require.NoError(t, DB.Create(&inheritedAccount).Error)
	require.NoError(t, DB.Create(&explicitAccount).Error)
	require.NoError(t, DB.Create(&ChannelAccountBinding{ChannelID: 31, SlotID: "inherited-slot", AccountID: inheritedAccount.ID}).Error)
	require.NoError(t, DB.Create(&ChannelAccountBinding{ChannelID: 32, SlotID: "explicit-slot", AccountID: explicitAccount.ID}).Error)

	recordExhausted := func(accountID string) {
		now, err := DatabaseMillis(t.Context())
		require.NoError(t, err)
		require.NoError(t, StoreAccountQuota(t.Context(), []AccountQuotaWindow{{
			AccountID: accountID, Window: "primary", Remaining: 0, ObservedAt: now, ResetAt: now + 3600000, Source: "test",
		}}))
	}
	expect := func(cache bool, excluded map[int]bool, id int) {
		t.Helper()
		common.MemoryCacheEnabled = cache
		ch, err := GetRandomSatisfiedChannelExcluding("default", "gpt-test", 0, excluded)
		require.NoError(t, err)
		require.NotNil(t, ch)
		require.Equal(t, id, ch.Id, "cache enabled: %t", cache)
	}
	checkBoth := func(excluded map[int]bool, id int) {
		t.Helper()
		expect(true, excluded, id)
		expect(false, excluded, id)
	}

	recordExhausted(inheritedAccount.ID)
	setInheritedIdentity("{\"enabled\":true,\"scope\":\"per_account\"}")
	checkBoth(nil, 32)
	checkBoth(map[int]bool{32: true}, 33)

	setInheritedIdentity("{\"enabled\":false,\"scope\":\"per_account\"}")
	checkBoth(nil, 31)
	setInheritedIdentity("{ \"enabled\":")
	checkBoth(nil, 31)
	setInheritedIdentity("{\"enabled\":true,\"scope\":\"per_account\"}")
	recordExhausted(explicitAccount.ID)
	checkBoth(nil, 33)

	// A missing dependency or a stale raw key must still honor the persisted
	// explicit mode and its blocked account during channel selection.
	snapshot := loadChannelRuntimeSnapshot()
	missingSetting := *snapshot
	missingSetting.settings = maps.Clone(snapshot.settings)
	delete(missingSetting.settings, explicit.Id)
	channelRuntimeCache.Store(&missingSetting)
	expect(true, nil, 33)

	staleSetting := *snapshot
	staleSetting.settings = maps.Clone(snapshot.settings)
	staleSetting.settings[explicit.Id] = cachedChannelSetting{
		raw: `{"client_identity_mode":"per_channel"}`, valid: true,
		setting: dto.ChannelSettings{ClientIdentityMode: "per_channel"},
	}
	channelRuntimeCache.Store(&staleSetting)
	expect(true, nil, 33)
	channelRuntimeCache.Store(snapshot)

	updated := *explicit
	updated.SetSetting(dto.ChannelSettings{ClientIdentityMode: "per_channel"})
	require.NoError(t, DB.Model(&Channel{}).Where("id = ?", explicit.Id).UpdateColumn("setting", updated.Setting).Error)
	common.MemoryCacheEnabled = true
	CacheUpdateChannel(&updated)
	checkBoth(nil, 32)
}
