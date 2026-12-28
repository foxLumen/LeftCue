package local

import (
	"net/http/httptest"
	"testing"
)

// Synthetic data only. Compare a new aggregation against repeated page loads
// with the same 200,000 events. Both cases include HTTP JSON serialization.
func BenchmarkDashboardUsage(b *testing.B) {
	s, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	if _, err := s.db.Exec(`WITH RECURSIVE seq(i) AS (
		VALUES(1) UNION ALL SELECT i+1 FROM seq WHERE i<200000
	) INSERT INTO events(file,id,ts,agent,provider,model,dir,dir_id,input,cached,output,unsplit,session,effort,fast,users,replies) SELECT 'sample',i,?+(i/50)*3600,'Pi','API','model','demo','stable',
		30,10,4,0,'','',NULL,0,0 FROM seq`, historyStart().Unix()); err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequest("GET", grokTestOrigin+"/api/state", nil)
	for _, mode := range []string{"cold", "warm"} {
		b.Run(mode, func(b *testing.B) {
			if _, err := s.usage(b.Context()); err != nil {
				b.Fatal(err)
			}
			for b.Loop() {
				if mode == "cold" {
					s.rollup.Store(nil)
				}
				w := httptest.NewRecorder()
				s.snapshot(w, req)
				if w.Code != 200 {
					b.Fatal(w.Code)
				}
			}
		})
	}
}
