package local

import (
	"context"
	"database/sql"
	"errors"

	"leftcue/internal/collect"
)

// Confirm only an exact receipt shared by all copies. In particular a later
// archive cannot make a conflicting route disappear behind the first rowid.
const sameGeminiReceipt = `(e.session,e.ts,e.model,e.input,e.cached,e.output,e.unsplit)`
const geminiEligible = `e.source_agent='Gemini CLI' AND e.provider='未识别' AND e.session<>''
 AND e.input+e.output+e.unsplit>0 AND NOT EXISTS (
  SELECT 1 FROM events d WHERE d.id=e.id AND
   (d.agent<>e.agent OR d.source_agent<>e.source_agent OR d.provider<>e.provider OR
    (d.session,d.ts,d.model,d.input,d.cached,d.output,d.unsplit)<>` + sameGeminiReceipt + `)
 )`

const confirmedGemini = `EXISTS (
  SELECT 1 FROM gemini_provider_evidence g
  WHERE g.id=e.id AND g.confirmed=1 AND
   (g.session,g.ts,g.model,g.input,g.cached,g.output,g.unsplit)=` + sameGeminiReceipt + `
   AND ` + geminiEligible + `
 )`

// Keep the original receipts for deduplication. Reporting and recent activity
// share the same rule, including the Cursor/Grok subscription boundary.
const cursorBillingRoute = `(e.agent IN ('Cursor','Grok Bot') OR e.bridge='cursor-agent')`

const effectiveProviderSQL = `CASE
 WHEN e.source_agent='Gemini CLI' AND e.provider='未识别' AND (` + confirmedGemini + ` OR ` + confirmedGeminiQuestion + `) THEN 'Gemini API'
 WHEN e.provider='未识别' AND ` + cursorBillingRoute + ` AND cs.cutoff IS NOT NULL
 THEN CASE WHEN e.ts<cs.cutoff THEN 'Cursor 订阅' ELSE 'Grok 订阅' END
 ELSE e.provider END`

// Never let a manual fallback hide a new, unsupported or conflicting marker.
// Persist only the fact that evidence exists, without any authentication data.
func noteGeminiMarkers(ctx context.Context, tx *sql.Tx, events []collect.Event) error {
	for _, e := range events {
		if !e.GeminiBillingMarked || e.SourceAgent != "Gemini CLI" || e.Input+e.Output+e.Unsplit <= 0 {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO gemini_provider_evidence(id,confirmed)
			VALUES(?,0) ON CONFLICT(id) DO UPDATE SET confirmed=0 WHERE confirmed=1`, e.ID); err != nil {
			return err
		}
	}
	return nil
}

// ConfirmGeminiAPI registers externally verified, unmarked CLI requests as
// one atomic batch. An already confirmed, unchanged request is a no-op.
func (s *Store) ConfirmGeminiAPI(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return errors.New("请提供已核实的 Gemini CLI 用量记录标识")
	}
	tx, changes, err := s.beginUsage(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO gemini_provider_evidence
			(id,confirmed,session,ts,model,input,cached,output,unsplit)
			SELECT id,1,session,ts,model,input,cached,output,unsplit FROM events e
			WHERE e.id=? AND `+geminiEligible+` LIMIT 1`, id); err != nil {
			return err
		}
		var ok bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM events e
			WHERE e.id=? AND e.provider='未识别' AND `+confirmedGemini+`)`, id).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return errors.New("无法唯一匹配无计费标记的 Gemini CLI 用量，本批未保存")
		}
	}
	return commitUsage(ctx, tx, changes)
}
