package upstream

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	listTotalUnknown = -1
	listTotalDirect  = -2
)

type Sub2Client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

type Sub2Group struct {
	ID             int64    `json:"id"`
	Name           string   `json:"name"`
	Platform       string   `json:"platform"`
	Status         any      `json:"status"`
	RateMultiplier *float64 `json:"rate_multiplier"`
}

type Sub2AccountGroup struct {
	GroupID  int64      `json:"group_id"`
	Priority *int       `json:"priority"`
	Group    *Sub2Group `json:"group"`
}

type Sub2Account struct {
	ID             int64              `json:"id"`
	Name           string             `json:"name"`
	Platform       string             `json:"platform"`
	Type           string             `json:"type"`
	Status         any                `json:"status"`
	Schedulable    bool               `json:"schedulable"`
	Priority       int                `json:"priority"`
	RateMultiplier *float64           `json:"rate_multiplier"`
	UpdatedAt      *time.Time         `json:"updated_at"`
	AccountGroups  []Sub2AccountGroup `json:"account_groups"`
}

type AccountUpdate struct {
	Priority       *int     `json:"priority,omitempty"`
	RateMultiplier *float64 `json:"rate_multiplier,omitempty"`
}

type ProbeResult struct {
	Success     bool   `json:"success"`
	Message     string `json:"message"`
	LatencyMS   int    `json:"latency_ms"`
	Model       string `json:"model,omitempty"`
	HTTPStatus  *int   `json:"http_status,omitempty"`
	Code        string `json:"code,omitempty"`
	FailureData string `json:"failure_data,omitempty"`
}

