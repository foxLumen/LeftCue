package local

import (
	"mime"
	"net/http"
)

func (q *QuotaSync) walletCandidateAction(w http.ResponseWriter, r *http.Request) {
	if typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); typ != "application/json" {
		http.Error(w, "需要 JSON", 415)
		return
	}
	bind := r.URL.Path == "/api/bind-wallet-key"
	var id, token, version string
	fields := map[string]*string{"id": &id}
	if bind {
		fields["candidate"] = &token
		fields["grantVersion"] = &version
	}
	n := decodeStringFields(http.MaxBytesReader(w, r.Body, 1024), fields)
	if n < 1 || !accountID.MatchString(id) || bind && !choiceToken.MatchString(token) || version != "" && !choiceToken.MatchString(version) {
		http.Error(w, "请核对账号和候选项", 400)
		return
	}
	options := []walletCandidate{}
	reason := "unavailable"
	if q != nil && q.direct != nil && !q.store.Status().CacheOnly {
		p, err := q.store.preferences(r.Context())
		if err != nil {
			reply(w, nil, err)
			return
		}
		for _, a := range p.Accounts {
			if a.ID != id || !directEligible(a) || a.Wallet != nil && a.Wallet.BrowserKey != "" || q.direct.clients[directSource(a)] == nil {
				continue
			}
			d := q.direct
			d.mu.Lock()
			login := d.grants[id]
			items, err := d.walletKeyItems(directSource(a))
			d.mu.Unlock()
			// A freshly issued candidate can still be shown beside a stale
			// description of the key about to be replaced.
			if bind && version != login.status().GrantVersion {
				break
			}
			if login.active() && (!choiceReference(login.ref) || login.owner != walletOwner(a)) {
				break
			}
			var ref string
			options, ref = d.files.choices(a, token, login.ref, login.version)
			// A broken catalog must not block a file selection.
			if err == nil && ref == "" {
				for _, item := range items {
					current := item.ref == login.ref
					if item.adding || item.PendingDelete || item.InUse && !current {
						continue
					}
					choice := walletChoiceToken(d.keys.nonce, a, item.ref, login.version)
					options = append(options, walletCandidate{ID: choice, Source: "钥匙串", Mask: item.Mask, Alias: item.Alias, Saved: true, Current: current})
					if token == choice {
						ref = item.ref
					}
				}
			}
			if bind && ref != "" && ref != login.ref {
				reason = q.startSelectedDirect(a, "connect", ref, login.version)
			}
			break
		}
	}
	if !bind {
		reply(w, options, nil)
		return
	}
	reply(w, accountRefreshResult{Started: reason == "", Reason: reason}, nil)
}
