package local

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"leftcue/internal/collect"
)

// Keep only explicit links from unmarked questions to the associated
// receipt. Its effective route is evaluated at read time just like billing.
const confirmedGeminiQuestion = `e.users>0 AND e.input+e.output+e.unsplit=0 AND EXISTS (
 SELECT 1 FROM gemini_questions q JOIN events r ON r.file=q.file AND r.id=q.receipt
 WHERE q.file=e.file AND q.id=e.id AND r.session=e.session AND r.model=e.model
 AND NOT EXISTS (SELECT 1 FROM gemini_questions d WHERE d.id=q.id AND d.receipt<>q.receipt)
 AND EXISTS (SELECT 1 FROM events e WHERE e.rowid=r.rowid AND ` + confirmedGemini + `)
)`

var geminiQuestionSchema = func() string {
	var sql strings.Builder
	sql.WriteString(`
CREATE TABLE IF NOT EXISTS gemini_questions(
 id TEXT NOT NULL, file TEXT NOT NULL, receipt TEXT NOT NULL,
 PRIMARY KEY(id,file)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS gemini_question_receipts ON gemini_questions(receipt);
CREATE TRIGGER IF NOT EXISTS gemini_question_delete AFTER DELETE ON events
 WHEN OLD.source_agent='Gemini CLI' AND OLD.users>0 BEGIN
 DELETE FROM gemini_questions WHERE file=OLD.file AND id=OLD.id;
END;
`)
	// A receipt can land hours after its question. Any copy can contradict
	// a manual confirmation, even when the first copy remains unchanged.
	for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
		ref := "NEW"
		if op == "DELETE" {
			ref = "OLD"
		}
		for _, table := range []string{"events", "gemini_provider_evidence", "gemini_questions"} {
			condition := "1"
			ids := "(SELECT id FROM gemini_questions WHERE receipt=" + ref + ".id)"
			switch table {
			case "events":
				condition = ref + ".source_agent='Gemini CLI' AND EXISTS (SELECT 1 FROM gemini_provider_evidence WHERE id=" + ref + ".id AND confirmed=1)"
			case "gemini_questions":
				ids = "(" + ref + ".id)"
			}
			fmt.Fprintf(&sql, `CREATE TRIGGER IF NOT EXISTS gemini_link_%s_%s AFTER %s ON %s
 WHEN %s AND EXISTS (SELECT 1 FROM hourly_state) BEGIN
 INSERT INTO hourly_dirty SELECT (e.ts-h.epoch)/3600 FROM hourly_state h CROSS JOIN events e
 WHERE e.ts>=h.epoch AND e.id IN %s ON CONFLICT DO NOTHING;
END;
`, table, op, op, table, condition, ids)
		}
	}
	return sql.String()
}()

func linkGeminiQuestion(ctx context.Context, tx *sql.Tx, key string, e collect.Event) error {
	if e.GeminiReceipt == "" {
		_, err := tx.ExecContext(ctx, "DELETE FROM gemini_questions WHERE file=? AND id=?", key, e.ID)
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO gemini_questions(id,file,receipt) VALUES(?,?,?)
 ON CONFLICT(id,file) DO UPDATE SET receipt=excluded.receipt WHERE receipt<>excluded.receipt`, e.ID, key, e.GeminiReceipt)
	return err
}
