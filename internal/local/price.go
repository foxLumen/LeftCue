package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"strings"

	"leftcue/internal/pricing"
)

// Only changes in parsed terms create rows. Poll progress and currency fixes
// are independent of the number of models and the number of requests.
const priceSchema = `
CREATE TABLE IF NOT EXISTS model_prices (
 source TEXT NOT NULL, model TEXT NOT NULL, tier TEXT NOT NULL,
 effective INTEGER NOT NULL, observed INTEGER NOT NULL, terms TEXT NOT NULL,
 PRIMARY KEY(source,model,tier,effective)
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS price_poll (
 source TEXT PRIMARY KEY, checked INTEGER NOT NULL
) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS exchange_rates (
 first_day INTEGER PRIMARY KEY, rates BLOB NOT NULL
);
`

func validRates(r pricing.Rates) bool {
	for _, v := range []float64{r.Input, r.Output, r.Read, r.Write} {
		if v < 0 || v > 1e6 || math.IsNaN(v) {
			return false
		}
	}
	return r.Input > 0 && r.Output > 0
}

func validPrice(r pricing.Rule) bool {
	return r.Model != "" && len(r.Model) <= 128 && !strings.ContainsAny(r.Model, " \t\r\n") &&
		(r.Currency == "USD" || r.Currency == "CNY") && (r.Tier == "standard" || r.Tier == "fast" || r.Tier == "priority") &&
		validRates(r.Base) && r.LongAt >= 0 && (r.Long == (pricing.Rates{}) || r.LongAt > 0 && validRates(r.Long)) &&
		(r.Peak == (pricing.Rates{}) || validRates(r.Peak))
}

// applyPrice treats an undated price as observed now. An earlier effective
// timestamp is used only when the announcement and its time zone were verified.
// A feed that omits an old model cannot delete that model's last known rate.
func (s *Store) applyPrice(ctx context.Context, source string, observed, effective int64, rules []pricing.Rule) (bool, error) {
	if effective <= 0 || observed < effective || len(rules) == 0 || len(rules) > 2000 {
		return false, errors.New("价格时间或行数无效")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	seen := map[[2]string]bool{}
	earliest := int64(math.MaxInt64)
	var before int64
	for _, r := range rules {
		k := [2]string{r.Model, r.Tier}
		if !validPrice(r) || seen[k] {
			return false, errors.New("模型价格缺失或重复")
		}
		seen[k] = true
		var since int64
		var prior string
		err = tx.QueryRowContext(ctx, `SELECT effective,terms FROM model_prices WHERE source=? AND model=? AND tier=? ORDER BY effective DESC LIMIT 1`, source, r.Model, r.Tier).Scan(&since, &prior)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		terms, err := json.Marshal(r)
		if err != nil {
			return false, err
		}
		if string(terms) == prior {
			continue
		}
		if effective <= since {
			return false, errors.New("价格版本时间冲突")
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO model_prices VALUES(?,?,?,?,?,?)", source, r.Model, r.Tier, effective, observed, string(terms)); err != nil {
			return false, err
		}
		if since == 0 {
			earliest = 0
		} else {
			earliest = min(earliest, effective)
			var first int64
			if err := tx.QueryRowContext(ctx, "SELECT MIN(effective) FROM model_prices WHERE source=? AND model=? AND tier=?", source, r.Model, r.Tier).Scan(&first); err != nil {
				return false, err
			}
			before = max(before, first)
		}
	}
	// Only the unobserved interval before the first quote follows the
	// latest rate. Known intervals, including expired promotions, stay fixed.
	if before > 0 && earliest != 0 {
		if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO hourly_dirty SELECT bucket FROM hourly_rows CROSS JOIN hourly_state h WHERE bucket*3600+h.epoch<?`, before); err != nil {
			return false, err
		}
	}
	return s.finishPrice(ctx, tx, earliest)
}

func (s *Store) finishPrice(ctx context.Context, tx *sql.Tx, from int64) (bool, error) {
	if from == math.MaxInt64 {
		return false, nil
	}
	// Later versions affect at most the hours from their boundary onwards.
	// A new series may fill gaps in older events. Do not rescan any source.
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO hourly_dirty
 SELECT bucket FROM hourly_rows CROSS JOIN hourly_state h WHERE bucket >= (? - h.epoch)/3600`, from); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE usage_revision SET revision=revision+1"); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	s.priceRevision.Add(1)
	return true, nil
}

func loadPrices(ctx context.Context, db usageQuerier) (*pricing.Book, error) {
	book := pricing.NewBook()
	// Last published ECB reference on 2026-12-24. Used only until dated quotes arrive.
	book.FallbackFX = 7.1433 / 1.0695
	rows, err := db.QueryContext(ctx, `SELECT source,effective,terms FROM model_prices ORDER BY source,model,tier,effective`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var source string
		var at int64
		var data []byte
		if err := rows.Scan(&source, &at, &data); err != nil {
			return nil, err
		}
		var r pricing.Rule
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		book.Add(source, at, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	fixes, err := db.QueryContext(ctx, "SELECT first_day,rates FROM exchange_rates ORDER BY first_day")
	if err != nil {
		return nil, err
	}
	defer fixes.Close()
	for fixes.Next() {
		var day int
		var raw []byte
		if err := fixes.Scan(&day, &raw); err != nil {
			return nil, err
		}
		var rates fxYear
		if err := json.Unmarshal(raw, &rates); err != nil {
			return nil, err
		}
		for delta, rate := range rates {
			if rate > 0 {
				book.AddFX(day+delta, rate)
			}
		}
	}
	return book, fixes.Err()
}
