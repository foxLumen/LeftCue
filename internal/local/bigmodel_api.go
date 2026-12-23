package local

import (
	"bytes"
	"context"
	"encoding/json"
	"math"
)

// BigModel's mainland account report is a console API. It uses the
// provider's own host and a model key, but is not a documented public
// contract. Never try a different host, a browser credential or a model call.
func ReadBigModelBalance(ctx context.Context, key []byte) ([]WalletBalance, error) {
	return readWalletReport(ctx, key, walletTransport(), "bigmodel")
}

func parseBigModelBalance(data []byte) ([]WalletBalance, error) {
	var wire struct {
		Code    json.Number `json:"code"`
		Success *bool       `json:"success"`
		Data    struct {
			Balance   json.Number `json:"balance"`
			Available json.Number `json:"availableBalance"`
			Frozen    json.Number `json:"frozenBalance"`
			Recharge  json.Number `json:"rechargeAmount"`
			Given     json.Number `json:"giveAmount"`
			Spent     json.Number `json:"totalSpendAmount"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &wire) != nil {
		return nil, errBalanceRead
	}
	if wire.Code == "401" || wire.Code == "403" {
		return nil, errBalanceDenied
	}
	if wire.Code != "200" || wire.Success == nil || !*wire.Success {
		return nil, errBalanceRead
	}
	// The portal reports fractional CNY down to 1e-9 (including 0E-9).
	// Store the wallet's usual six decimal places. Missing is not zero.
	amount := func(n json.Number) *float64 {
		x, err := n.Float64()
		if err != nil || math.IsNaN(x) || math.IsInf(x, 0) || x < 0 || x >= 1e9 {
			return nil
		}
		x = math.Round(x*1e6) / 1e6
		return &x
	}
	w := WalletBalance{Currency: "CNY", Total: amount(wire.Data.Balance), Available: amount(wire.Data.Available), Frozen: amount(wire.Data.Frozen),
		RechargeTotal: amount(wire.Data.Recharge), GiftTotal: amount(wire.Data.Given), SpendTotal: amount(wire.Data.Spent)}
	if w.Total == nil || w.Available == nil || w.Frozen == nil {
		return nil, errBalanceRead
	}
	return []WalletBalance{w}, nil
}

// Reject recognizable keys for a different provider before any request.
func mismatchedKey(source string, key []byte) bool {
	if bytes.HasPrefix(key, []byte("AIza")) {
		return true
	}
	if source == "bigmodel" {
		return bytes.HasPrefix(key, []byte("sk-"))
	}
	return bytes.ContainsRune(key, '.')
}
