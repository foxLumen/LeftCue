package local

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"leftcue/internal/collect"
)

// Keep the UI and subscription verifier on the same freshness rule.
// Aliases a and p refer to account_snapshots and current_polls.
const snapshotFailedSQL = `p.failures>0 AND (
	  a.source!='agy' OR a.ts<=max(
	    COALESCE((SELECT checked FROM quota_polls WHERE source=a.source),0),
	    COALESCE((SELECT checked FROM account_polls WHERE source=a.source AND id=a.id),0)
	  )
	)`

type subscriberDB interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Only use the currently active, fresh automatic snapshot. Manual account
// settings and the request body never supply an email to the reader.
func (s *Store) activeSubscriber(ctx context.Context, db subscriberDB, source, id string, now int64) (collect.Quota, error) {
	return s.subscriber(ctx, db, source, id, now, false)
}

func (s *Store) subscriber(ctx context.Context, db subscriberDB, source, id string, now int64, boundPlay bool) (collect.Quota, error) {
	var payload []byte
	var at int64
	err := db.QueryRowContext(ctx, `SELECT a.payload,a.ts FROM account_snapshots a
 JOIN active_accounts USING(source,id)
 JOIN current_polls p ON p.source=a.source AND p.id=a.id AND (p.active_id=a.id OR a.source='cursor')
 WHERE a.source=? AND a.id=? AND NOT (`+snapshotFailedSQL+`)`, source, id).Scan(&payload, &at)
	if err != nil {
		return collect.Quota{}, err
	}
	var v collect.Quota
	if s.decodeQuota(payload, &v) != nil || v.ID != id || v.Source != source ||
		!(source == "agy" && v.Provider == "Google" || source == "codex" && v.Provider == "ChatGPT" || source == "cursor" && v.Provider == "Cursor") ||
		v.Unidentified || v.Inactive || v.Stale || v.Failed || slices.Contains(v.Previous, "email") || v.Email == "" || !collect.ValidEmail(v.Email) ||
		v.At != at || at <= 0 || at > now ||
		now-at >= int64(2*quotaInterval/time.Second) && !(boundPlay && source == "agy") {
		return collect.Quota{}, errors.New("当前账号信息不可用")
	}
	return v, nil
}
