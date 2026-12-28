package pricing

import (
	"errors"
	"regexp"
	"strings"
)

var (
	qwenCell    = regexp.MustCompile(`<p>([^<]*)</p>`)
	errQwenRate = errors.New("invalid Bailian Beijing tariff")
)

// QwenPrice accepts only the expected model's Beijing table. Local inference
// has no cloud invoice. Use the implicit hit rate and short cache writes.
func QwenPrice(model string) func([]byte) ([]Rule, error) {
	return func(data []byte) ([]Rule, error) {
		doc := strings.ReplaceAll(string(data), "\r\n", "\n")
		_, block, ok := strings.Cut(doc, "\n## 模型价格")
		if !ok || !strings.HasPrefix(doc, "# "+model+"\n") {
			return nil, errQwenRate
		}
		block, _, _ = strings.Cut(block, "\n## ")
		const region = `<Tab title="华北2（北京）">`
		if strings.Count(block, region) != 1 {
			return nil, errQwenRate
		}
		_, block, _ = strings.Cut(block, region)
		block, _, ok = strings.Cut(block, "</Tab>")
		if !ok || strings.Count(block, "<tbody>") != 1 {
			return nil, errQwenRate
		}
		header, body, _ := strings.Cut(block, "<tbody>")
		body, _, ok = strings.Cut(body, "</tbody>")
		labels := qwenCell.FindAllStringSubmatch(header, -1)
		if !ok || len(labels) != 3 || labels[0][1] != "计费项" || labels[1][1] != "价格（元）" || labels[2][1] != "单位" {
			return nil, errQwenRate
		}
		var rates Rates
		for _, row := range strings.Split(body, "<tr>")[1:] {
			cells := qwenCell.FindAllStringSubmatch(row, -1)
			if len(cells) != 3 || cells[2][1] != "每百万tokens" {
				return nil, errQwenRate
			}
			var dst *float64
			switch cells[0][1] {
			case "输入":
				dst = &rates.Input
			case "输出":
				dst = &rates.Output
			case "输入（缓存命中）":
				dst = &rates.Read
			case "显式缓存创建", "显式缓存创建（5m）":
				dst = &rates.Write
			case "显式缓存创建（1h）", "显式缓存命中":
				continue
			default:
				return nil, errQwenRate
			}
			price := quoteAmount(cells[1][1], "", "")
			if price <= 0 || *dst != 0 {
				return nil, errQwenRate
			}
			*dst = price
		}
		if rates.Input == 0 || rates.Output == 0 || rates.Read == 0 || rates.Write == 0 {
			return nil, errQwenRate
		}
		return []Rule{{Model: model, Tier: "standard", Currency: "CNY", Base: rates}}, nil
	}
}
