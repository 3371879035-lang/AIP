package config

import (
	"reflect"
	"testing"

	"reasonix/internal/provider"
)

func TestDeepSeekCurrentEstimatesUsePeakRatesForAcceptedNames(t *testing.T) {
	for _, tc := range []struct {
		model, currency string
		want            provider.Pricing
	}{
		{"deepseek-v4-flash", "CNY", provider.Pricing{CacheHit: 0.04, Input: 2, Output: 8, Currency: "¥"}},
		{"deepseek-flash", "CNY", provider.Pricing{CacheHit: 0.04, Input: 2, Output: 8, Currency: "¥"}},
		{"deepseek-v4-flash-vision-exp", "USD", provider.Pricing{CacheHit: 0.006, Input: 0.3, Output: 1.2, Currency: "$"}},
		{"deepseek-v4-flash", "USD", provider.Pricing{CacheHit: 0.006, Input: 0.3, Output: 1.2, Currency: "$"}},
		{"deepseek-v4-pro", "CNY", provider.Pricing{CacheHit: 0.30, Input: 9, Output: 27, Currency: "¥"}},
		{"deepseek-v4-pro", "USD", provider.Pricing{CacheHit: 0.044, Input: 1.32, Output: 3.96, Currency: "$"}},
	} {
		t.Run(tc.model+"/"+tc.currency, func(t *testing.T) {
			got := deepSeekV4PriceForModel(tc.currency, tc.model)
			if !reflect.DeepEqual(got, &tc.want) {
				t.Fatalf("estimate = %+v, want current official peak rate %+v", got, tc.want)
			}
			if !IsKnownDeepSeekOfficialPricing(tc.model, got) {
				t.Fatal("current built-in rate was not recognized")
			}
		})
	}
}

func TestDeepSeekCurrentTemplateRefreshRetainsCustomAndProxyRates(t *testing.T) {
	c := Default()
	c.Language = "zh"
	flash, _ := c.Provider("deepseek-flash")
	flash.Price = &provider.Pricing{CacheHit: 0.02, Input: 1, Output: 2, Currency: "¥"}
	pro, _ := c.Provider("deepseek-pro")
	pro.Price = &provider.Pricing{CacheHit: 0.025, Input: 3, Output: 6, Currency: "¥"}
	custom := provider.Pricing{CacheHit: 0.7, Input: 7, Output: 11, Currency: "¥"}
	c.Providers = append(c.Providers,
		ProviderEntry{Name: "custom-rate", Kind: "openai", BaseURL: "https://api.deepseek.com", Model: "deepseek-v4-flash", Price: &custom},
		ProviderEntry{Name: "proxy-rate", Kind: "openai", BaseURL: "https://example.invalid", Model: "deepseek-v4-flash", Price: &provider.Pricing{CacheHit: 0.02, Input: 1, Output: 2, Currency: "¥"}},
	)
	markPersistedDeepSeekOfficialPricing(c)
	c.ApplyDeepSeekOfficialDefaultPricing()
	flash, _ = c.Provider("deepseek-flash")
	pro, _ = c.Provider("deepseek-pro")
	if flash.Model != "deepseek-v4-flash" || flash.Price.Output != 8 || pro.Price.Output != 27 {
		t.Fatalf("template refresh changed model or retained obsolete rate: %+v %+v", flash, pro)
	}
	gotCustom, _ := c.Provider("custom-rate")
	gotProxy, _ := c.Provider("proxy-rate")
	if !reflect.DeepEqual(gotCustom.Price, &custom) || gotProxy.Price.Output != 2 {
		t.Fatalf("refresh overwrote custom or non-official prices: %+v %+v", gotCustom.Price, gotProxy.Price)
	}
}
