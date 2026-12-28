package pricing

import (
	"strings"
	"testing"
)

func TestQwenReference(t *testing.T) {
	const model = "qwen4-35b-a3b"
	const row = "<tr><td><p>输入</p></td><td><p>0.4</p></td><td><p>每百万tokens</p></td></tr>"
	const doc = "# " + model + "\n\n## 模型价格\n<Tabs><Tab title=\"华北2（北京）\"><Table><thead><tr><th><p>计费项</p></th><th><p>价格（元）</p></th><th><p>单位</p></th></tr></thead><tbody>" + row +
		"<tr><td><p>输入（缓存命中）</p></td><td><p>0.02</p></td><td><p>每百万tokens</p></td></tr>" +
		"<tr><td><p>输出</p></td><td><p>2.4</p></td><td><p>每百万tokens</p></td></tr>" +
		"<tr><td><p>显式缓存创建（5m）</p></td><td><p>0.5</p></td><td><p>每百万tokens</p></td></tr></tbody></Table></Tab><Tab title=\"国际\">" + row + "</Tab></Tabs>"
	parse := QwenPrice(model)
	got, err := parse([]byte(doc))
	if err != nil || len(got) != 1 || got[0].Currency != "CNY" || got[0].Base != (Rates{Input: .4, Read: .02, Output: 2.4, Write: .5}) {
		t.Fatal(got, err)
	}
	for _, change := range [][2]string{{model, "qwen4-35b-a8b"}, {"华北2（北京）", "全球"}, {"每百万tokens", "每千tokens"}, {"价格（元）", "价格（美元）"}, {"0.02", "-"}, {row, row + row}, {"</tbody>", ""}} {
		if r, err := parse([]byte(strings.Replace(doc, change[0], change[1], 1))); err == nil || len(r) > 0 {
			t.Fatal(change, r)
		}
	}
	b := NewBook()
	b.Add("bailian/"+model, 1, got[0])
	b.AddFX(0, 7)
	for _, m := range []string{"Qwen4-35B-A3B", "Qwen4-35B-A8B", "Qwen4-35B", "qwen3.8-27b"} {
		var e Estimate
		b.Charge(&e, "DGX 本地", m, false, Request{100, 100000, 50000, 0, 10000})
		if m == "Qwen4-35B-A3B" {
			if e.PricedCNY != 1 || e.CostCNY != .045 || e.Inferred != 1 {
				t.Fatal(m, e)
			}
		} else if e != (Estimate{}) {
			t.Fatal(m, e)
		}
	}
}
