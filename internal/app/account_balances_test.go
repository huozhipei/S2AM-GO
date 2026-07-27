package app

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
)

func TestNormalizeBalanceAccountIDs(t *testing.T) {
	first := uuid.NewString()
	second := uuid.NewString()
	ids, apiErr := normalizeBalanceAccountIDs([]string{" " + first + " ", second, first})
	if apiErr != nil {
		t.Fatalf("normalizeBalanceAccountIDs: %v", apiErr)
	}
	if len(ids) != 2 || ids[0] != first || ids[1] != second {
		t.Fatalf("ids = %#v", ids)
	}

	if _, apiErr := normalizeBalanceAccountIDs([]string{"invalid"}); apiErr == nil || apiErr.Code != "INVALID_ACCOUNT_ID" {
		t.Fatalf("invalid ID error = %#v", apiErr)
	}

	tooMany := make([]string, maxBalanceAccountIDs+1)
	for index := range tooMany {
		tooMany[index] = fmt.Sprintf("00000000-0000-0000-0000-%012d", index+1)
	}
	if _, apiErr := normalizeBalanceAccountIDs(tooMany); apiErr == nil || apiErr.Code != "TOO_MANY_ACCOUNTS" {
		t.Fatalf("too many error = %#v", apiErr)
	}
}
