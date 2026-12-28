package pricing

import (
	"bytes"
	"encoding/csv"
	"errors"
	"io"
	"math"
	"time"
)

// ParseFX joins the ECB's two daily EUR reference series by UTC calendar
// day. A malformed or incomplete download must not replace a valid rate.
func ParseFX(data []byte) (map[int]float64, error) {
	invalid := errors.New("invalid ECB daily rates")
	r := csv.NewReader(bytes.NewReader(data))
	r.ReuseRecord = true
	header, err := r.Read()
	if err != nil {
		return nil, invalid
	}
	col := map[string]int{}
	for i, name := range header {
		if _, ok := col[name]; ok || name == "" {
			return nil, invalid
		}
		col[name] = i
	}
	for _, name := range []string{"FREQ", "CURRENCY", "CURRENCY_DENOM", "EXR_TYPE", "EXR_SUFFIX", "TIME_PERIOD", "OBS_VALUE"} {
		if _, ok := col[name]; !ok {
			return nil, invalid
		}
	}
	usd, cny := map[int]float64{}, map[int]float64{}
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil || row[col["FREQ"]] != "D" || row[col["CURRENCY_DENOM"]] != "EUR" || row[col["EXR_TYPE"]] != "SP00" || row[col["EXR_SUFFIX"]] != "A" {
			return nil, invalid
		}
		currency := row[col["CURRENCY"]]
		if i, ok := col["UNIT_MULT"]; ok && row[i] != "0" {
			return nil, invalid
		}
		if i, ok := col["UNIT"]; ok && row[i] != currency {
			return nil, invalid
		}
		quotes := usd
		if currency == "CNY" {
			quotes = cny
		} else if currency != "USD" {
			return nil, invalid
		}
		date, err := time.Parse(time.DateOnly, row[col["TIME_PERIOD"]])
		day := int(date.Unix() / 86400)
		value := quoteAmount(row[col["OBS_VALUE"]], "", "")
		if err != nil || value <= 0 || quotes[day] != 0 {
			return nil, invalid
		}
		quotes[day] = value
	}
	if len(cny) == 0 || len(cny) != len(usd) {
		return nil, invalid
	}
	for day, yuan := range cny {
		if usd[day] == 0 {
			return nil, invalid
		}
		rate := yuan / usd[day]
		if rate <= 0 || math.IsInf(rate, 0) {
			return nil, invalid
		}
		cny[day] = rate
	}
	return cny, nil
}
