// Package openaiprice estimates what OpenAI models would cost at API rates.
package openaiprice

// Price is in US dollars per million tokens.
type Price struct {
	InputPerM     float64
	CacheReadPerM float64
	OutputPerM    float64
}

// longContextThreshold is per request. A request above it is billed entirely
// at the long rate.
const longContextThreshold = 272_000

var prices = map[string]struct{ short, long Price }{
	"gpt-6.2-sol": {
		short: Price{InputPerM: 2, CacheReadPerM: 0.10, OutputPerM: 10},
		long:  Price{InputPerM: 4, CacheReadPerM: 0.20, OutputPerM: 15},
	},
	"gpt-6.3-astra": {
		short: Price{InputPerM: 8, CacheReadPerM: 0.40, OutputPerM: 40},
		long:  Price{InputPerM: 16, CacheReadPerM: 0.80, OutputPerM: 60},
	},
	"gpt-6.1-terra": {
		short: Price{InputPerM: 1, CacheReadPerM: 0.05, OutputPerM: 5},
		long:  Price{InputPerM: 2, CacheReadPerM: 0.10, OutputPerM: 7.50},
	},
	"gpt-6-luna": {
		short: Price{InputPerM: 0.10, CacheReadPerM: 0.01, OutputPerM: 0.50},
		long:  Price{InputPerM: 0.20, CacheReadPerM: 0.02, OutputPerM: 0.75},
	},
}

// Cost is for one request without cache writes. The input tokens leave out
// cached ones. It returns 0 for an unknown model.
func Cost(model string, input, cacheRead, output int) float64 {
	price, _ := Lookup(model, input+cacheRead)
	return (float64(input)*price.InputPerM + float64(cacheRead)*price.CacheReadPerM + float64(output)*price.OutputPerM) / 1_000_000
}

// Lookup takes the input tokens of one request, including cached ones.
func Lookup(model string, inputTokens int) (Price, bool) {
	tiers, ok := prices[model]
	if inputTokens > longContextThreshold {
		return tiers.long, ok
	}
	return tiers.short, ok
}