type AccountModel struct {
	ID          string `json:"id"`
	Type        string `json:"type,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
}

type BillingResult struct {
	Status                  string
	EffectiveRateMultiplier float64
	Endpoint                string
}

func NewSub2Client(rawURL, apiKey string, client *http.Client) (*Sub2Client, error) {
	baseURL, err := NormalizeBaseURL(rawURL)
	if err != nil {
		return nil, err
	}
	baseURL = trimURLSuffix(baseURL, "/api/v1/admin", "/api/v1")
	apiKey = strings.TrimSpace(apiKey)
	if err := validateHeaderValue("Sub2API admin API key", apiKey); err != nil {
		return nil, err
	}
	return &Sub2Client{baseURL: baseURL + "/api/v1/admin", apiKey: apiKey, http: defaultHTTPClient(client)}, nil
}

func (c *Sub2Client) request(ctx context.Context, method, path string, body any, accept string) ([]byte, error) {
	var payload *bytes.Reader
	if body == nil {
		payload = bytes.NewReader(nil)
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = bytes.NewReader(encoded)
	}
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, payload)
	if err != nil {
		return nil, err
	}
	request.Header.Set("x-api-key", c.apiKey)
	request.Header.Set("Accept", accept)
	request.Header.Set("Content-Type", "application/json; charset=utf-8")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, fmt.Errorf("Sub2API %s %s: %w", method, path, err)
	}
	responseBody, readErr := readResponse(response)
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, responseError("Sub2API", method, path, response, responseBody)
	}
	return responseBody, nil
}

func unwrapJSON(raw []byte) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return nil, errors.New("upstream returned invalid JSON")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("upstream returned null JSON")
	}
	if trimmed[0] != '{' {
		return trimmed, nil
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &object); err != nil {
		return nil, errors.New("upstream returned invalid JSON")
	}
	codeRaw, hasCode := object["code"]
	if !hasCode || string(bytes.TrimSpace(codeRaw)) == "null" {
		return trimmed, nil
	}
	var code int
	if err := json.Unmarshal(codeRaw, &code); err != nil {
		// Account-test events may use a string "code" field and are not API
		// envelopes. Only a numeric code identifies the Sub2API envelope.
		return trimmed, nil
	}
	message := ""
	_ = json.Unmarshal(object["message"], &message)
	if code != 0 {
		message = compactUntrustedText(message, maxErrorRunes)
		if message == "" {
			message = "request rejected"
		}
		return nil, fmt.Errorf("upstream rejected request (code %d): %s", code, message)
	}
	data, ok := object["data"]
	if !ok || len(data) == 0 || string(data) == "null" {
		return nil, errors.New("upstream success envelope did not include data")
	}
	return data, nil
}

func decodeList[T any](raw []byte) ([]T, int, error) {
	data, err := unwrapJSON(raw)
	if err != nil {
		return nil, 0, err
	}
	var direct []T
	if json.Unmarshal(data, &direct) == nil {
		return direct, listTotalDirect, nil
	}
	var page map[string]json.RawMessage
	if err := json.Unmarshal(data, &page); err != nil {
		return nil, 0, errors.New("unexpected upstream list response")
	}
	itemsRaw, ok := page["items"]
	if !ok {
		nestedRaw, nested := page["data"]
		if nested {
			if json.Unmarshal(nestedRaw, &direct) == nil {
				return direct, listTotalDirect, nil
			}
			var nestedPage map[string]json.RawMessage
			if json.Unmarshal(nestedRaw, &nestedPage) == nil {
				itemsRaw, ok = nestedPage["items"]
				if _, exists := page["total"]; !exists {
					page["total"] = nestedPage["total"]
				}
			}
		}
	}
	if !ok {
		return nil, 0, errors.New("unexpected upstream list response")
	}
	var items []T
	if string(itemsRaw) == "null" {
		items = []T{}
	} else if err := json.Unmarshal(itemsRaw, &items); err != nil {
		return nil, 0, errors.New("unexpected upstream list items")
	}
	total := listTotalUnknown
	if totalRaw, exists := page["total"]; exists && len(totalRaw) > 0 && string(totalRaw) != "null" {
		if err := json.Unmarshal(totalRaw, &total); err != nil || total < 0 {
			return nil, 0, errors.New("unexpected upstream list total")
		}
	}
	return items, total, nil
}

func decodeObject[T any](raw []byte) (T, error) {
	var result T
	data, err := unwrapJSON(raw)
	if err != nil {
		return result, err
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return result, errors.New("unexpected upstream object response")
	}
	return result, nil
}

func (c *Sub2Client) ListGroups(ctx context.Context) ([]Sub2Group, error) {
	raw, err := c.request(ctx, http.MethodGet, "/groups/all", nil, "application/json")
	if err != nil {
		return nil, err
	}
	items, _, err := decodeList[Sub2Group](raw)
	if err != nil {
		return nil, err
	}
	for _, item := range items {
		if item.ID <= 0 {
			return nil, errors.New("Sub2API returned an invalid group ID")
		}
		if item.RateMultiplier != nil && (!finite(*item.RateMultiplier) || *item.RateMultiplier < 0) {
			return nil, errors.New("Sub2API returned an invalid group rate multiplier")
		}
	}
	return items, nil
}

func (c *Sub2Client) ListAccounts(ctx context.Context) ([]Sub2Account, error) {
	const pageSize = 200
	all := make([]Sub2Account, 0, pageSize)
	seen := make(map[int64]struct{})
	for page := 1; page <= 10000; page++ {
		query := url.Values{"page": {strconv.Itoa(page)}, "page_size": {strconv.Itoa(pageSize)}, "include_scheduler_score": {"false"}}
		raw, err := c.request(ctx, http.MethodGet, "/accounts?"+query.Encode(), nil, "application/json")
		if err != nil {
			return nil, err
		}
		items, total, err := decodeList[Sub2Account](raw)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if item.ID <= 0 {
				return nil, errors.New("Sub2API returned an invalid account ID")
			}
			if item.RateMultiplier != nil && (!finite(*item.RateMultiplier) || *item.RateMultiplier < 0) {
				return nil, fmt.Errorf("Sub2API returned an invalid rate multiplier for account %d", item.ID)
			}
			if _, duplicate := seen[item.ID]; duplicate {
				return nil, fmt.Errorf("Sub2API account pagination repeated account ID %d", item.ID)
			}
			seen[item.ID] = struct{}{}
		}
		all = append(all, items...)
		if total == listTotalDirect {
			return all, nil
		}
		if total >= 0 && len(all) >= total {
			return all, nil
		}
		if len(items) == 0 {
			if total > len(all) {
				return nil, fmt.Errorf("Sub2API account pagination stalled after %d of %d accounts", len(all), total)
			}
			return all, nil
		}
		if total == listTotalUnknown && len(items) < pageSize {
			return all, nil
		}
	}
	return nil, errors.New("Sub2API account pagination exceeded 10000 pages")
}

func (c *Sub2Client) GetAccount(ctx context.Context, accountID int64) (Sub2Account, error) {
	if accountID <= 0 {
		return Sub2Account{}, errors.New("Sub2API account ID must be positive")
	}
	raw, err := c.request(ctx, http.MethodGet, "/accounts/"+strconv.FormatInt(accountID, 10), nil, "application/json")
	if err != nil {
		return Sub2Account{}, err
	}
	account, err := decodeObject[Sub2Account](raw)
	if err != nil {
		return Sub2Account{}, err
	}
	return validateSub2Account(account, accountID)
}

func (c *Sub2Client) ListAccountModels(ctx context.Context, accountID int64) ([]AccountModel, error) {
	path := "/accounts/" + strconv.FormatInt(accountID, 10) + "/models"
	raw, err := c.request(ctx, http.MethodGet, path, nil, "application/json")
	if err != nil {
		return nil, err
	}
	data, err := unwrapJSON(raw)
	if err != nil {
		return nil, err
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, errors.New("invalid Sub2API model response")
	}
	if object, ok := value.(map[string]any); ok {
		if items, exists := object["items"]; exists {
			value = items
		} else if nested, exists := object["data"]; exists {
			value = nested
		}
	}
	items, ok := value.([]any)
	if !ok {
		return nil, errors.New("unexpected Sub2API model response")
	}
	models := make([]AccountModel, 0, len(items))
	seen := make(map[string]struct{})
	for _, rawItem := range items {
		model := AccountModel{}
		switch item := rawItem.(type) {
		case string:
			model.ID = strings.TrimSpace(item)
		case map[string]any:
			model.ID = strings.TrimSpace(fmt.Sprint(item["id"]))
			if item["id"] == nil {
				model.ID = ""
			}
			if text, ok := item["type"].(string); ok {
				model.Type = strings.TrimSpace(text)
			}
			if text, ok := item["display_name"].(string); ok {
				model.DisplayName = strings.TrimSpace(text)
			}
		}
		if model.ID == "" {
			continue
		}
		if _, duplicate := seen[model.ID]; duplicate {
			continue
		}
		seen[model.ID] = struct{}{}
		models = append(models, model)
	}
	return models, nil
}

func (c *Sub2Client) UpdateAccount(ctx context.Context, accountID int64, update AccountUpdate) (Sub2Account, error) {
	if accountID <= 0 {
		return Sub2Account{}, errors.New("Sub2API account ID must be positive")
	}
	if update.Priority == nil && update.RateMultiplier == nil {
		return Sub2Account{}, errors.New("Sub2API account update is empty")
	}
	if update.RateMultiplier != nil && (!finite(*update.RateMultiplier) || *update.RateMultiplier < 0) {
		return Sub2Account{}, errors.New("Sub2API account rate multiplier must be finite and non-negative")
	}
	path := "/accounts/" + strconv.FormatInt(accountID, 10)
	raw, err := c.request(ctx, http.MethodPut, path, update, "application/json")
	if err != nil {
		return Sub2Account{}, err
	}
	account, err := decodeObject[Sub2Account](raw)
	if err != nil {
		return Sub2Account{}, err
	}
	return validateSub2Account(account, accountID)
}

func (c *Sub2Client) SetSchedulable(ctx context.Context, accountID int64, enabled bool) (Sub2Account, error) {
	if accountID <= 0 {
		return Sub2Account{}, errors.New("Sub2API account ID must be positive")
	}
	path := "/accounts/" + strconv.FormatInt(accountID, 10) + "/schedulable"
	raw, err := c.request(ctx, http.MethodPost, path, map[string]bool{"schedulable": enabled}, "application/json")
	if err != nil {
		return Sub2Account{}, err
	}
	account, err := decodeObject[Sub2Account](raw)
	if err != nil {
		return Sub2Account{}, err
	}
	return validateSub2Account(account, accountID)
}

func (c *Sub2Client) TestAccount(ctx context.Context, accountID int64, model string) (ProbeResult, error) {
	if accountID <= 0 {
		return ProbeResult{}, errors.New("Sub2API account ID must be positive")
	}
	started := time.Now()
	body := map[string]string{}
	model = strings.TrimSpace(model)
	if model != "" {
		body["model_id"] = model
	}
	path := "/accounts/" + strconv.FormatInt(accountID, 10) + "/test"
	raw, err := c.request(ctx, http.MethodPost, path, body, "text/event-stream, application/json")
	if err != nil {
		return ProbeResult{}, err
	}
	if envelopeErr := probeEnvelopeFailure(raw); envelopeErr != nil {
		return ProbeResult{}, fmt.Errorf("Sub2API account test: %w", envelopeErr)
	}
	result := ParseProbeResponse(raw, int(time.Since(started).Milliseconds()))
	if result.Model == "" {
		result.Model = model
	}
	return result, nil
}

func (c *Sub2Client) ProbeBilling(ctx context.Context, accountID int64) (BillingResult, error) {
	if accountID <= 0 {
		return BillingResult{}, errors.New("Sub2API account ID must be positive")
	}
	path := "/accounts/" + strconv.FormatInt(accountID, 10) + "/upstream-billing-probe"
	raw, err := c.request(ctx, http.MethodPost, path, nil, "application/json")
	if err != nil {
		return BillingResult{}, err
	}
	data, err := unwrapJSON(raw)
	if err != nil {
		return BillingResult{}, err
	}
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(data, &payload); err != nil {
		return BillingResult{}, errors.New("invalid Sub2API billing probe response")
	}
	if accountIDRaw, ok := payload["account_id"]; ok {
		var responseAccountID int64
		if err := json.Unmarshal(accountIDRaw, &responseAccountID); err != nil || responseAccountID != accountID {
			return BillingResult{}, errors.New("Sub2API billing probe returned a mismatched account ID")
		}
	}
	snapshot := data
	if snapshotRaw, ok := payload["snapshot"]; ok && len(snapshotRaw) > 0 && string(snapshotRaw) != "null" {
		snapshot = snapshotRaw
	}
	var decodedSnapshot struct {
		Status string                     `json:"status"`
		Data   map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(snapshot, &decodedSnapshot); err != nil {
		return BillingResult{}, errors.New("invalid Sub2API billing probe snapshot")
	}
	status := strings.ToLower(strings.TrimSpace(decodedSnapshot.Status))
	if status != "ok" {
		return BillingResult{}, fmt.Errorf("Sub2API billing probe status is %q", status)
	}
	rateRaw, ok := decodedSnapshot.Data["effective_rate_multiplier"]
	if !ok {
		return BillingResult{}, errors.New("Sub2API billing probe did not include effective_rate_multiplier")
	}
	rate, ok := decodeFiniteNumber(rateRaw)
	if !ok || rate < 0 {
		return BillingResult{}, errors.New("Sub2API billing probe returned an invalid effective_rate_multiplier")
	}
	return BillingResult{Status: status, EffectiveRateMultiplier: rate, Endpoint: path}, nil
}

func (c *Sub2Client) Version(ctx context.Context) string {
	raw, err := c.request(ctx, http.MethodGet, "/system/version", nil, "application/json")
	if err != nil {
		return ""
	}
	data, err := unwrapJSON(raw)
	if err != nil {
		return ""
	}
	var direct string
	if json.Unmarshal(data, &direct) == nil {
		return direct
	}
	var object struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal(data, &object)
	return object.Version
}

func decodeFiniteNumber(raw json.RawMessage) (float64, bool) {
	var number json.Number
	if err := json.Unmarshal(raw, &number); err == nil {
		value, err := number.Float64()
		return value, err == nil && finite(value)
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, false
	}
	value, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	return value, err == nil && finite(value)
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}

func validateSub2Account(account Sub2Account, expectedID int64) (Sub2Account, error) {
	if account.ID <= 0 || account.ID != expectedID {
		return Sub2Account{}, errors.New("Sub2API returned a mismatched account ID")
	}
	if account.RateMultiplier != nil && (!finite(*account.RateMultiplier) || *account.RateMultiplier < 0) {
		return Sub2Account{}, errors.New("Sub2API returned an invalid account rate multiplier")
	}
	return account, nil
}
