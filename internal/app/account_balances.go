package app

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/langrenjh-alt/S2AM-GO/internal/upstream"
)

const (
	maxBalanceAccountIDs           = 200
	balanceCredentialConcurrency   = 4
	balanceCredentialExportTimeout = 12 * time.Second
	balanceQueryConcurrency        = 6
	balanceQueryTimeout            = 20 * time.Second
)

type accountBalancesInput struct {
	AccountIDs []string `json:"account_ids"`
}

type accountBalanceWork struct {
	ID                         string
	SiteID                     string
	SiteName                   string
	SiteBaseURL                string
	SiteAPIKeyCiphertext       string
	RemoteID                   int64
	SourceType                 string
	SourceBaseURL              *string
	SourceCredentialCiphertext string
	SourceUserID               *string
}

type accountBalanceResult struct {
	AccountID string    `json:"account_id"`
	CheckedAt time.Time `json:"checked_at"`
	upstream.BalanceResult
}

func (a *App) accountBalancesHandler(w http.ResponseWriter, r *http.Request) error {
	var input accountBalancesInput
	if err := decodeJSON(r, &input); err != nil {
		return err
	}
	accountIDs, apiErr := normalizeBalanceAccountIDs(input.AccountIDs)
	if apiErr != nil {
		return apiErr
	}
	if len(accountIDs) == 0 {
		writeData(w, http.StatusOK, []accountBalanceResult{})
		return nil
	}

	identity := identityFrom(r)
	works, err := a.loadAccountBalanceWork(r.Context(), identity.ID, accountIDs)
	if err != nil {
		return err
	}
	if len(works) != len(accountIDs) {
		return &apiError{Status: http.StatusNotFound, Code: "NOT_FOUND", Message: "账号不存在或无权访问"}
	}

	credentials, preparationErrors := a.prepareUsageCredentials(r.Context(), identity.ID, works)
	checkedAt := time.Now().UTC()
	results := make([]accountBalanceResult, len(works))
	jobs := make(chan int)
	var workers sync.WaitGroup
	workerCount := min(balanceQueryConcurrency, len(works))
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for index := range jobs {
				work := works[index]
				queryCtx, cancel := context.WithTimeout(r.Context(), balanceQueryTimeout)
				balance := a.queryAccountBalance(queryCtx, work, credentials[work.ID], preparationErrors[work.ID])
				cancel()
				results[index] = accountBalanceResult{AccountID: work.ID, CheckedAt: checkedAt, BalanceResult: balance}
			}
		}()
	}
	for index := range works {
		jobs <- index
	}
	close(jobs)
	workers.Wait()

	writeData(w, http.StatusOK, results)
	return nil
}

func normalizeBalanceAccountIDs(raw []string) ([]string, *apiError) {
	if len(raw) > maxBalanceAccountIDs {
		return nil, &apiError{Status: http.StatusBadRequest, Code: "TOO_MANY_ACCOUNTS", Message: "单次最多查询 200 个账号余额"}
	}
	result := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, value := range raw {
		parsed, err := uuid.Parse(strings.TrimSpace(value))
		if err != nil {
			return nil, &apiError{Status: http.StatusBadRequest, Code: "INVALID_ACCOUNT_ID", Message: "账号 ID 无效"}
		}
		accountID := parsed.String()
		if _, duplicate := seen[accountID]; duplicate {
			continue
		}
		seen[accountID] = struct{}{}
		result = append(result, accountID)
	}
	return result, nil
}

