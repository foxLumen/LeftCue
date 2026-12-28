package collect

import "testing"

func TestNormalizeAgent(t *testing.T) {
	for _, tc := range []struct{ agent, source, product, wantSource string }{
		{"Antigravity", "", "Antigravity", "Antigravity"},
		{"Antigravity CLI", "", "Antigravity", "Antigravity CLI"},
		{"Antigravity", "Antigravity CLI", "Antigravity", "Antigravity CLI"},
		{"Gemini CLI", "", "Gemini", "Gemini CLI"},
		{"Gemini", "", "Gemini", ""},
		{"Pi", "", "Pi", ""},
		{"Other CLI", "", "Other CLI", ""},
	} {
		e := Event{Agent: tc.agent, SourceAgent: tc.source, Caller: "Orca", Bridge: "cursor-agent", Provider: "未识别"}
		want := e
		want.Agent, want.SourceAgent = tc.product, tc.wantSource
		for range 2 {
			e.NormalizeAgent()
			if e != want || ProductAgent(tc.agent) != tc.product {
				t.Errorf("NormalizeAgent(%q, %q) = %+v, want %+v", tc.agent, tc.source, e, want)
				break
			}
		}
	}
}
