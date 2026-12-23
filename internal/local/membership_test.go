package local

import (
	"context"
	"leftcue/internal/collect"
	"testing"
	"time"
)

func memberFixture(name string, now time.Time) collect.Quota {
	return collect.Quota{
		ID: "agy-" + collect.Hash(name), Email: name + "@example.invalid",
		Provider: "Google", Source: "agy", At: now.Unix(),
		Limits: []collect.Limit{{Name: "weekly", Left: 50}},
	}
}

func saveMemberFixture(t *testing.T, s *Store, v collect.Quota) {
	t.Helper()
	if err := s.saveQuota(context.Background(), Poll{Source: v.Source, Checked: v.At}, &v); err != nil {
		t.Fatal(err)
	}
}

func memberSync(t *testing.T, ctx context.Context, s *Store, now *time.Time, reader QuotaReader) *QuotaSync {
	t.Helper()
	q, err := NewQuotaSync(ctx, s, []QuotaReader{reader})
	if err != nil {
		t.Fatal(err)
	}
	q.now = func() time.Time { return *now }
	return q
}
