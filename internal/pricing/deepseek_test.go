package pricing

import (
	"slices"
	"strings"
	"testing"
)

const deepSeekSample = `# 模型费用
| 模型 | 模型 | 模型 | deepseek-v9-pro | deepseek-flash(1) |
|---|---|---|---|---|
| 模型版本 | 模型版本 | 模型版本 | X | Y |
| 价格(2) | 百万 tokens 输出 | 高峰时段 | 60元 | 12元 |
| 价格(2) | 百万tokens输入 / （缓存命中） | 空闲时段 | 0.5元 | 0.1元 |
| 价格(2) | 百万tokens输入 / （缓存未命中） | 空闲时段 | 10元 | 1元 |
| 价格(2) | 百万tokens输出 | 空闲时段 | 30元 | 6元 |
| 价格(2) | 百万tokens输入 / （缓存命中） | 高峰时段 | 1元 | 0.2元 |
| 价格(2) | 百万tokens输入 / （缓存未命中） | 高峰时段 | 20元 | 2元 |

北京时间周一至周五（不含中国法定节假日）9:00 - 12:00、14:00 - 18:00 为高峰时段

## 语音
| 模型 | 单价 |
|---|---|
| voice | 10元 |
`

func TestDeepSeekTextTariffs(t *testing.T) {
	flash := Rule{Model: "deepseek-flash", Tier: "standard", Currency: "CNY", Base: Rates{Input: 1, Read: .1, Output: 6}, Peak: Rates{Input: 2, Read: .2, Output: 12}}
	pro := Rule{Model: "deepseek-v9-pro", Tier: "standard", Currency: "CNY", Base: Rates{Input: 10, Read: .5, Output: 30}, Peak: Rates{Input: 20, Read: 1, Output: 60}}
	data := strings.ReplaceAll(deepSeekSample, "\n", "\r\n")
	got, err := ParseDeepSeek([]byte(data))
	if err != nil || !slices.Equal(got, []Rule{flash, pro}) {
		t.Fatalf("%v %v", got, err)
	}
	aliasNote := "(1) 使用 `deepseek-flash`。旧模型名 `deepseek-v4-flash`、`deepseek-v4-flash-vision-exp` 仍可调用，按 Flash 价格计费。\n"
	got, err = ParseDeepSeek([]byte(strings.Replace(data, "## 语音", aliasNote+"## 语音", 1)))
	if err != nil || len(got) != 4 {
		t.Fatalf("alias %v %v", got, err)
	}
	for _, id := range []string{"deepseek-v4-flash", "deepseek-v4-flash-vision-exp"} {
		flash.Model = id
		if !slices.Contains(got, flash) {
			t.Errorf("missing alias %+v", flash)
		}
	}
}

func TestDeepSeekRejectsInconsistentPrices(t *testing.T) {
	for _, pair := range [][2]string{
		{"9:00 - 12:00", "8:00 - 12:00"}, {"10元", "10美元"}, {"60元", "0元"}, {"0.5元", "Inf元"}, {"0.1元", "-1元"},
		{"高峰时段", "空闲时段"}, {"百万 tokens 输出", "千tokens输出"},
		{"deepseek-v9-pro", "deepseek-flash"}, {" | 20元", ""}, {"缓存未命中", "缓存命中"},
		{"| 价格(2)", "\n## 其他价格\n| 价格(2)"},
	} {
		if got, err := ParseDeepSeek([]byte(strings.Replace(deepSeekSample, pair[0], pair[1], 1))); err == nil || got != nil {
			t.Errorf("accepted %q -> %q", pair[0], pair[1])
		}
	}
	for _, body := range []string{"", "maintenance", deepSeekSample + deepSeekSample} {
		if _, err := ParseDeepSeek([]byte(body)); err == nil {
			t.Error("expected rejected table")
		}
	}
}
