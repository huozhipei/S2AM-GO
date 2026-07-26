package auditlog

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultDirectory = "./logs"
	filePrefix       = "audit-"
	fileSuffix       = ".jsonl"
	maxRecordBytes   = 16 << 20
)

// Record is the durable representation of an audit event. OwnerID is kept in
// the file even though it is not returned by the HTTP API; it is the boundary
// used to enforce tenant isolation when records are read back.
type Record struct {
	ID          string         `json:"id"`
	OwnerID     string         `json:"owner_id"`
	ActorUserID string         `json:"actor_user_id,omitempty"`
	SiteID      string         `json:"site_id,omitempty"`
	AccountID   string         `json:"account_id,omitempty"`
	SiteName    string         `json:"site_name,omitempty"`
	AccountName string         `json:"account_name,omitempty"`
	Action      string         `json:"action"`
	Outcome     string         `json:"outcome"`
	Detail      map[string]any `json:"detail,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
}

type Page struct {
	Items       []Record `json:"items"`
	Page        int      `json:"page"`
	PageSize    int      `json:"page_size"`
	Total       int      `json:"total"`
	TotalPages  int      `json:"total_pages"`
	HasPrevious bool     `json:"has_previous"`
	HasNext     bool     `json:"has_next"`
}

type Store struct {
	directory string
	mu        sync.RWMutex
}

func New(directory string) (*Store, error) {
	directory = strings.TrimSpace(directory)
	if directory == "" {
		directory = defaultDirectory
	}
	directory = filepath.Clean(directory)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("create audit log directory: %w", err)
	}
	info, err := os.Stat(directory)
	if err != nil {
		return nil, fmt.Errorf("stat audit log directory: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("audit log path is not a directory: %s", directory)
	}
	return &Store{directory: directory}, nil
}

func (s *Store) Directory() string {
	if s == nil {
		return ""
	}
	return s.directory
}

func (s *Store) Append(record Record) error {
	if s == nil {
		return errors.New("audit log store is nil")
	}
	if record.CreatedAt.IsZero() {
		record.CreatedAt = time.Now().UTC()
	} else {
		record.CreatedAt = record.CreatedAt.UTC()
	}
	if err := validateRecord(record); err != nil {
		return err
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode audit event: %w", err)
	}
	if len(encoded) > maxRecordBytes {
		return fmt.Errorf("audit event exceeds %d byte limit", maxRecordBytes)
	}
	encoded = append(encoded, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()
	path := filepath.Join(s.directory, filePrefix+record.CreatedAt.Format("2006-01-02")+fileSuffix)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open audit log file: %w", err)
	}
	_, writeErr := file.Write(encoded)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write audit log event: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close audit log file: %w", closeErr)
	}
	return nil
}

func (s *Store) List(ownerID string, page, pageSize int) (Page, error) {
	if s == nil {
		return Page{}, errors.New("audit log store is nil")
	}
	ownerID = strings.TrimSpace(ownerID)
	if ownerID == "" {
		return Page{}, errors.New("audit log owner ID is required")
	}
	if page < 1 {
		return Page{}, errors.New("audit log page must be positive")
	}
	if pageSize < 1 {
		return Page{}, errors.New("audit log page size must be positive")
	}

	s.mu.RLock()
	records, err := s.readRecordsLocked(ownerID)
	s.mu.RUnlock()
	if err != nil {
		return Page{}, err
	}
	total := len(records)
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	start := (page - 1) * pageSize
	items := make([]Record, 0)
	if start < total {
		end := start + pageSize
		if end > total {
			end = total
		}
		items = append(items, records[start:end]...)
	}
	return Page{
		Items:       items,
		Page:        page,
		PageSize:    pageSize,
		Total:       total,
		TotalPages:  totalPages,
		HasPrevious: page > 1 && totalPages > 0,
		HasNext:     totalPages > 0 && page < totalPages,
	}, nil
}

// IDs returns the IDs already present in the log. It is used by the one-time
// PostgreSQL migration to make a retry after a process interruption idempotent.
func (s *Store) IDs() (map[string]struct{}, error) {
	if s == nil {
		return nil, errors.New("audit log store is nil")
	}
	s.mu.RLock()
	records, err := s.readRecordsLocked("")
	s.mu.RUnlock()
	if err != nil {
		return nil, err
	}
	ids := make(map[string]struct{}, len(records))
	for _, record := range records {
		ids[record.ID] = struct{}{}
	}
	return ids, nil
}

func (s *Store) readRecordsLocked(ownerID string) ([]Record, error) {
	entries, err := os.ReadDir(s.directory)
	if err != nil {
		return nil, fmt.Errorf("list audit log files: %w", err)
	}
	paths := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, filePrefix) && strings.HasSuffix(name, fileSuffix) {
			paths = append(paths, filepath.Join(s.directory, name))
		}
	}
	sort.Sort(sort.Reverse(sort.StringSlice(paths)))

	records := make([]Record, 0)
	seen := make(map[string]struct{})
	for _, path := range paths {
		file, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("open audit log file for reading: %w", err)
		}
		info, err := file.Stat()
		if err != nil {
			file.Close()
			return nil, fmt.Errorf("stat audit log file: %w", err)
		}
		endsWithNewline := true
		if info.Size() > 0 {
			lastByte := []byte{0}
			if _, err := file.ReadAt(lastByte, info.Size()-1); err != nil {
				file.Close()
				return nil, fmt.Errorf("inspect audit log file ending: %w", err)
			}
			endsWithNewline = lastByte[0] == '\n'
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(make([]byte, 64<<10), maxRecordBytes+1)
		var pending []byte
		pendingLine := 0
		lineNumber := 0
		appendLine := func(raw []byte, number int, allowTorn bool) error {
			line := strings.TrimSpace(string(raw))
			if line == "" {
				return nil
			}
			var record Record
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				if allowTorn {
					return nil
				}
				return fmt.Errorf("decode audit log file %s line %d: %w", filepath.Base(path), number, err)
			}
			if record.ID == "" || record.OwnerID == "" {
				return fmt.Errorf("audit log file %s line %d is missing id or owner_id", filepath.Base(path), number)
			}
			if err := validateRecord(record); err != nil {
				return fmt.Errorf("audit log file %s line %d is invalid: %w", filepath.Base(path), number, err)
			}
			if ownerID != "" && record.OwnerID != ownerID {
				return nil
			}
			if _, duplicate := seen[record.ID]; duplicate {
				return nil
			}
			seen[record.ID] = struct{}{}
			records = append(records, record)
			return nil
		}
		for scanner.Scan() {
			lineNumber++
			if pending != nil {
				if err := appendLine(pending, pendingLine, false); err != nil {
					file.Close()
					return nil, err
				}
			}
			pending = append(pending[:0], scanner.Bytes()...)
			pendingLine = lineNumber
		}
		scanErr := scanner.Err()
		if scanErr == nil && pending != nil {
			scanErr = appendLine(pending, pendingLine, !endsWithNewline)
		}
		closeErr := file.Close()
		if scanErr != nil {
			return nil, fmt.Errorf("read audit log file: %w", scanErr)
		}
		if closeErr != nil {
			return nil, fmt.Errorf("close audit log file: %w", closeErr)
		}
	}
	sort.SliceStable(records, func(i, j int) bool {
		if records[i].CreatedAt.Equal(records[j].CreatedAt) {
			return records[i].ID > records[j].ID
		}
		return records[i].CreatedAt.After(records[j].CreatedAt)
	})
	return records, nil
}

func validateRecord(record Record) error {
	if strings.TrimSpace(record.ID) == "" {
		return errors.New("audit event ID is required")
	}
	if strings.TrimSpace(record.OwnerID) == "" {
		return errors.New("audit event owner ID is required")
	}
	if strings.TrimSpace(record.Action) == "" {
		return errors.New("audit event action is required")
	}
	if strings.TrimSpace(record.Outcome) == "" {
		return errors.New("audit event outcome is required")
	}
	if record.Outcome != "success" && record.Outcome != "failed" && record.Outcome != "skipped" {
		return errors.New("audit event outcome is invalid")
	}
	if record.CreatedAt.IsZero() {
		return errors.New("audit event creation time is required")
	}
	return nil
}
