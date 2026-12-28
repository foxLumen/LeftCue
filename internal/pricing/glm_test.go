package pricing

import (
	"slices"
	"strings"
	"testing"
)

const bigModelSample = `## 最新模型
| 模型名称 | 上下文 | 输入单价（元/百万 Tokens） | 输出单价（元/百万 Tokens） | 缓存存储（元/百万 Tokens/小时） | 缓存命中（元/百万 Tokens） | 输入模态 |
| - | - | - | - | - | - | - |
| GLM-9 | 1M | 12 | 32 | 限时免费 | 2 | 图片、文本 |
| GLM-8 | 1M | 12 | 32 | 限时免费 | 2 | 语音 |

### 文本模型
| 模型名称 | 上下文 | 输入单价（元/百万 Tokens） | 输出单价（元/百万 Tokens） | 缓存存储（元/百万 Tokens/小时） | 缓存命中（元/百万 Tokens） |
| - | - | - | - | - | - |
| GLM-9-FlashX | 2M | 0.8 | 2.8 | 限时免费 | 0.3 |
| GLM-8.1 | 输入长度 \[0, 32K) | 1 | 2 | 限时免费 | 1 |
| GLM-8.1 | 输入长度 ≥32K | 3 | 5 | 限时免费 | 1 |

> [accordion] 更多文本模型
>
> | 模型名称 | 上下文 | 输入单价（元/百万 Tokens） | 输出单价（元/百万 Tokens） | 缓存存储（元/百万 Tokens/小时） | 缓存命中（元/百万 Tokens） |
> | - | - | - | - | - | - |
> | GLM-8.3 | 输入 0~30000，输出 ≥0.2K | 4 | 12 | 限时免费 | 1 |
> | GLM-8.3 | 200K | 5 | 14 | 限时免费 | 1 |
> | GLM-Z1-Air | 12K | 1 | 4 | 限时免费 | 不支持 |
> | GLM-8-Flash | 12K | 免费 | 免费 | 限时免费 | 免费 |

### 视觉理解
| 模型名称 | 上下文 | 输入单价（元/百万 Tokens） | 输出单价（元/百万 Tokens） | 缓存存储（元/百万 Tokens/小时） | 缓存命中（元/百万 Tokens） |
| - | - | - | - | - | - |
| GLM-8-Vision | 2M | 0.8 | 2.8 | 限时免费 | 0.3 |
`

const zaiSample = `All prices are in USD.

### Latest Models
Prices per 1M tokens.
| Model | Input | Cached Input | Cached Input Storage | Output |
| :- | :- | :- | :- | :- |
| GLM-9 | \$2 | \$0.1 | Limited-time Free | \$4 |

### Text Models
Prices per 1M tokens.
| Model | Input | Cached Input | Cached Input Storage | Output |
| :- | :- | :- | :- | :- |
| GLM-8.1 | $3 | $0.5 | Limited-time Free | $6 |
| GLM-8-Free | Free | Free | Free | Free |

> ### Text Models
> Prices per 1M tokens.
> | Model | Input | Cached Input | Cached Input Storage | Output |
> | :- | :- | :- | :- | :- |
> | GLM-7-Air | $1 | - | - | $2 |
>
> ### Vision Models
> Prices per 1M tokens.
> | Model | Input | Cached Input | Cached Input Storage | Output |
> | :- | :- | :- | :- | :- |
> | GLM-9-Vision | $1 | $0.1 | Limited-time Free | $2 |
`

func TestGLMSeparateTextPrices(t *testing.T) {
	domestic, err := ParseBigModel([]byte(bigModelSample))
	if err != nil || !slices.Equal(domestic, []Rule{
		{Model: "glm-9", Tier: "standard", Currency: "CNY", Base: Rates{Input: 12, Read: 2, Output: 32}},
		{Model: "glm-9-flashx", Tier: "standard", Currency: "CNY", Base: Rates{Input: .8, Read: .3, Output: 2.8}},
		{Model: "glm-z1-air", Tier: "standard", Currency: "CNY", Base: Rates{Input: 1, Output: 4}},
	}) {
		t.Fatalf("domestic %v %v", domestic, err)
	}
	global, err := ParseZai([]byte(strings.ReplaceAll(zaiSample, "\n", "\r\n")))
	if err != nil || !slices.Equal(global, []Rule{
		{Model: "glm-7-air", Tier: "standard", Currency: "USD", Base: Rates{Input: 1, Output: 2}},
		{Model: "glm-8.1", Tier: "standard", Currency: "USD", Base: Rates{Input: 3, Read: .5, Output: 6}},
		{Model: "glm-9", Tier: "standard", Currency: "USD", Base: Rates{Input: 2, Read: .1, Output: 4}},
	}) {
		t.Fatalf("global %v %v", global, err)
	}
}
func TestGLMSkipUnverifiedPrices(t *testing.T) {
	for _, doc := range []string{"", zaiSample, strings.ReplaceAll(bigModelSample, "元/百万", "元/千")} {
		if got, err := ParseBigModel([]byte(doc)); err == nil || got != nil {
			t.Fatalf("accepted %v", got)
		}
	}
	for _, doc := range []string{"", bigModelSample, strings.ReplaceAll(zaiSample, "1M", "1K"), strings.ReplaceAll(zaiSample, "USD", "CAD"), strings.ReplaceAll(zaiSample, "Cached Input |", "Output |")} {
		if got, err := ParseZai([]byte(doc)); err == nil || got != nil {
			t.Fatalf("accepted %v", got)
		}
	}
	for _, pair := range [][2]string{{"$0.5", "$-5"}, {"$3", "$3 / 1k"}, {"$6", "$NaN"}, {"GLM-7-Air", "GLM-8.1"}, {"$0.5 | Limited-time Free", "$0.5 | $1 / hour"}} {
		got, err := ParseZai([]byte(strings.Replace(zaiSample, pair[0], pair[1], 1)))
		if err != nil || len(got) == 0 {
			t.Fatalf("lost valid rows %#v", got)
		}
		for _, r := range got {
			if r.Model == "glm-8.1" {
				t.Errorf("accepted unsupported %v for %q", r, pair)
			}
		}
	}
}
