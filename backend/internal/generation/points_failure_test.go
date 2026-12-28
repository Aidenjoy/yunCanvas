package generation

import (
	"net/http"
	"strings"
	"testing"
)

func TestClassifyPointsErrorsPreservePointsCopy(t *testing.T) {
	cases := []struct {
		name         string
		failure      Failure
		wantCategory FailureCategory
		wantSubstr   string
	}{
		{
			name:         "http 402 insufficient_points",
			failure:      ClassifyHTTP(http.StatusPaymentRequired, "402 Payment Required", `{"error":{"code":"insufficient_points","message":"可用积分不足，请先获取积分"}}`),
			wantCategory: CategoryQuotaUser,
			wantSubstr:   "可用积分不足",
		},
		{
			name:         "http 402 plain chinese insufficient points",
			failure:      ClassifyHTTP(http.StatusPaymentRequired, "402 Payment Required", `{"error":{"message":"可用积分不足"}}`),
			wantCategory: CategoryQuotaUser,
			wantSubstr:   "可用积分不足",
		},
		{
			name:         "http 422 PRICE_UNAVAILABLE",
			failure:      ClassifyHTTP(http.StatusUnprocessableEntity, "422 Unprocessable Entity", `{"error":{"code":"PRICE_UNAVAILABLE","message":"model price unavailable"}}`),
			wantCategory: CategoryProviderUnavailable,
			wantSubstr:   "暂未配置积分定价",
		},
		{
			name:         "http 422 RULE_PENDING",
			failure:      ClassifyHTTP(http.StatusUnprocessableEntity, "422 Unprocessable Entity", `{"error":{"code":"RULE_PENDING","message":"rule pending"}}`),
			wantCategory: CategoryProviderUnavailable,
			wantSubstr:   "积分规则尚未生效",
		},
		{
			name:         "plain text 可用积分不足",
			failure:      ClassifyText("可用积分不足"),
			wantCategory: CategoryQuotaUser,
			wantSubstr:   "可用积分不足",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.failure.Category != tc.wantCategory {
				t.Fatalf("category = %q, want %q (msg=%q)", tc.failure.Category, tc.wantCategory, tc.failure.UserMessage())
			}
			msg := tc.failure.UserMessage()
			if !strings.Contains(msg, tc.wantSubstr) {
				t.Fatalf("UserMessage = %q, want substring %q", msg, tc.wantSubstr)
			}
			if strings.Contains(msg, "模型服务拒绝了计费或额度相关请求") || strings.Contains(msg, "供应商") {
				t.Fatalf("UserMessage must not fall back to generic provider quota copy: %q", msg)
			}
		})
	}
}
