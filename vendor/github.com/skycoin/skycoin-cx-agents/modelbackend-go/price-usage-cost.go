package modelbackend

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Price is the price of a model in US dollars per million tokens. Without
// their own prices, cache reads cost 10 percent of input and cache writes
// 125 percent, as at Anthropic.
type Price struct {
	Input, Output         float64
	CacheRead, CacheWrite float64
}

var (
	pricesMu sync.Mutex
	prices   = map[string]Price{
		"claude-haiku-5-5":  {Input: 0.10, Output: 0.50},
		"claude-sonnet-5-5": {Input: 2, Output: 10},
		"claude-opus-5-5":   {Input: 4, Output: 20},
	}
)

// OpenRouterModelsURL is OpenRouter's public model list, which carries the
// price of each model per token.
const OpenRouterModelsURL = "https://openrouter.ai/api/v1/models"

// PriceSet sets the price of a model.
func PriceSet(model string, price Price) {
	pricesMu.Lock()
	defer pricesMu.Unlock()
	prices[model] = price
}

// PriceDelete removes the price of a model.
func PriceDelete(model string) {
	pricesMu.Lock()
	defer pricesMu.Unlock()
	delete(prices, model)
}

// PriceFind is the price of model, also when the name carries a suffix
// after the priced name, such as a date.
func PriceFind(model string) (Price, bool) {
	pricesMu.Lock()
	defer pricesMu.Unlock()
	if price, found := prices[model]; found {
		return price, true
	}
	for modelName, price := range prices {
		if strings.HasPrefix(model, modelName+"-") {
			return price, true
		}
	}
	return Price{}, false
}

// PricesOpenRouterLoad adds the prices of the OpenRouter model list at url.
func PricesOpenRouterLoad(url string) error {
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("openrouter prices: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("openrouter prices: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("openrouter prices: %s answered %d", url, resp.StatusCode)
	}
	parsed, err := PricesOpenRouterParse(body)
	if err != nil {
		return err
	}
	for modelName, price := range parsed {
		PriceSet(modelName, price)
	}
	return nil
}

// PricesOpenRouterParse reads the prices of an OpenRouter model list,
// whose prices are US dollars per token as decimal strings.
func PricesOpenRouterParse(body []byte) (map[string]Price, error) {
	var list struct {
		Data []struct {
			ID      string `json:"id"`
			Pricing struct {
				Prompt          string `json:"prompt"`
				Completion      string `json:"completion"`
				InputCacheRead  string `json:"input_cache_read"`
				InputCacheWrite string `json:"input_cache_write"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, fmt.Errorf("openrouter prices: %w", err)
	}
	perMillion := func(s string) (float64, error) {
		if s == "" {
			return 0, nil
		}
		v, err := strconv.ParseFloat(s, 64)
		return v * 1e6, err
	}
	parsed := map[string]Price{}
	for _, m := range list.Data {
		var p Price
		var errs [4]error
		p.Input, errs[0] = perMillion(m.Pricing.Prompt)
		p.Output, errs[1] = perMillion(m.Pricing.Completion)
		p.CacheRead, errs[2] = perMillion(m.Pricing.InputCacheRead)
		p.CacheWrite, errs[3] = perMillion(m.Pricing.InputCacheWrite)
		for _, err := range errs {
			if err != nil {
				return nil, fmt.Errorf("openrouter prices of %s: %w", m.ID, err)
			}
		}
		if p.CacheRead == 0 {
			p.CacheRead = p.Input
		}
		if p.CacheWrite == 0 {
			p.CacheWrite = p.Input
		}
		parsed[m.ID] = p
	}
	if len(parsed) == 0 {
		return nil, fmt.Errorf("openrouter prices: the list holds no models")
	}
	return parsed, nil
}

// PriceLoad makes sure model has a price, loading the OpenRouter list at
// url for an OpenRouter model ID such as qwen/qwen3.8-27b.
func PriceLoad(model, url string) error {
	if _, found := PriceFind(model); found || !strings.Contains(model, "/") {
		return nil
	}
	return PricesOpenRouterLoad(url)
}

// Usage is the token count of one reply. The reported flags tell a cache count
// of 0 from one the reply did not hold.
type Usage struct {
	TokensIn, TokensOut                   int64
	TokensCacheRead, TokensCacheWrite     int64
	CacheReadReported, CacheWriteReported bool
}

// CostUSD is the cost of one reply's usage at price.
func CostUSD(price Price, usage Usage) float64 {
	cacheRead, cacheWrite := price.CacheRead, price.CacheWrite
	if cacheRead == 0 && cacheWrite == 0 {
		cacheRead, cacheWrite = price.Input*0.1, price.Input*1.25
	}
	return (float64(usage.TokensIn)*price.Input +
		float64(usage.TokensCacheRead)*cacheRead +
		float64(usage.TokensCacheWrite)*cacheWrite +
		float64(usage.TokensOut)*price.Output) / 1e6
}

// UsageRead reads the usage and model of an Anthropic reply. found is false
// when the reply has no usage.
func UsageRead(reply []byte) (usage Usage, model string, found bool) {
	var r struct {
		Model string `json:"model"`
		Usage *struct {
			InputTokens              int64  `json:"input_tokens"`
			OutputTokens             int64  `json:"output_tokens"`
			CacheReadInputTokens     *int64 `json:"cache_read_input_tokens"`
			CacheCreationInputTokens *int64 `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(reply, &r) != nil || r.Usage == nil {
		return Usage{}, r.Model, false
	}
	usage = Usage{TokensIn: r.Usage.InputTokens, TokensOut: r.Usage.OutputTokens}
	if count := r.Usage.CacheReadInputTokens; count != nil {
		usage.TokensCacheRead, usage.CacheReadReported = *count, true
	}
	if count := r.Usage.CacheCreationInputTokens; count != nil {
		usage.TokensCacheWrite, usage.CacheWriteReported = *count, true
	}
	return usage, r.Model, true
}
