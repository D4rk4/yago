package yagonode

import "testing"

func TestLinkDiscoveryCrawlSettingBootstrap(t *testing.T) {
	for _, test := range []struct {
		value   string
		enabled bool
		refused bool
	}{
		{value: ""},
		{value: "false"},
		{value: "true", enabled: true},
		{value: "maybe", refused: true},
	} {
		t.Run(test.value, func(t *testing.T) {
			config, err := loadNodeConfig(envFrom(map[string]string{
				envPeerHash:           "0123456789AB",
				envPeerName:           "node",
				envLinkDiscoveryCrawl: test.value,
			}))
			if (err != nil) != test.refused || config.LinkDiscoveryCrawl != test.enabled {
				t.Fatalf("enabled = %v, err = %v", config.LinkDiscoveryCrawl, err)
			}
			toggles := newRuntimeToggles(config)
			if toggles.LinkDiscoveryCrawlEnabled() != test.enabled {
				t.Fatalf("live switch = %v", !test.enabled)
			}
		})
	}
}

func TestLinkDiscoveryCrawlSettingAppliesLive(t *testing.T) {
	toggles := &runtimeToggles{}
	definition := linkDiscoveryCrawlDefinition()
	for _, enabled := range []bool{true, false} {
		definition.applyLive(toggles, formatSettingBool(enabled))
		if toggles.LinkDiscoveryCrawlEnabled() != enabled {
			t.Fatalf("live switch = %v", !enabled)
		}
	}
	var absent *runtimeToggles
	definition.applyLive(absent, settingBoolTrue)
	if absent.LinkDiscoveryCrawlEnabled() {
		t.Fatal("absent live switch is on")
	}
}
