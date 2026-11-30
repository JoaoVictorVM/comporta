package demo

import (
	"fmt"
	"strconv"
)

// Default public listeners of the demo.
const (
	DefaultProxyPort = 8080
	DefaultAdminPort = 8081
)

// Price is a demo price in USD per million tokens.
type Price struct {
	Input, Output float64
}

// Prices are explicit in the configuration, so the demo never depends on the
// embedded catalog.
var Prices = map[string]Price{
	ModelPrimary:  {10, 30},
	ModelFallback: {2, 6},
	ModelPremium:  {10, 30},
	ModelEconomy:  {1, 5},
	ModelAgent:    {2, 8},
}

// Budget of budget-demo, in USD. The daily budget fits the initial economy
// traffic and the first premium calls; once their settled cost plus one more
// premium reservation passes it, the policy downgrades. The hard cap stays far
// above, so the downgraded call is still accepted.
const (
	BudgetUSDPerDay  = 0.0009
	HardCapUSDPerDay = 0.003
	// PerUserRPM is the per-user limit of support-demo.
	PerUserRPM = blockArrivals - 1
	// MaxTokens of every synthetic request; it bounds each reservation.
	MaxTokens = 8
	// AgentMaxTokens is fixed by the fake provider's agent client.
	AgentMaxTokens = 64
)

// ConfigInput is what changes between runs: where the data lives, where the
// fake provider listens and which ports the gateway opens.
type ConfigInput struct {
	DataDir   string
	FakePort  int
	ProxyPort int
	AdminPort int
}

// Config renders the canonical YAML. Every provider points to the loopback
// fake, and no provider has a key.
func Config(in ConfigInput) string {
	fake := "http://127.0.0.1:" + strconv.Itoa(in.FakePort)
	price := func(model string) string {
		p := Prices[model]
		return fmt.Sprintf("  %s: {input: %g, output: %g, cache_write: 0, cache_read: 0}\n", model, p.Input, p.Output)
	}
	return "timezone: UTC\n" +
		"data_dir: " + strconv.Quote(in.DataDir) + "\n" +
		"fail_mode: fail_closed\n" +
		"listeners:\n" +
		"  proxy:\n    bind: 127.0.0.1\n    port: " + strconv.Itoa(in.ProxyPort) + "\n" +
		"  admin:\n    bind: 127.0.0.1\n    port: " + strconv.Itoa(in.AdminPort) + "\n" +
		"providers:\n" +
		"  demo-openai:\n    api_format: openai\n    base_url: " + fake + "/v1\n" +
		"    models: [" + ModelPrimary + ", " + ModelFallback + ", " + ModelPremium + ", " + ModelEconomy + "]\n" +
		"  demo-anthropic:\n    api_format: anthropic\n    base_url: " + fake + "\n" +
		"    models: [" + ModelAgent + "]\n" +
		"pricing:\n" +
		price(ModelPrimary) + price(ModelFallback) + price(ModelPremium) + price(ModelEconomy) + price(ModelAgent) +
		"apps:\n" +
		"  " + AppSupport + ":\n" +
		"    require_user: true\n" +
		"    allowed_models: [" + ModelPrimary + ", " + ModelFallback + "]\n" +
		"    on_limit: block\n" +
		"    fallback: [" + ModelPrimary + ", " + ModelFallback + "]\n" +
		"    per_user:\n      limits:\n        requests_per_minute: " + strconv.Itoa(PerUserRPM) + "\n" +
		"  " + AppBudget + ":\n" +
		"    require_user: true\n" +
		"    allowed_models: [" + ModelPremium + ", " + ModelEconomy + "]\n" +
		"    on_limit: downgrade\n" +
		"    downgrade_to: " + ModelEconomy + "\n" +
		"    budget:\n      usd_per_day: " + strconv.FormatFloat(BudgetUSDPerDay, 'f', -1, 64) + "\n" +
		"    hard_cap:\n      usd_per_day: " + strconv.FormatFloat(HardCapUSDPerDay, 'f', -1, 64) + "\n" +
		"  " + AppAgent + ":\n" +
		"    require_user: true\n" +
		"    allowed_models: [" + ModelAgent + "]\n" +
		"    loop_guard:\n      enabled: true\n      similar_requests: " + strconv.Itoa(loopRepeats) + "\n      similar_window: 30s\n      cooldown: 120s\n"
}