func (a *App) loadAccountBalanceWork(ctx context.Context, ownerID string, accountIDs []string) ([]accountBalanceWork, error) {
	rows, err := a.db.Query(ctx, `
		SELECT a.id::text,a.site_id::text,s.name,s.base_url,s.api_key_ciphertext,a.remote_id,a.source_type,a.source_base_url,a.source_credential_ciphertext,a.source_user_id
		FROM upstream_accounts a JOIN sites s ON s.id=a.site_id
		WHERE s.owner_id=$1 AND a.deleted_at IS NULL
		  AND a.id=ANY(string_to_array($2, ',')::uuid[])`, ownerID, strings.Join(accountIDs, ","))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := make(map[string]accountBalanceWork, len(accountIDs))
	for rows.Next() {
		var work accountBalanceWork
		var sourceCredential *string
		if err := rows.Scan(
			&work.ID, &work.SiteID, &work.SiteName, &work.SiteBaseURL, &work.SiteAPIKeyCiphertext, &work.RemoteID,
			&work.SourceType, &work.SourceBaseURL, &sourceCredential, &work.SourceUserID,
		); err != nil {
			return nil, err
		}
		if sourceCredential != nil {
			work.SourceCredentialCiphertext = *sourceCredential
		}
		byID[work.ID] = work
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ordered := make([]accountBalanceWork, 0, len(accountIDs))
	for _, accountID := range accountIDs {
		if work, ok := byID[accountID]; ok {
			ordered = append(ordered, work)
		}
	}
	return ordered, nil
}

func (a *App) prepareUsageCredentials(ctx context.Context, ownerID string, works []accountBalanceWork) (map[string]upstream.AccountUsageCredential, map[string]error) {
	type siteBatch struct {
		site  SiteSecret
		works []accountBalanceWork
	}
	batches := make(map[string]*siteBatch)
	for _, work := range works {
		if work.SourceType == "newapi" {
			continue
		}
		batch := batches[work.SiteID]
		if batch == nil {
			batch = &siteBatch{site: SiteSecret{
				ID: work.SiteID, OwnerID: ownerID, Name: work.SiteName, BaseURL: work.SiteBaseURL,
				APIKeyCiphertext: work.SiteAPIKeyCiphertext, Enabled: true,
			}}
			batches[work.SiteID] = batch
		}
		batch.works = append(batch.works, work)
	}

	credentials := make(map[string]upstream.AccountUsageCredential, len(works))
	preparationErrors := make(map[string]error)
	if len(batches) == 0 {
		return credentials, preparationErrors
	}
	jobs := make(chan *siteBatch)
	var workers sync.WaitGroup
	var resultMutex sync.Mutex
	workerCount := min(balanceCredentialConcurrency, len(batches))
	workers.Add(workerCount)
	for range workerCount {
		go func() {
			defer workers.Done()
			for batch := range jobs {
				client, err := a.sub2Client(batch.site)
				if err != nil {
					resultMutex.Lock()
					for _, work := range batch.works {
						preparationErrors[work.ID] = err
					}
					resultMutex.Unlock()
					continue
				}
				remoteIDs := make([]int64, 0, len(batch.works))
				for _, work := range batch.works {
					remoteIDs = append(remoteIDs, work.RemoteID)
				}
				exportCtx, cancel := context.WithTimeout(ctx, balanceCredentialExportTimeout)
				exported, exportErr := client.AccountUsageCredentials(exportCtx, remoteIDs)
				cancel()
				resultMutex.Lock()
				if exportErr != nil {
					for _, work := range batch.works {
						preparationErrors[work.ID] = exportErr
					}
				} else {
					for _, work := range batch.works {
						if credential, ok := exported[work.RemoteID]; ok {
							credentials[work.ID] = credential
						}
					}
				}
				resultMutex.Unlock()
			}
		}()
	}
	for _, batch := range batches {
		jobs <- batch
	}
	close(jobs)
	workers.Wait()
	return credentials, preparationErrors
}

func (a *App) queryAccountBalance(ctx context.Context, work accountBalanceWork, usageCredential upstream.AccountUsageCredential, preparationErr error) upstream.BalanceResult {
	if work.SourceType == "newapi" {
		if work.SourceBaseURL == nil || work.SourceCredentialCiphertext == "" {
			return upstream.BalanceResult{Status: "unsupported", Provider: "newapi", Message: "请先配置 NewAPI 源站地址和凭据"}
		}
		credential, err := a.cipher.Decrypt(work.SourceCredentialCiphertext, "account:"+work.ID)
		if err != nil {
			return balanceFailure(err, "newapi")
		}
		userID := ""
		if work.SourceUserID != nil {
			userID = *work.SourceUserID
		}
		client, err := upstream.NewNewAPIClient(*work.SourceBaseURL, credential, userID, a.httpClient)
		if err != nil {
			return balanceFailure(err, "newapi")
		}
		balance, err := client.Balance(ctx)
		if err != nil {
			return balanceFailure(err, "newapi")
		}
		return balance
	}

	if preparationErr != nil {
		return balanceFailure(preparationErr, "usage")
	}
	if usageCredential.BaseURL == "" || usageCredential.APIKey == "" {
		return upstream.BalanceResult{Status: "unsupported", Provider: "usage", Message: "账号凭据中缺少 base_url 或 api_key"}
	}
	balance, err := upstream.QueryUsageBalance(ctx, usageCredential.BaseURL, usageCredential.APIKey, a.httpClient)
	if err != nil {
		return balanceFailure(err, "usage")
	}
	return balance
}

func balanceFailure(err error, provider string) upstream.BalanceResult {
	status := "error"
	var httpErr *upstream.HTTPError
	if upstream.IsNewAPIAuthenticationError(err) || (errors.As(err, &httpErr) && (httpErr.Status == http.StatusUnauthorized || httpErr.Status == http.StatusForbidden)) {
		status = "invalid"
	}
	message := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, err.Error())), " ")
	runes := []rune(message)
	if len(runes) > 240 {
		message = string(runes[:240])
	}
	return upstream.BalanceResult{Status: status, Provider: provider, Message: message}
}
