package local

import (
	"database/sql"
	"encoding/json"
	"errors"

	"leftcue/internal/pricing"
)

// Captured from priceSources on 2026-12-27 except composer-history.
// Legacy Composer 2 input/output: https://cursor.com/blog/composer-2
// Archived read quotes: https://www.datacamp.com/blog/composer-2
// and https://www.vantage.sh/blog/cursor-composer-2 (approximate only).
// No third-party network calls, pages, credentials, requests
// or account data. The baseline is inserted once, never replayed over live prices.
const priceSeed = `[
  {"Name":"openai","At":1798358683,"Prices":[
    {"Model":"chat-latest","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":0,"Output":30}},
    {"Model":"gpt-4.1","Tier":"fast","Currency":"USD","Base":{"Input":3.5,"Read":0.875,"Write":0,"Output":14}},
    {"Model":"gpt-4.1","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.5,"Write":0,"Output":8}},
    {"Model":"gpt-4.1-mini","Tier":"fast","Currency":"USD","Base":{"Input":0.7,"Read":0.175,"Write":0,"Output":2.8}},
    {"Model":"gpt-4.1-mini","Tier":"standard","Currency":"USD","Base":{"Input":0.4,"Read":0.1,"Write":0,"Output":1.6}},
    {"Model":"gpt-4o","Tier":"fast","Currency":"USD","Base":{"Input":4.25,"Read":2.125,"Write":0,"Output":17}},
    {"Model":"gpt-4o","Tier":"standard","Currency":"USD","Base":{"Input":2.5,"Read":1.25,"Write":0,"Output":10}},
    {"Model":"gpt-4o-mini","Tier":"fast","Currency":"USD","Base":{"Input":0.25,"Read":0.125,"Write":0,"Output":1}},
    {"Model":"gpt-4o-mini","Tier":"standard","Currency":"USD","Base":{"Input":0.15,"Read":0.075,"Write":0,"Output":0.6}},
    {"Model":"gpt-5-search-api","Tier":"standard","Currency":"USD","Base":{"Input":1.25,"Read":0.125,"Write":0,"Output":10}},
    {"Model":"gpt-5.1","Tier":"fast","Currency":"USD","Base":{"Input":2.5,"Read":0.25,"Write":0,"Output":20}},
    {"Model":"gpt-5.1","Tier":"standard","Currency":"USD","Base":{"Input":1.25,"Read":0.125,"Write":0,"Output":10}},
    {"Model":"gpt-5.2","Tier":"fast","Currency":"USD","Base":{"Input":3.5,"Read":0.35,"Write":0,"Output":28}},
    {"Model":"gpt-5.2","Tier":"standard","Currency":"USD","Base":{"Input":1.75,"Read":0.175,"Write":0,"Output":14}},
    {"Model":"gpt-5.2-pro","Tier":"standard","Currency":"USD","Base":{"Input":21,"Read":0,"Write":0,"Output":168}},
    {"Model":"gpt-5.3-codex","Tier":"fast","Currency":"USD","Base":{"Input":3.5,"Read":0.35,"Write":0,"Output":28}},
    {"Model":"gpt-5.3-codex","Tier":"standard","Currency":"USD","Base":{"Input":1.75,"Read":0.175,"Write":0,"Output":14}},
    {"Model":"gpt-5.4","Tier":"fast","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":0,"Output":30},"LongAt":272001},
    {"Model":"gpt-5.4","Tier":"standard","Currency":"USD","Base":{"Input":2.5,"Read":0.25,"Write":0,"Output":15},"LongAt":272001,"Long":{"Input":5,"Read":0.5,"Write":0,"Output":22.5}},
    {"Model":"gpt-5.4-mini","Tier":"fast","Currency":"USD","Base":{"Input":1.5,"Read":0.15,"Write":0,"Output":9}},
    {"Model":"gpt-5.4-mini","Tier":"standard","Currency":"USD","Base":{"Input":0.75,"Read":0.075,"Write":0,"Output":4.5}},
    {"Model":"gpt-5.4-nano","Tier":"standard","Currency":"USD","Base":{"Input":0.2,"Read":0.02,"Write":0,"Output":1.25}},
    {"Model":"gpt-5.4-pro","Tier":"standard","Currency":"USD","Base":{"Input":30,"Read":0,"Write":0,"Output":180},"LongAt":272001,"Long":{"Input":60,"Read":0,"Write":0,"Output":270}},
    {"Model":"gpt-5.5","Tier":"fast","Currency":"USD","Base":{"Input":12.5,"Read":1.25,"Write":0,"Output":75},"LongAt":272001},
    {"Model":"gpt-5.5","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":0,"Output":30},"LongAt":272001,"Long":{"Input":10,"Read":1,"Write":0,"Output":45}},
    {"Model":"gpt-5.5-pro","Tier":"standard","Currency":"USD","Base":{"Input":30,"Read":0,"Write":0,"Output":180},"LongAt":272001,"Long":{"Input":60,"Read":0,"Write":0,"Output":270}},
    {"Model":"gpt-5.6-luna","Tier":"fast","Currency":"USD","Base":{"Input":0.4,"Read":0.04,"Write":0.5,"Output":2.4},"LongAt":272001,"Long":{"Input":0.8,"Read":0.08,"Write":1,"Output":3.6}},
    {"Model":"gpt-5.6-luna","Tier":"standard","Currency":"USD","Base":{"Input":0.2,"Read":0.02,"Write":0.25,"Output":1.2},"LongAt":272001,"Long":{"Input":0.4,"Read":0.04,"Write":0.5,"Output":1.8}},
    {"Model":"gpt-5.6-sol","Tier":"fast","Currency":"USD","Base":{"Input":10,"Read":1,"Write":12.5,"Output":60},"LongAt":272001,"Long":{"Input":20,"Read":2,"Write":25,"Output":90}},
    {"Model":"gpt-5.6-sol","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":30},"LongAt":272001,"Long":{"Input":10,"Read":1,"Write":12.5,"Output":45}},
    {"Model":"gpt-5.6-terra","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":0.4,"Write":5,"Output":24},"LongAt":272001,"Long":{"Input":8,"Read":0.8,"Write":10,"Output":36}},
    {"Model":"gpt-5.6-terra","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.2,"Write":2.5,"Output":12},"LongAt":272001,"Long":{"Input":4,"Read":0.4,"Write":5,"Output":18}},
    {"Model":"gpt-6-astra","Tier":"fast","Currency":"USD","Base":{"Input":20,"Read":2,"Write":25,"Output":100},"LongAt":272001,"Long":{"Input":40,"Read":4,"Write":50,"Output":150}},
    {"Model":"gpt-6-astra","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":1,"Write":12.5,"Output":50},"LongAt":272001,"Long":{"Input":20,"Read":2,"Write":25,"Output":75}},
    {"Model":"gpt-6-luna","Tier":"fast","Currency":"USD","Base":{"Input":0.2,"Read":0.02,"Write":0.25,"Output":1},"LongAt":272001,"Long":{"Input":0.4,"Read":0.04,"Write":0.5,"Output":1.5}},
    {"Model":"gpt-6-luna","Tier":"standard","Currency":"USD","Base":{"Input":0.1,"Read":0.01,"Write":0.125,"Output":0.5},"LongAt":272001,"Long":{"Input":0.2,"Read":0.02,"Write":0.25,"Output":0.75}},
    {"Model":"gpt-6-sol","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":0.4,"Write":5,"Output":20},"LongAt":272001,"Long":{"Input":8,"Read":0.8,"Write":10,"Output":30}},
    {"Model":"gpt-6-sol","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.2,"Write":2.5,"Output":10},"LongAt":272001,"Long":{"Input":4,"Read":0.4,"Write":5,"Output":15}},
    {"Model":"gpt-6.1-sol","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":5,"Output":20},"LongAt":272001,"Long":{"Input":8,"Read":0.4,"Write":10,"Output":30}},
    {"Model":"gpt-6.1-sol","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10},"LongAt":272001,"Long":{"Input":4,"Read":0.2,"Write":5,"Output":15}},
    {"Model":"gpt-6.1-terra","Tier":"fast","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10},"LongAt":272001,"Long":{"Input":4,"Read":0.2,"Write":5,"Output":15}},
    {"Model":"gpt-6.1-terra","Tier":"standard","Currency":"USD","Base":{"Input":1,"Read":0.05,"Write":1.25,"Output":5},"LongAt":272001,"Long":{"Input":2,"Read":0.1,"Write":2.5,"Output":7.5}},
    {"Model":"gpt-6.2-astra","Tier":"fast","Currency":"USD","Base":{"Input":16,"Read":0.8,"Write":20,"Output":80},"LongAt":272001,"Long":{"Input":32,"Read":1.6,"Write":40,"Output":120}},
    {"Model":"gpt-6.2-astra","Tier":"standard","Currency":"USD","Base":{"Input":8,"Read":0.4,"Write":10,"Output":40},"LongAt":272001,"Long":{"Input":16,"Read":0.8,"Write":20,"Output":60}},
    {"Model":"gpt-6.2-sol","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":5,"Output":20},"LongAt":272001,"Long":{"Input":8,"Read":0.4,"Write":10,"Output":30}},
    {"Model":"gpt-6.2-sol","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10},"LongAt":272001,"Long":{"Input":4,"Read":0.2,"Write":5,"Output":15}},
    {"Model":"gpt-6.3-astra","Tier":"fast","Currency":"USD","Base":{"Input":16,"Read":0.8,"Write":20,"Output":80},"LongAt":272001,"Long":{"Input":32,"Read":1.6,"Write":40,"Output":120}},
    {"Model":"gpt-6.3-astra","Tier":"standard","Currency":"USD","Base":{"Input":8,"Read":0.4,"Write":10,"Output":40},"LongAt":272001,"Long":{"Input":16,"Read":0.8,"Write":20,"Output":60}}
  ]},
  {"Name":"gemini","At":1798358685,"Prices":[
    {"Model":"gemini-2.5-flash-lite","Tier":"fast","Currency":"USD","Base":{"Input":0.18,"Read":0.018,"Write":0,"Output":0.72}},
    {"Model":"gemini-2.5-flash-lite","Tier":"standard","Currency":"USD","Base":{"Input":0.1,"Read":0.01,"Write":0,"Output":0.4}},
    {"Model":"gemini-3-flash-preview","Tier":"fast","Currency":"USD","Base":{"Input":0.9,"Read":0.09,"Write":0,"Output":5.4}},
    {"Model":"gemini-3-flash-preview","Tier":"standard","Currency":"USD","Base":{"Input":0.5,"Read":0.05,"Write":0,"Output":3}},
    {"Model":"gemini-3.1-flash-lite","Tier":"fast","Currency":"USD","Base":{"Input":0.45,"Read":0.045,"Write":0,"Output":2.7}},
    {"Model":"gemini-3.1-flash-lite","Tier":"standard","Currency":"USD","Base":{"Input":0.25,"Read":0.025,"Write":0,"Output":1.5}},
    {"Model":"gemini-3.1-pro-preview","Tier":"fast","Currency":"USD","Base":{"Input":3.6,"Read":0.36,"Write":0,"Output":21.6},"LongAt":200001,"Long":{"Input":7.2,"Read":0.72,"Write":0,"Output":32.4}},
    {"Model":"gemini-3.1-pro-preview","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.2,"Write":0,"Output":12},"LongAt":200001,"Long":{"Input":4,"Read":0.4,"Write":0,"Output":18}},
    {"Model":"gemini-3.1-pro-preview-customtools","Tier":"fast","Currency":"USD","Base":{"Input":3.6,"Read":0.36,"Write":0,"Output":21.6},"LongAt":200001,"Long":{"Input":7.2,"Read":0.72,"Write":0,"Output":32.4}},
    {"Model":"gemini-3.1-pro-preview-customtools","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.2,"Write":0,"Output":12},"LongAt":200001,"Long":{"Input":4,"Read":0.4,"Write":0,"Output":18}},
    {"Model":"gemini-3.5-flash-lite","Tier":"fast","Currency":"USD","Base":{"Input":0.54,"Read":0.05,"Write":0,"Output":4.5}},
    {"Model":"gemini-3.5-flash-lite","Tier":"standard","Currency":"USD","Base":{"Input":0.3,"Read":0.03,"Write":0,"Output":2.5}},
    {"Model":"gemini-3.6-flash","Tier":"fast","Currency":"USD","Base":{"Input":1.35,"Read":0.135,"Write":0,"Output":6.75}},
    {"Model":"gemini-3.6-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.75,"Read":0.075,"Write":0,"Output":3.75}},
    {"Model":"gemini-3.8-flash","Tier":"fast","Currency":"USD","Base":{"Input":1.35,"Read":0.135,"Write":0,"Output":6.75}},
    {"Model":"gemini-3.8-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.75,"Read":0.075,"Write":0,"Output":3.75}},
    {"Model":"gemini-4-carbon","Tier":"fast","Currency":"USD","Base":{"Input":7.2,"Read":0.36,"Write":0,"Output":36}},
    {"Model":"gemini-4-carbon","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":0,"Output":20}},
    {"Model":"gemini-4-hydrogen","Tier":"fast","Currency":"USD","Base":{"Input":2.7,"Read":0.135,"Write":0,"Output":13.5}},
    {"Model":"gemini-4-hydrogen","Tier":"standard","Currency":"USD","Base":{"Input":1.5,"Read":0.075,"Write":0,"Output":7.5}},
    {"Model":"gemini-4-neon","Tier":"fast","Currency":"USD","Base":{"Input":5.4,"Read":0.27,"Write":0,"Output":27}},
    {"Model":"gemini-4-neon","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.15,"Write":0,"Output":15}},
    {"Model":"gemini-helium","Tier":"fast","Currency":"USD","Base":{"Input":2.7,"Read":0.135,"Write":0,"Output":13.5}},
    {"Model":"gemini-helium","Tier":"standard","Currency":"USD","Base":{"Input":1.5,"Read":0.075,"Write":0,"Output":7.5}}
  ]},
  {"Name":"grok","At":1798358686,"Prices":[
    {"Model":"grok-4.20-0309-non-reasoning","Tier":"priority","Currency":"USD","Base":{"Input":2.5,"Read":0.4,"Write":0,"Output":5},"LongAt":200000,"Long":{"Input":5,"Read":0.8,"Write":0,"Output":10}},
    {"Model":"grok-4.20-0309-non-reasoning","Tier":"standard","Currency":"USD","Base":{"Input":1.25,"Read":0.2,"Write":0,"Output":2.5},"LongAt":200000,"Long":{"Input":2.5,"Read":0.4,"Write":0,"Output":5}},
    {"Model":"grok-4.20-0309-reasoning","Tier":"priority","Currency":"USD","Base":{"Input":2.5,"Read":0.4,"Write":0,"Output":5},"LongAt":200000,"Long":{"Input":5,"Read":0.8,"Write":0,"Output":10}},
    {"Model":"grok-4.20-0309-reasoning","Tier":"standard","Currency":"USD","Base":{"Input":1.25,"Read":0.2,"Write":0,"Output":2.5},"LongAt":200000,"Long":{"Input":2.5,"Read":0.4,"Write":0,"Output":5}},
    {"Model":"grok-4.20-multi-agent-0309","Tier":"priority","Currency":"USD","Base":{"Input":2.5,"Read":0.4,"Write":0,"Output":5},"LongAt":200000,"Long":{"Input":5,"Read":0.8,"Write":0,"Output":10}},
    {"Model":"grok-4.20-multi-agent-0309","Tier":"standard","Currency":"USD","Base":{"Input":1.25,"Read":0.2,"Write":0,"Output":2.5},"LongAt":200000,"Long":{"Input":2.5,"Read":0.4,"Write":0,"Output":5}},
    {"Model":"grok-4.3","Tier":"priority","Currency":"USD","Base":{"Input":2.5,"Read":0.4,"Write":0,"Output":5},"LongAt":200000,"Long":{"Input":5,"Read":0.8,"Write":0,"Output":10}},
    {"Model":"grok-4.3","Tier":"standard","Currency":"USD","Base":{"Input":1.25,"Read":0.2,"Write":0,"Output":2.5},"LongAt":200000,"Long":{"Input":2.5,"Read":0.4,"Write":0,"Output":5}},
    {"Model":"grok-4.5","Tier":"priority","Currency":"USD","Base":{"Input":4,"Read":0.6,"Write":0,"Output":12},"LongAt":200000,"Long":{"Input":8,"Read":1.2,"Write":0,"Output":24}},
    {"Model":"grok-4.5","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.3,"Write":0,"Output":6},"LongAt":200000,"Long":{"Input":4,"Read":0.6,"Write":0,"Output":12}},
    {"Model":"grok-4.6","Tier":"priority","Currency":"USD","Base":{"Input":4,"Read":1,"Write":0,"Output":12},"LongAt":200000,"Long":{"Input":8,"Read":2,"Write":0,"Output":24}},
    {"Model":"grok-4.6","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.5,"Write":0,"Output":6},"LongAt":200000,"Long":{"Input":4,"Read":1,"Write":0,"Output":12}},
    {"Model":"grok-4.7","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":1,"Write":0,"Output":12},"LongAt":200000,"Long":{"Input":6,"Read":1.5,"Write":0,"Output":18}},
    {"Model":"grok-4.7","Tier":"priority","Currency":"USD","Base":{"Input":4,"Read":1,"Write":0,"Output":12},"LongAt":200000,"Long":{"Input":8,"Read":2,"Write":0,"Output":24}},
    {"Model":"grok-4.7","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.5,"Write":0,"Output":6},"LongAt":200000,"Long":{"Input":4,"Read":1,"Write":0,"Output":12}}
  ]},
  {"Name":"deepseek","At":1798358687,"Prices":[
    {"Model":"deepseek-flash","Tier":"standard","Currency":"CNY","Base":{"Input":1,"Read":0.02,"Write":0,"Output":4},"Peak":{"Input":2,"Read":0.04,"Write":0,"Output":8}},
    {"Model":"deepseek-v4-flash","Tier":"standard","Currency":"CNY","Base":{"Input":1,"Read":0.02,"Write":0,"Output":4},"Peak":{"Input":2,"Read":0.04,"Write":0,"Output":8}},
    {"Model":"deepseek-v4-flash-vision-exp","Tier":"standard","Currency":"CNY","Base":{"Input":1,"Read":0.02,"Write":0,"Output":4},"Peak":{"Input":2,"Read":0.04,"Write":0,"Output":8}},
    {"Model":"deepseek-v4-pro","Tier":"standard","Currency":"CNY","Base":{"Input":4.5,"Read":0.15,"Write":0,"Output":13.5},"Peak":{"Input":9,"Read":0.3,"Write":0,"Output":27}}
  ]},
  {"Name":"bigmodel","At":1798358687,"Prices":[
    {"Model":"glm-4-air-250414","Tier":"standard","Currency":"CNY","Base":{"Input":0.5,"Read":0.25,"Write":0,"Output":0.5}},
    {"Model":"glm-4-airx","Tier":"standard","Currency":"CNY","Base":{"Input":10,"Read":0,"Write":0,"Output":10}},
    {"Model":"glm-4-assistant","Tier":"standard","Currency":"CNY","Base":{"Input":5,"Read":0,"Write":0,"Output":5}},
    {"Model":"glm-4-flashx-250414","Tier":"standard","Currency":"CNY","Base":{"Input":0.1,"Read":0.05,"Write":0,"Output":0.1}},
    {"Model":"glm-4-long","Tier":"standard","Currency":"CNY","Base":{"Input":1,"Read":0.5,"Write":0,"Output":1}},
    {"Model":"glm-4-plus","Tier":"standard","Currency":"CNY","Base":{"Input":5,"Read":2.5,"Write":0,"Output":5}},
    {"Model":"glm-4.7-flashx","Tier":"standard","Currency":"CNY","Base":{"Input":0.5,"Read":0.1,"Write":0,"Output":3}},
    {"Model":"glm-5.2","Tier":"standard","Currency":"CNY","Base":{"Input":8,"Read":2,"Write":0,"Output":28}},
    {"Model":"glm-5.3","Tier":"standard","Currency":"CNY","Base":{"Input":8,"Read":2,"Write":0,"Output":28}},
    {"Model":"glm-5.3-flash","Tier":"standard","Currency":"CNY","Base":{"Input":0.8,"Read":0.23,"Write":0,"Output":2.8}},
    {"Model":"glm-5.3-flashx","Tier":"standard","Currency":"CNY","Base":{"Input":2,"Read":0.57,"Write":0,"Output":7}},
    {"Model":"glm-5.3-flashx-legal","Tier":"standard","Currency":"CNY","Base":{"Input":2,"Read":0.57,"Write":0,"Output":7}},
    {"Model":"glm-5.4","Tier":"standard","Currency":"CNY","Base":{"Input":8,"Read":2,"Write":0,"Output":28}},
    {"Model":"glm-z1-air","Tier":"standard","Currency":"CNY","Base":{"Input":0.5,"Read":0,"Write":0,"Output":0.5}},
    {"Model":"glm-z1-airx","Tier":"standard","Currency":"CNY","Base":{"Input":5,"Read":0,"Write":0,"Output":5}},
    {"Model":"glm-z1-flashx","Tier":"standard","Currency":"CNY","Base":{"Input":0.1,"Read":0,"Write":0,"Output":0.1}}
  ]},
  {"Name":"zai","At":1798358688,"Prices":[
    {"Model":"glm-4-32b-0414-128k","Tier":"standard","Currency":"USD","Base":{"Input":0.1,"Read":0,"Write":0,"Output":0.1}},
    {"Model":"glm-4.5","Tier":"standard","Currency":"USD","Base":{"Input":0.6,"Read":0.11,"Write":0,"Output":2.2}},
    {"Model":"glm-4.5-air","Tier":"standard","Currency":"USD","Base":{"Input":0.2,"Read":0.03,"Write":0,"Output":1.1}},
    {"Model":"glm-4.5-airx","Tier":"standard","Currency":"USD","Base":{"Input":1.1,"Read":0.22,"Write":0,"Output":4.5}},
    {"Model":"glm-4.5-x","Tier":"standard","Currency":"USD","Base":{"Input":2.2,"Read":0.45,"Write":0,"Output":8.9}},
    {"Model":"glm-4.6","Tier":"standard","Currency":"USD","Base":{"Input":0.6,"Read":0.11,"Write":0,"Output":2.2}},
    {"Model":"glm-4.7","Tier":"standard","Currency":"USD","Base":{"Input":0.6,"Read":0.11,"Write":0,"Output":2.2}},
    {"Model":"glm-4.7-flashx","Tier":"standard","Currency":"USD","Base":{"Input":0.07,"Read":0.01,"Write":0,"Output":0.4}},
    {"Model":"glm-5","Tier":"standard","Currency":"USD","Base":{"Input":1,"Read":0.2,"Write":0,"Output":3.2}},
    {"Model":"glm-5.1","Tier":"standard","Currency":"USD","Base":{"Input":1.4,"Read":0.26,"Write":0,"Output":4.4}},
    {"Model":"glm-5.2","Tier":"standard","Currency":"USD","Base":{"Input":1.4,"Read":0.26,"Write":0,"Output":4.4}},
    {"Model":"glm-5.3","Tier":"standard","Currency":"USD","Base":{"Input":1.4,"Read":0.26,"Write":0,"Output":4.4}},
    {"Model":"glm-5.3-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.15,"Read":0.03,"Write":0,"Output":0.5}},
    {"Model":"glm-5.3-flashx","Tier":"standard","Currency":"USD","Base":{"Input":0.37,"Read":0.075,"Write":0,"Output":1.25}},
    {"Model":"glm-5.3-flashx-legal","Tier":"standard","Currency":"USD","Base":{"Input":0.37,"Read":0.075,"Write":0,"Output":1.25}},
    {"Model":"glm-5.4","Tier":"standard","Currency":"USD","Base":{"Input":1.4,"Read":0.26,"Write":0,"Output":4.4}}
  ]},
  {"Name":"anthropic","At":1798365783,"Prices":[
    {"Model":"claude-fable-5","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":1,"Write":12.5,"Output":50}},
    {"Model":"claude-fable-5-1","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":0.25,"Write":12.5,"Output":50}},
    {"Model":"claude-fable-5-2","Tier":"fast","Currency":"USD","Base":{"Input":16,"Read":0.4,"Write":20,"Output":80}},
    {"Model":"claude-fable-5-2","Tier":"standard","Currency":"USD","Base":{"Input":8,"Read":0.2,"Write":10,"Output":40}},
    {"Model":"claude-haiku-4-5","Tier":"standard","Currency":"USD","Base":{"Input":1,"Read":0.1,"Write":1.25,"Output":5}},
    {"Model":"claude-haiku-5-5","Tier":"standard","Currency":"USD","Base":{"Input":0.1,"Read":0.01,"Write":0.125,"Output":0.5},"LongAt":100001,"Long":{"Input":0.5,"Read":0.05,"Write":0.625,"Output":2.5}},
    {"Model":"claude-mythos-5","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":1,"Write":12.5,"Output":50}},
    {"Model":"claude-mythos-5-1","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":0.25,"Write":12.5,"Output":50}},
    {"Model":"claude-mythos-5-2","Tier":"fast","Currency":"USD","Base":{"Input":16,"Read":0.4,"Write":20,"Output":80}},
    {"Model":"claude-mythos-5-2","Tier":"standard","Currency":"USD","Base":{"Input":8,"Read":0.2,"Write":10,"Output":40}},
    {"Model":"claude-opus-4","Tier":"standard","Currency":"USD","Base":{"Input":15,"Read":1.5,"Write":18.75,"Output":75}},
    {"Model":"claude-opus-4-1","Tier":"standard","Currency":"USD","Base":{"Input":15,"Read":1.5,"Write":18.75,"Output":75}},
    {"Model":"claude-opus-4-5","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-4-6","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-4-7","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-4-8","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-5","Tier":"fast","Currency":"USD","Base":{"Input":10,"Read":1,"Write":12.5,"Output":50}},
    {"Model":"claude-opus-5","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-5-5","Tier":"fast","Currency":"USD","Base":{"Input":8,"Read":0.4,"Write":10,"Output":40}},
    {"Model":"claude-opus-5-5","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":5,"Output":20}},
    {"Model":"claude-opus-5-6","Tier":"fast","Currency":"USD","Base":{"Input":8,"Read":0.4,"Write":10,"Output":40}},
    {"Model":"claude-opus-5-6","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":5,"Output":20}},
    {"Model":"claude-sonnet-4","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.3,"Write":3.75,"Output":15}},
    {"Model":"claude-sonnet-4-5","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.3,"Write":3.75,"Output":15}},
    {"Model":"claude-sonnet-4-6","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.3,"Write":3.75,"Output":15}},
    {"Model":"claude-sonnet-5","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.2,"Write":2.5,"Output":10}},
    {"Model":"claude-sonnet-5-5","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10}},
    {"Model":"claude-sonnet-5-6","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10}}
  ]},
  {"Name":"build","At":1798365783,"Prices":[
    {"Model":"claude-fable-5","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":1,"Write":12.5,"Output":50}},
    {"Model":"claude-fable-5-1","Tier":"standard","Currency":"USD","Base":{"Input":10,"Read":0.25,"Write":12.5,"Output":50}},
    {"Model":"claude-fable-5-2","Tier":"standard","Currency":"USD","Base":{"Input":8,"Read":0.2,"Write":10,"Output":40}},
    {"Model":"claude-haiku-4-5","Tier":"standard","Currency":"USD","Base":{"Input":1,"Read":0.1,"Write":1.25,"Output":5}},
    {"Model":"claude-opus-4-5","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-4-6","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-4-7","Tier":"fast","Currency":"USD","Base":{"Input":30,"Read":3,"Write":37.5,"Output":150}},
    {"Model":"claude-opus-4-7","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-4-8","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-5","Tier":"standard","Currency":"USD","Base":{"Input":5,"Read":0.5,"Write":6.25,"Output":25}},
    {"Model":"claude-opus-5-5","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":5,"Output":20}},
    {"Model":"claude-opus-5-6","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":5,"Output":20}},
    {"Model":"claude-sonnet-4-5","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.3,"Write":3.75,"Output":15}},
    {"Model":"claude-sonnet-4-6","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.3,"Write":3.75,"Output":15}},
    {"Model":"claude-sonnet-5","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.2,"Write":2.5,"Output":10}},
    {"Model":"claude-sonnet-5-5","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10}},
    {"Model":"claude-sonnet-5-6","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.1,"Write":2.5,"Output":10}},
    {"Model":"composer-2.5","Tier":"fast","Currency":"USD","Base":{"Input":3,"Read":0.5,"Write":0,"Output":15}},
    {"Model":"composer-2.5","Tier":"standard","Currency":"USD","Base":{"Input":0.5,"Read":0.2,"Write":0,"Output":2.5}},
    {"Model":"gemini-2.5-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.3,"Read":0.03,"Write":0,"Output":2.5}},
    {"Model":"gemini-3-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.5,"Read":0.05,"Write":0,"Output":3}},
    {"Model":"gemini-3.5-flash","Tier":"standard","Currency":"USD","Base":{"Input":1.5,"Read":0.15,"Write":0,"Output":9}},
    {"Model":"gemini-3.5-flash-lite","Tier":"standard","Currency":"USD","Base":{"Input":0.3,"Read":0.03,"Write":0,"Output":2.5}},
    {"Model":"gemini-3.6-flash","Tier":"standard","Currency":"USD","Base":{"Input":1.5,"Read":0.15,"Write":0,"Output":7.5}},
    {"Model":"gemini-3.7-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.75,"Read":0.075,"Write":0,"Output":3.75}},
    {"Model":"gemini-3.8-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.75,"Read":0.075,"Write":0,"Output":3.75}},
    {"Model":"gemini-4-argon","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":0,"Output":20}},
    {"Model":"gemini-4-carbon","Tier":"standard","Currency":"USD","Base":{"Input":4,"Read":0.2,"Write":0,"Output":20}},
    {"Model":"gemini-4-hydrogen","Tier":"standard","Currency":"USD","Base":{"Input":1.5,"Read":0.075,"Write":0,"Output":7.5}},
    {"Model":"gemini-4-neon","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.15,"Write":0,"Output":15}},
    {"Model":"gemini-helium","Tier":"standard","Currency":"USD","Base":{"Input":1.5,"Read":0.075,"Write":0,"Output":7.5}},
    {"Model":"glm-5.2","Tier":"standard","Currency":"USD","Base":{"Input":1.4,"Read":0.26,"Write":0,"Output":4.4}},
    {"Model":"glm-5.3","Tier":"standard","Currency":"USD","Base":{"Input":1.4,"Read":0.26,"Write":0,"Output":4.4}},
    {"Model":"glm-5.3-flash","Tier":"standard","Currency":"USD","Base":{"Input":0.15,"Read":0.029,"Write":0,"Output":0.5}},
    {"Model":"grok-4.5","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":1,"Write":0,"Output":18}},
    {"Model":"grok-4.5","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.5,"Write":0,"Output":6}},
    {"Model":"grok-4.6","Tier":"fast","Currency":"USD","Base":{"Input":4,"Read":1,"Write":0,"Output":12}},
    {"Model":"grok-4.6","Tier":"standard","Currency":"USD","Base":{"Input":2,"Read":0.5,"Write":0,"Output":6}},
    {"Model":"kimi-k2.7-code","Tier":"standard","Currency":"USD","Base":{"Input":0.95,"Read":0.19,"Write":0,"Output":4}},
    {"Model":"kimi-k3","Tier":"standard","Currency":"USD","Base":{"Input":3,"Read":0.3,"Write":0,"Output":15}}
  ]},
  {"Name":"bailian/qwen4-35b-a3b","At":1798366494,"Prices":[
    {"Model":"qwen4-35b-a3b","Tier":"standard","Currency":"CNY","Base":{"Input":0.4,"Read":0.02,"Write":0.5,"Output":2.4}}
  ]},
  {"Name":"bailian/qwen3.8-27b","At":1798366494,"Prices":[
    {"Model":"qwen3.8-27b","Tier":"standard","Currency":"CNY","Base":{"Input":3,"Read":0.6,"Write":3.75,"Output":12}}
  ]},
  {"Name":"composer-history","At":1798366494,"Prices":[
    {"Model":"composer-2","Tier":"standard","Currency":"USD","Base":{"Input":0.5,"Read":0.2,"Output":2.5}},
    {"Model":"composer-2","Tier":"fast","Currency":"USD","Base":{"Input":1.5,"Read":0.35,"Output":7.5}}
  ]}
]`

func initPrices(db *sql.DB) error {
	var seed []struct {
		Name   string
		At     int64
		Prices []pricing.Rule
	}
	if err := json.Unmarshal([]byte(priceSeed), &seed); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Upgrades can introduce entire sources or new tiers. Leave every
	// existing series intact, even if its first version predates this seed.
	insert, err := tx.Prepare(`INSERT INTO model_prices
 SELECT ?1,?2,?3,?4,?4,?5 WHERE NOT EXISTS (
 SELECT 1 FROM model_prices WHERE source=?1 AND model=?2 AND tier=?3)`)
	if err != nil {
		return err
	}
	defer insert.Close()
	var added bool
	for _, source := range seed {
		for _, r := range source.Prices {
			if !validPrice(r) {
				return errors.New("内置模型价格无效")
			}
			data, err := json.Marshal(r)
			if err != nil {
				return err
			}
			res, err := insert.Exec(source.Name, r.Model, r.Tier, source.At, string(data))
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			added = added || n > 0
		}
	}
	if added {
		if _, err = tx.Exec("DELETE FROM hourly_state"); err != nil {
			return err
		}
	}
	return tx.Commit()
}
