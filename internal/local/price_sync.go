package local

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"time"

	"leftcue/internal/pricing"
)

// Fixed public endpoints, independent of the user's accounts, models and history.
var priceSources = []struct {
	name, url string
	parse     func([]byte) ([]pricing.Rule, error)
}{
	{"openai", "https://developers.openai.com/api/docs/pricing.md", pricing.ParseOpenAI},
	{"gemini", "https://aistudio.google.com/docs/pricing.md", pricing.ParseGemini},
	{"grok", "https://docs.grok.com/developers/pricing.md", pricing.ParseGrok},
	{"deepseek", "https://api-docs.deepseek.com/zh-cn/quick_start/pricing.md", pricing.ParseDeepSeek},
	{"bigmodel", "https://docs.bigmodel.cn/cn/guide/start/pricing.md", pricing.ParseBigModel},
	{"zai", "https://docs.z.ai/guides/overview/pricing.md", pricing.ParseZai},
	{"anthropic", "https://platform.claude.com/docs/en/about-claude/pricing.md", pricing.ParseAnthropic},
	{"build", "https://docs.grok.com/build/agents-window/models-and-pricing.md", pricing.ParseBuild},
	{"bailian/qwen4-35b-a3b", "https://help.aliyun.com/zh/model-studio/qwen4-35b-a3b.md", pricing.QwenPrice("qwen4-35b-a3b")},
	{"bailian/qwen3.8-27b", "https://help.aliyun.com/zh/model-studio/qwen3-8-27b.md", pricing.QwenPrice("qwen3.8-27b")},
	{"ecb", "https://data-api.ecb.europa.eu/service/data/EXR/D.USD+CNY.EUR.SP00.A?startPeriod=2022-01-01&format=csvdata", nil},
}

func fetchPrice(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	const max = 2 << 20
	if resp.StatusCode != http.StatusOK || resp.ContentLength > max {
		return nil, errors.New("价格源不可用")
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if len(data) > max || len(data) == 0 || err != nil {
		return nil, errors.New("价格数据不完整")
	}
	return data, nil
}

func (s *Store) reserveCheck(ctx context.Context, source string, at int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO price_poll(source,checked) VALUES(?1,?2)
 ON CONFLICT(source) DO UPDATE SET checked=excluded.checked
 WHERE checked<=?2-86400 OR checked>?2+86400`, source, at)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n != 0, err
}

// RunPriceSync only runs with an explicit startup flag. Neither the timer nor
// an HTTP call holds a database transaction. A failed source leaves others live.
func (s *Store) RunPriceSync(ctx context.Context) {
	timer := time.NewTicker(15 * time.Minute)
	defer timer.Stop()
	for {
		if ctx.Err() != nil || s.Status().CacheOnly {
			return
		}
		changed := false
		for _, src := range priceSources {
			if ctx.Err() != nil {
				return
			}
			due, err := s.reserveCheck(ctx, src.name, time.Now().Unix())
			if err != nil || !due {
				continue
			}
			data, err := fetchPrice(ctx, src.url)
			var updated bool
			if err == nil && src.parse != nil {
				var rules []pricing.Rule
				rules, err = src.parse(data)
				if err == nil {
					observed := time.Now().Unix()
					updated, err = s.applyPrice(ctx, src.name, observed, observed, rules)
				}
			} else if err == nil {
				var rates map[int]float64
				rates, err = pricing.ParseFX(data)
				if err == nil {
					updated, err = s.applyFX(ctx, rates)
				}
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("%s 价格更新失败，保留原数据", src.name)
			}
			changed = changed || updated
		}
		if changed {
			s.updateHours(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

// A compact series per calendar year supports historical imports arriving
// after the daily sync. Keep only the CNY/USD cross-rate, not the two source
// series. Non-publication days stay empty. No daily database snapshots.
type fxYear [366]float64

func (s *Store) applyFX(ctx context.Context, rates map[int]float64) (bool, error) {
	if len(rates) == 0 {
		return false, errors.New("缺少汇率")
	}
	years := map[int]*fxYear{}
	for day, rate := range rates {
		if day <= 0 || rate <= 0 || rate > 100 || math.IsNaN(rate) {
			return false, errors.New("无效汇率")
		}
		first := day + 1 - time.Unix(int64(day)*86400, 0).UTC().YearDay()
		if years[first] == nil {
			years[first] = new(fxYear)
		}
		years[first][day-first] = rate
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	from := int64(math.MaxInt64)
	for first, incoming := range years {
		var data []byte
		var current fxYear
		err := tx.QueryRowContext(ctx, "SELECT rates FROM exchange_rates WHERE first_day=?", first).Scan(&data)
		if err == nil {
			if err = json.Unmarshal(data, &current); err != nil {
				return false, err
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		changed := false
		for offset, rate := range incoming {
			if rate == 0 || rate == current[offset] {
				continue
			}
			current[offset] = rate
			changed = true
			from = min(from, int64(first+offset)*86400)
		}
		if !changed {
			continue
		}
		data, err = json.Marshal(current)
		if err != nil {
			return false, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT OR REPLACE INTO exchange_rates(first_day,rates) VALUES(?,?)", first, data); err != nil {
			return false, err
		}
	}
	return s.finishPrice(ctx, tx, from)
}
