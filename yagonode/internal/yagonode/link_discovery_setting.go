package yagonode

import "fmt"

const envLinkDiscoveryCrawl = "YAGO_LINK_DISCOVERY_CRAWL"

func loadLinkDiscoveryCrawl(getenv func(string) string) (bool, error) {
	enabled, err := boolEnv(getenv, envLinkDiscoveryCrawl, false)
	if err != nil {
		return false, fmt.Errorf("%s: %w", envLinkDiscoveryCrawl, err)
	}

	return enabled, nil
}

func (t *runtimeToggles) LinkDiscoveryCrawlEnabled() bool {
	return t != nil && t.linkDiscoveryCrawl.Load()
}

func (t *runtimeToggles) SetLinkDiscoveryCrawl(enabled bool) {
	if t != nil {
		t.linkDiscoveryCrawl.Store(enabled)
	}
}

func linkDiscoveryCrawlDefinition() settingDefinition {
	return settingDefinition{
		key:          "crawl.link_discovery.enabled",
		title:        "Link discovery",
		description:  "Crawl pages that stored pages link to and that this node has not crawled yet.",
		options:      boolSettingOptions(),
		defaultValue: func(config nodeConfig) string { return formatSettingBool(config.LinkDiscoveryCrawl) },
		normalize:    normalizeSettingBool,
		apply: func(config nodeConfig, value string) nodeConfig {
			config.LinkDiscoveryCrawl = value == settingBoolTrue

			return config
		},
		applyLive: func(toggles *runtimeToggles, value string) {
			toggles.SetLinkDiscoveryCrawl(value == settingBoolTrue)
		},
	}
}
