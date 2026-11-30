package demo

import (
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/JoaoVictorVM/comporta/internal/config"
	"github.com/JoaoVictorVM/comporta/internal/fakeprovider"
	"github.com/JoaoVictorVM/comporta/internal/pricing"
)

func demoSnapshot(t *testing.T) (*config.Candidate, string) {
	t.Helper()
	dir := t.TempDir()
	text := Config(ConfigInput{DataDir: filepath.Join(dir, "data"), FakePort: 40123, ProxyPort: DefaultProxyPort, AdminPort: DefaultAdminPort})
	catalog, err := pricing.Embedded()
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := config.LoadBytes([]byte(text), filepath.Join(dir, "comporta.yaml"), config.Options{Catalog: catalog})
	if err != nil {
		t.Fatalf("the generated configuration is invalid: %v\n%s", err, text)
	}
	return candidate, text
}

func TestDemoConfigHasThreeAppsAndNoSecrets(t *testing.T) {
	snapshot, text := demoSnapshot(t)
	if got, want := snapshot.AppNames(), slices.Sorted(slices.Values(Apps())); !slices.Equal(got, want) {
		t.Fatalf("apps %v, want %v", got, want)
	}
	for _, secret := range []string{"api_key", "${", "token", "secret"} {
		if strings.Contains(text, secret) {
			t.Fatalf("the configuration mentions %q", secret)
		}
	}
}

func TestDemoConfigUsesOnlyLoopback(t *testing.T) {
	snapshot, text := demoSnapshot(t)
	listeners := snapshot.Listeners()
	for _, bind := range []string{listeners.Proxy.Bind, listeners.Admin.Bind} {
		if addr, err := netip.ParseAddr(bind); err != nil || !addr.IsLoopback() {
			t.Fatalf("listener bound to %q", bind)
		}
	}
	if listeners.Proxy.Port != DefaultProxyPort || listeners.Admin.Port != DefaultAdminPort {
		t.Fatalf("ports %d and %d", listeners.Proxy.Port, listeners.Admin.Port)
	}
	urls := regexp.MustCompile(`base_url: (\S+)`).FindAllStringSubmatch(text, -1)
	if len(urls) != 2 {
		t.Fatalf("%d base URLs for two providers", len(urls))
	}
	for _, match := range urls {
		parsed, err := url.Parse(match[1])
		if err != nil {
			t.Fatal(err)
		}
		if addr, err := netip.ParseAddr(parsed.Hostname()); err != nil || !addr.IsLoopback() || parsed.Port() != "40123" {
			t.Fatalf("provider at %s", match[1])
		}
	}
}

// microusd is the cost of tokens at a price in USD per million tokens.
func microusd(tokens int64, price float64) int64 { return int64(float64(tokens) * price) }

func TestDemoCostsReachExpectedPolicies(t *testing.T) {
	reserve := func(model, user string) int64 {
		input, err := pricing.EstimateInput(int64(len(openAIBody(model, user))), 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return microusd(input, Prices[model].Input) + microusd(MaxTokens, Prices[model].Output)
	}
	settled := func(model string) int64 {
		return microusd(fakeprovider.FixtureInputTokens, Prices[model].Input) + microusd(fakeprovider.FixtureOutputTokens, Prices[model].Output)
	}
	budget, hardCap := int64(BudgetUSDPerDay*1e6), int64(HardCapUSDPerDay*1e6)

	// The initial traffic of the ten budget users is economy and settled.
	spent := 10 * settled(ModelEconomy)
	if spent+reserve(ModelPremium, BudgetUser) > budget {
		t.Fatalf("the first premium call is already over budget: %d + %d > %d", spent, reserve(ModelPremium, BudgetUser), budget)
	}
	attempts := 0
	for spent+reserve(ModelPremium, BudgetUser) <= budget {
		spent += settled(ModelPremium)
		attempts++
	}
	if attempts+1 > maxPremiumAttempts {
		t.Fatalf("the downgrade needs %d premium calls, the script allows %d", attempts+1, maxPremiumAttempts)
	}
	if spent+reserve(ModelEconomy, BudgetUser) > hardCap {
		t.Fatalf("the downgraded call would meet the hard cap: %d > %d", spent+reserve(ModelEconomy, BudgetUser), hardCap)
	}
	if PerUserRPM != blockArrivals-1 {
		t.Fatalf("per-user limit %d does not refuse arrival %d", PerUserRPM, blockArrivals)
	}
}
