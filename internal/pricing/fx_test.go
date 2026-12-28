package pricing

import (
	"strings"
	"testing"
)

const fxCSV = `CURRENCY_DENOM,FREQ,EXR_TYPE,EXR_SUFFIX,OBS_VALUE,TIME_PERIOD,CURRENCY,TITLE_COMPL
EUR,D,SP00,A,6,2022-01-03,CNY,"daily, EUR"
EUR,D,SP00,A,7.5,2022-01-04,CNY,yuan
EUR,D,SP00,A,1.25,2022-01-04,USD,dollar
EUR,D,SP00,A,1.2,2022-01-03,USD,dollar
`

func TestFXCalendarPairs(t *testing.T) {
	m, err := ParseFX([]byte(fxCSV))
	if err != nil || len(m) != 2 || m[18995] != 5 || m[18996] != 6 {
		t.Fatalf("FX %v %v", m, err)
	}
}

func TestFXMalformed(t *testing.T) {
	for _, bad := range []string{"", strings.Split(fxCSV, "\n")[0], fxCSV + "wrong\n", fxCSV + "EUR,D,SP00,A,1.2,2022-01-03,USD,dollar\n",
		strings.Replace(fxCSV, "1.25", "NaN", 1), strings.Replace(fxCSV, "1.25", "0", 1), strings.Replace(fxCSV, "1.25", "-1", 1),
		strings.Replace(fxCSV, "2022-01-03", "2022-01-05", 1), strings.Replace(fxCSV, "2022-01-03", "2022-01-59", 1),
		strings.Replace(fxCSV, "EUR,D", "USD,D", 1), strings.Replace(fxCSV, "CNY", "JPY", 1), strings.Replace(fxCSV, "CURRENCY,", "TIME_PERIOD,", 1)} {
		if m, err := ParseFX([]byte(bad)); err == nil || len(m) != 0 {
			t.Fatalf("accepted %q", bad)
		}
	}
}
