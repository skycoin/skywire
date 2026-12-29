package agentserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	api "github.com/skycoin/skycoin-cx-agents/agent-server-api-go"
	modelbackend "github.com/skycoin/skycoin-cx-agents/modelbackend-go"
	modelstub "github.com/skycoin/skycoin-cx-agents/modelstub-go"
)

// backendConfig is one backend of the backends file. key is read once from
// key_file and lives only in memory: it goes into the auth header of the
// forwarded request and nowhere else.
type backendConfig struct {
	listing     api.Backend
	keyFile     string
	key         string
	apiVersion  string
	promptCache bool
	price       *modelbackend.Price
	// httpClient goes through the proxy of the backend, nil without one.
	httpClient *http.Client
}

// backendsDefault is the free stub, always present unless the backends
// file names its own "stub".
func backendStubMake() *backendConfig {
	return &backendConfig{listing: api.Backend{BackendName: api.BackendStub, Provider: api.BackendStub, Model: "stub", PricesKnown: true}, price: &modelbackend.Price{}}
}

// backendsParse reads a backends file of text sections:
//
//	backend NAME
//	provider anthropic|openai|openrouter|stub
//	upstream URL
//	model MODEL
//	key_file PATH
//	api_version VERSION
//	max_reply_tokens N
//	reasoning off|low|default
//	prompt_cache on
//	proxy URL
//	price_input_usd_per_million X
//	price_output_usd_per_million Y
func backendsParse(content []byte) ([]*backendConfig, error) {
	var backends []*backendConfig
	var current *backendConfig
	scanner := bufio.NewScanner(bytes.NewReader(content))
	line := 0
	for scanner.Scan() {
		line++
		text := strings.TrimSpace(scanner.Text())
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		key, lineArgument, _ := strings.Cut(text, " ")
		lineArgument = strings.TrimSpace(lineArgument)
		if key == "backend" {
			if !sandboxNamePattern.MatchString(lineArgument) {
				return nil, fmt.Errorf("backends line %d: backend name %q is not [a-z0-9-]", line, lineArgument)
			}
			current = &backendConfig{listing: api.Backend{BackendName: lineArgument}, apiVersion: "2023-06-01"}
			backends = append(backends, current)
			continue
		}
		if current == nil {
			return nil, fmt.Errorf("backends line %d: %q before the first backend line", line, key)
		}
		var err error
		switch key {
		case "provider":
			current.listing.Provider = lineArgument
		case "upstream":
			current.listing.Upstream = lineArgument
		case "model":
			current.listing.Model = lineArgument
		case "key_file":
			current.keyFile = lineArgument
		case "api_version":
			current.apiVersion = lineArgument
		case "max_reply_tokens":
			current.listing.ReplyLimit, err = strconv.Atoi(lineArgument)
		case "reasoning":
			current.listing.Reasoning = lineArgument
			_, err = modelbackend.ReasoningJSON(lineArgument)
		case "proxy":
			current.httpClient, err = backendProxyClient(lineArgument)
		case "prompt_cache":
			current.promptCache = lineArgument == "on"
		case "price_input_usd_per_million", "price_output_usd_per_million":
			var amount float64
			amount, err = strconv.ParseFloat(lineArgument, 64)
			if current.price == nil {
				current.price = &modelbackend.Price{}
			}
			if key == "price_input_usd_per_million" {
				current.price.Input = amount
			} else {
				current.price.Output = amount
			}
		default:
			err = fmt.Errorf("unknown key %q", key)
		}
		if err != nil {
			return nil, fmt.Errorf("backends line %d: %v", line, err)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	for _, b := range backends {
		switch b.listing.Provider {
		case api.BackendStub:
			if b.price == nil {
				b.price = &modelbackend.Price{}
			}
		case modelbackend.ProviderAnthropic, modelbackend.ProviderOpenAI, modelbackend.ProviderOpenRouter:
			if b.listing.Upstream == "" {
				b.listing.Upstream = modelbackend.ProviderDefaultUpstream[b.listing.Provider]
			}
		default:
			return nil, fmt.Errorf("backend %s: provider %q is not anthropic, openai, openrouter or stub", b.listing.BackendName, b.listing.Provider)
		}
		if b.listing.Model == "" {
			return nil, fmt.Errorf("backend %s has no model", b.listing.BackendName)
		}
	}
	return backends, nil
}

// keyFileRead reads a key file once. It refuses one that group or others
// can read, and never puts the key in an error.
func keyFileRead(path string) (string, error) {
	keyFileStat, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("key file %s: %v", path, err)
	}
	if keyFileStat.Mode().Perm()&0o077 != 0 {
		return "", fmt.Errorf("key file %s is readable by group or others (mode %v), chmod 600 it", path, keyFileStat.Mode().Perm())
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("key file %s: %v", path, err)
	}
	key := strings.TrimSpace(string(content))
	if key == "" {
		return "", fmt.Errorf("key file %s is empty", path)
	}
	return key, nil
}

// backendsLoad reads the -backends file and the key files it names.
func (s *server) backendsLoad() error {
	s.backends = map[string]*backendConfig{api.BackendStub: backendStubMake()}
	s.backendNames = []string{api.BackendStub}
	if s.options.backendsFile == "" {
		if s.options.apiKeyFile != "" {
			return fmt.Errorf("-api-key-file needs -backends")
		}
		return nil
	}
	content, err := os.ReadFile(s.options.backendsFile)
	if err != nil {
		return err
	}
	parsed, err := backendsParse(content)
	if err != nil {
		return err
	}
	if s.options.apiKeyFile != "" {
		if len(parsed) != 1 {
			return fmt.Errorf("-api-key-file needs a backends file of one backend, it has %d", len(parsed))
		}
		parsed[0].keyFile = s.options.apiKeyFile
	}
	for _, b := range parsed {
		if b.keyFile != "" {
			if b.key, err = keyFileRead(b.keyFile); err != nil {
				return err
			}
		}
		if _, known := s.backends[b.listing.BackendName]; !known {
			s.backendNames = append(s.backendNames, b.listing.BackendName)
		}
		s.backends[b.listing.BackendName] = b
	}
	return nil
}

func (b *backendConfig) answer() api.Backend {
	backendListing := b.listing
	backendListing.KeyPresent = b.key != ""
	_, known := b.priceOf(backendListing.Model)
	backendListing.PricesKnown = known
	return backendListing
}

// priceOf is the backend's own price, else the built in price table.
func (b *backendConfig) priceOf(model string) (modelbackend.Price, bool) {
	if b.price != nil {
		return *b.price, true
	}
	return modelbackend.PriceFind(model)
}

func (s *server) backendFind(backendName string) (api.Backend, error) {
	if backendName == "" {
		backendName = api.BackendStub
	}
	b := s.backends[backendName]
	if b == nil {
		return api.Backend{}, api.ErrorMake(api.CodeBackendNotFound, "no backend %q", backendName)
	}
	return b.answer(), nil
}

func (s *server) backendList(w http.ResponseWriter, r *http.Request) error {
	answers := []api.Backend{}
	for _, backendName := range s.backendNames {
		answers = append(answers, s.backends[backendName].answer())
	}
	return jsonWrite(w, http.StatusOK, answers)
}

// exchange is one model request of a run and its answer.
type exchange struct {
	request            []byte
	status             int
	reply              []byte
	model              string
	cache              string
	usage              modelbackend.Usage
	usageSet           bool
	costUSD            float64
	start              time.Time
	elapsedNanoseconds int64
}

// replyToolCallCount is the number of tool_use blocks of a model reply,
// the tool calls the agent runs next, its own tools and the code tools.
func replyToolCallCount(reply []byte) int {
	var answer struct {
		Content []struct {
			Type string `json:"type"`
		} `json:"content"`
	}
	if json.Unmarshal(reply, &answer) != nil {
		return 0
	}
	count := 0
	for _, block := range answer.Content {
		if block.Type == "tool_use" {
			count++
		}
	}
	return count
}

// modelExchange answers a model request of a run: from the cache, or from
// the run's backend, and adds its tokens, cost and tool calls to the turn.
func (s *server) modelExchange(r *run, body []byte) (modelbackend.ProviderReply, error) {
	s.mu.Lock()
	runRecord := r.record
	s.mu.Unlock()
	backend := s.backends[runRecord.Backend]
	if backend == nil {
		return modelbackend.ProviderReply{}, api.ErrorMake(api.CodeBackendNotFound, "no backend %q", runRecord.Backend)
	}
	e := exchange{request: body, start: time.Now(), model: runRecord.Model}
	var err error
	var forwarded modelbackend.ProviderReply
	forwarded, e.cache, err = s.modelAnswer(r, backend, runRecord, body)
	e.status, e.reply = forwarded.Status, forwarded.Reply
	e.elapsedNanoseconds = time.Since(e.start).Nanoseconds()
	if err != nil {
		return modelbackend.ProviderReply{}, err
	}
	var replyModel string
	e.usage, replyModel, e.usageSet = modelbackend.UsageRead(e.reply)
	if replyModel != "" && backend.listing.Provider != api.BackendStub {
		e.model = replyModel
	}
	price, priced := backend.priceOf(e.model)
	if e.usageSet && priced {
		e.costUSD = modelbackend.CostUSD(price, e.usage)
	}
	s.mu.Lock()
	if r.turn != nil {
		t := &r.turn.totals
		t.Rounds++
		if e.status == http.StatusOK {
			t.ToolRuns += replyToolCallCount(e.reply)
		}
		t.ModelSeconds += time.Duration(e.elapsedNanoseconds).Seconds()
		t.TokensIn += e.usage.TokensIn
		t.TokensOut += e.usage.TokensOut
		t.CacheRead += e.usage.TokensCacheRead
		t.CacheWrite += e.usage.TokensCacheWrite
		t.CacheReadReported = t.CacheReadReported || e.usage.CacheReadReported
		t.CacheWriteReported = t.CacheWriteReported || e.usage.CacheWriteReported
		if e.usageSet && !priced {
			t.CostUnknown = true
		}
		switch e.cache {
		case cacheHit:
			t.CacheHits++
			t.CostSavedUSD += e.costUSD
		case cacheMiss:
			t.CacheMisses++
			t.CostUSD += e.costUSD
		default:
			t.CostUSD += e.costUSD
		}
	}
	s.mu.Unlock()
	s.llmEvent(r, e)
	return forwarded, nil
}

// backendForward sends a request to the backend: the stub answers it in
// the server, any other provider gets a copy with the run's model, reply
// limit and reasoning. Only that copy changes and only it carries the key.
func (s *server) backendForward(backend *backendConfig, runRecord api.Run, body []byte) (modelbackend.ProviderReply, error) {
	if backend.listing.Provider == api.BackendStub {
		answer, err := modelstub.ReplyForAttempt(body, s.stubAttemptCounter.AttemptCountNext(runRecord.Identifier, body))
		if err == nil && answer.ConnectionDropped {
			err = errors.New("the stub dropped the connection")
		}
		return modelbackend.ProviderReply{Status: answer.Status, Reply: answer.Body, RetryAfterSecondsText: answer.RetryAfterText}, err
	}
	forwarded := body
	var err error
	if runRecord.Model != "" && runRecord.Model != modelbackend.RequestModel(body) {
		if forwarded, err = modelbackend.RequestModelSet(forwarded, runRecord.Model); err != nil {
			return modelbackend.ProviderReply{}, err
		}
	}
	maxTokens, reasoning, err := forwardLimits(backend, runRecord)
	if err != nil {
		return modelbackend.ProviderReply{}, err
	}
	if maxTokens > 0 || reasoning != nil {
		if forwarded, err = modelbackend.RequestLimitsSet(forwarded, maxTokens, reasoning); err != nil {
			return modelbackend.ProviderReply{}, err
		}
	}
	if backend.promptCache {
		if forwarded, err = modelbackend.RequestCacheMark(forwarded); err != nil {
			return modelbackend.ProviderReply{}, err
		}
	}
	client := http.DefaultClient
	if backend.httpClient != nil {
		client = backend.httpClient
	}
	return modelbackend.ForwardThrough(client, backend.listing.Provider, backend.listing.Upstream, backend.key, backend.apiVersion, forwarded)
}

// forwardLimits are the reply limit and reasoning of the forwarded copy:
// the run's, else the backend's.
func forwardLimits(backend *backendConfig, runRecord api.Run) (int, json.RawMessage, error) {
	maxTokens := runRecord.MaxReplyTokens
	if maxTokens == 0 {
		maxTokens = backend.listing.ReplyLimit
	}
	setting := runRecord.Reasoning
	if setting == "" {
		setting = backend.listing.Reasoning
	}
	reasoning, err := modelbackend.ReasoningJSON(setting)
	return maxTokens, reasoning, err
}

// Cache states of an llm event.
const (
	cacheHit  = "hit"
	cacheMiss = "miss"
	cacheOff  = "off"
)

// backendProxyClient is a client whose requests go through the proxy at
// proxyText, socks5h://127.0.0.1:4445 for the skywire visor's dmsgweb, so
// an upstream such as http://PK.dmsg:18560/v1/messages resolves there.
func backendProxyClient(proxyText string) (*http.Client, error) {
	proxyURL, err := url.Parse(proxyText)
	if err != nil {
		return nil, err
	}
	switch proxyURL.Scheme {
	case "socks5", "socks5h", "http", "https":
	default:
		return nil, fmt.Errorf("proxy %q is not socks5, socks5h, http or https", proxyText)
	}
	return &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}, nil
}
