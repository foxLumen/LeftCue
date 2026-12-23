package local

import (
	"encoding/json"
	"testing"
)

func TestManualSubscriptionDay(t *testing.T) {
	b := testBridge(t)
	a := Account{ID: "manual", Alias: "demo", Provider: "Google", Type: "subscription", Currency: "USD"}
	write := func(code int) {
		t.Helper()
		data, err := json.Marshal(Preferences{Accounts: []Account{a}})
		if err != nil {
			t.Fatal(err)
		}
		b.call("PUT", "/api/accounts", grokTestOrigin, string(data), code)
	}
	for _, day := range []string{"1999-12-31", "2100-01-01", "2027-02-29", "2028-02-30", "2028-2-9", "2028-02-29T00:00:00Z"} {
		a.UntilDay = day
		write(400)
	}
	a.UntilDay = "2028-02-29"
	a.Type = "api"
	write(400)
	a.Type, a.Until = "subscription", 1900000000
	write(400)
	a.Until, a.Renewal = 0, "auto"
	write(200)
	b.restart()
	var got struct{ Preferences Preferences }
	body := b.call("GET", "/api/quotas", grokTestOrigin, "", 200)
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	p := got.Preferences
	if p.Revision != 1 || len(p.Accounts) != 1 || p.Accounts[0].UntilDay != a.UntilDay || p.Accounts[0].Until != 0 {
		t.Fatal("manual subscription day did not survive restart", p)
	}
}

func TestDeepSeekOnlyOffersAPIAndKeepsLegacyRecords(t *testing.T) {
	b := testBridge(t)
	const legacy = `{"id":"existing","type":"subscription","provider":"DeepSeek","currency":"CNY"}`
	const wallet = `{"id":"wallet","type":"api","provider":"DeepSeek","currency":"CNY"}`
	b.call("PUT", "/api/accounts", grokTestOrigin, `{"accounts":[`+legacy+`]}`, 400)
	if _, err := b.store.db.Exec("UPDATE preferences SET payload=? WHERE id=1", "["+legacy+"]"); err != nil {
		t.Fatal(err)
	}
	b.call("PUT", "/api/accounts", grokTestOrigin, `{"accounts":[`+legacy+`,`+wallet+`]}`, 200)
	b.call("PUT", "/api/accounts", grokTestOrigin, `{"revision":1,"accounts":[`+wallet+`]}`, 200)
	b.call("PUT", "/api/accounts", grokTestOrigin, `{"revision":2,"accounts":[`+legacy+`]}`, 400)
}
