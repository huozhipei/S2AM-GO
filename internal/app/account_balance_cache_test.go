package app

import (
	"testing"
	"time"
)

func TestAccountBalanceCacheKeyReusesCanonicalURLWithinOwner(t *testing.T) {
	firstURL := "HTTPS://Usage.Example.com/v1/usage"
	secondURL := "https://usage.example.com/v1"
	first := accountBalanceWork{ID: "a", OwnerID: "owner-1", SiteID: "site-1", RemoteID: 1, SourceType: "sub2api", ObservedSourceBaseURL: &firstURL}
	second := accountBalanceWork{ID: "b", OwnerID: "owner-1", SiteID: "site-2", RemoteID: 2, SourceType: "sub2api", ObservedSourceBaseURL: &secondURL}
	otherOwner := second
	otherOwner.ID = "c"
	otherOwner.OwnerID = "owner-2"

	if accountBalanceCacheKey(first) != accountBalanceCacheKey(second) {
		t.Fatalf("same owner and URL must share a cache key: %q != %q", accountBalanceCacheKey(first), accountBalanceCacheKey(second))
	}
	if accountBalanceCacheKey(first) == accountBalanceCacheKey(otherOwner) {
		t.Fatal("different owners must not share balance snapshots")
	}
}

func TestDueAccountBalanceRefreshGroupsQueriesSharedURLOnce(t *testing.T) {
	now := time.Now().UTC()
	sharedURL := "https://usage.example/v1"
	otherURL := "https://other.example/v1"
	works := []accountBalanceWork{
		{ID: "a", OwnerID: "owner", SourceType: "sub2api", ObservedSourceBaseURL: &sharedURL},
		{ID: "b", OwnerID: "owner", SourceType: "sub2api", ObservedSourceBaseURL: &sharedURL},
		{ID: "c", OwnerID: "owner", SourceType: "sub2api", ObservedSourceBaseURL: &otherURL},
	}
	sharedKey := accountBalanceCacheKey(works[0])
	otherKey := accountBalanceCacheKey(works[2])
	snapshots := map[string]accountBalanceSnapshot{
		"a": {CacheKey: sharedKey, CheckedAt: now.Add(-time.Minute)},
		// b is intentionally missing, so the complete shared group is refreshed.
		"c": {CacheKey: otherKey, CheckedAt: now.Add(-time.Minute)},
	}

	groups := dueAccountBalanceRefreshGroups(works, snapshots, now)
	if len(groups) != 1 || groups[0].Key != sharedKey || len(groups[0].Works) != 2 {
		t.Fatalf("groups = %#v", groups)
	}

	snapshots["b"] = accountBalanceSnapshot{CacheKey: sharedKey, CheckedAt: now.Add(-time.Minute)}
	if groups := dueAccountBalanceRefreshGroups(works, snapshots, now); len(groups) != 0 {
		t.Fatalf("fresh groups = %#v", groups)
	}

	snapshots["a"] = accountBalanceSnapshot{CacheKey: sharedKey, CheckedAt: now.Add(-balanceSnapshotMaxAge)}
	if groups := dueAccountBalanceRefreshGroups(works, snapshots, now); len(groups) != 1 || groups[0].Key != sharedKey || len(groups[0].Works) != 2 {
		t.Fatalf("stale groups = %#v", groups)
	}
}

func TestAccountBalanceCacheKeyKeepsProvidersSeparate(t *testing.T) {
	sharedURL := "https://api.example/v1"
	usage := accountBalanceWork{ID: "a", OwnerID: "owner", SourceType: "sub2api", ObservedSourceBaseURL: &sharedURL}
	newAPI := accountBalanceWork{ID: "b", OwnerID: "owner", SourceType: "newapi", SourceBaseURL: &sharedURL}
	if accountBalanceCacheKey(usage) == accountBalanceCacheKey(newAPI) {
		t.Fatal("different balance protocols must not share a cache key")
	}
}
